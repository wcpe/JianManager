package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/testutil/testdb"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestBackendRecheckRequiresFreshProcess(t *testing.T) {
	old := []byte("# generated\nmotd=Example\nmax-players=20\n")
	next := []byte("max-players=20\nmotd=Example\n")
	change := runtimeDelta(gitopsconfig.Properties, old, next)
	require.NotNil(t, change)
	require.NotEqual(t, change.After, change.Before)
	require.Nil(t, runtimeDelta(gitopsconfig.Properties, old, append(next, []byte("online-mode=true\n")...)))
	now := time.Now().UTC().Truncate(time.Millisecond)
	inst := model.Instance{UUID: uuid.NewString(), ServerPort: 25565, Role: model.InstanceRoleBackend, Tags: `["environment:test","namespace:test","platform:paper"]`}
	c := &runtimeCandidate{inst: inst, platform: "paper", batch: model.DeliveryBatch{ID: 1, UpdatedAt: now.Add(-time.Hour)}, max: change.Max, semantic: change.Semantic, motd: change.MOTD,
		companions: map[string]string{gitopsconfig.PaperGlobal: strings.Repeat("c", 64)}, paired: pairedExpectation{BatchID: 3, CheckedAt: now.Add(-time.Minute), StartedAt: now.Add(-2 * time.Minute), Generation: strings.Repeat("d", 64)}}
	require.Nil(t, c.proof(nil))
	live := &workerpb.BackendObservation{ServerPort: 25565, ObservedMax: 20, ConfigDigest: change.After, SemanticDigest: change.Semantic, MotdDigest: change.MOTD, ProcessStartedMs: now.Add(-time.Second).UnixMilli(), CompanionSemantics: c.companions}
	r := &workerpb.SafeLifecycleReceipt{InstanceUuid: inst.UUID, ProcessId: uuid.NewString(), CheckedAtMs: now.UnixMilli(), State: "RUNNING", Backend: live}
	proof := c.proof(r)
	require.NotNil(t, proof)
	require.Equal(t, []uint{3}, proof.EvidenceBatches)
	require.NotEqual(t, c.paired.Generation, proof.Generation)
	live.CompanionSemantics = nil
	require.Nil(t, c.proof(r))
	live.CompanionSemantics = c.companions
	live.ProcessStartedMs = c.paired.StartedAt.UnixMilli()
	require.Nil(t, c.proof(r))
	c.paired.Generation = proof.Generation
	require.NotNil(t, c.proof(r))
	c.paired.CheckedAt = now
	require.Nil(t, c.proof(r))
}

func TestPreservedConfigSemantics(t *testing.T) {
	sum, actual, semantic := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	row := model.DeliveryTarget{ID: 1, TargetID: 2}
	path := gitopsconfig.PaperGlobal
	v := preservedFile{actual, semantic}.readback(2, path, actual, sum, false)
	check := func(want bool) {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		r := &deliveryRecord{events: []model.DeliveryEvent{{TargetID: &row.ID, Kind: "delivery.file_readback", Payload: string(raw)}}}
		require.Equal(t, want, r.sameBackendFiles(row, map[string]string{path: sum}, map[string]string{path: semantic}))
	}
	check(true)
	v["written"] = true
	check(false)
	v["written"] = false
	v["semanticDigest"] = actual
	check(false)
	v["semanticDigest"] = semantic
	delete(v, "expectedDigest")
	check(false)
}

func TestRollbackWithoutDelta(t *testing.T) {
	db := testdb.New(t)
	create := func(id uint) {
		b := model.DeliveryBatch{ID: id, UUID: uuid.NewString(), ManifestID: "1", IdempotencyKey: uuid.NewString(), State: model.DeliveryBatchSucceeded}
		if id == 2 {
			b.JarLockID = strings.Repeat("e", 64)
		}
		require.NoError(t, db.Create(&b).Error)
		require.NoError(t, db.Create(&model.DeliveryTarget{BatchID: id, TargetID: 5, State: model.DeliveryTargetStateReadbackOK}).Error)
	}
	require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: 1, TargetID: 5, Path: gitopsconfig.Properties, Kind: "config"}).Error)
	create(1)
	require.NoError(t, db.Create(&model.RollbackOrder{DeliveryID: 1, State: model.RollbackStatusSucceeded, IdempotencyKey: "restore"}).Error)
	ids, err := runtimeBatchIDs(db)
	require.NoError(t, err)
	require.Empty(t, ids)
	create(2)
	ids, err = runtimeBatchIDs(db)
	require.NoError(t, err)
	require.Equal(t, []uint{1}, ids)
	// 入选仅触发核对，缺少原任务和完整清单不得确认。
	_, err = currentRuntime(db, 1)
	require.Error(t, err)
}
