package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type unbanWorker struct {
	workerpb.WorkerServiceClient
	fail       map[string]bool
	calls      []string
	actions    []string
	onDispatch func()
}

func (w *unbanWorker) SendPluginCommand(_ context.Context, r *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.calls = append(w.calls, r.InstanceUuid)
	w.actions = append(w.actions, r.Command.Action)
	if w.onDispatch != nil {
		w.onDispatch()
	}
	ok := r.Wait && (r.Command.Action == "unban" || r.Command.Action == "ban") && !w.fail[r.InstanceUuid]
	return &workerpb.SendPluginCommandResponse{Success: ok, RequestId: r.Command.RequestId}, nil
}

func newUnbanService(t *testing.T, db *gorm.DB) (*PlayerService, *unbanWorker) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.Node{}))
	node := model.Node{Name: "node", UUID: "unban-test-node"}
	require.NoError(t, db.Create(&node).Error)
	pool := cpgrpc.NewClientPool()
	worker := &unbanWorker{fail: make(map[string]bool)}
	pool.SetWorkerClientForTest(node.UUID, worker)
	return NewPlayerService(db, pool), worker
}

func TestUnbanRequiresAllReceipts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		failed int
	}{
		{"success", 0}, {"partial", 1}, {"all-failed", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newPlayerTestDB(t)
			svc, worker := newUnbanService(t, db)
			one := mkBackend(t, db, "one", model.InstanceStatusRunning)
			two := mkBackend(t, db, "two", model.InstanceStatusRunning)
			worker.fail[one.UUID] = tc.failed == 2
			worker.fail[two.UUID] = tc.failed >= 1
			require.NoError(t, svc.recordBan("Alice", PlayerActionScope{}, 1, []string{one.UUID, two.UUID}))
			res, err := svc.Unban("Alice", PlayerActionScope{}, nil, false)
			require.NoError(t, err)
			require.Equal(t, 2, res.Total)
			require.Equal(t, tc.failed, res.Failed)
			require.Equal(t, 2-tc.failed, res.Succeeded)
			var rec model.BanRecord
			require.NoError(t, db.First(&rec).Error)
			require.Equal(t, tc.failed > 0, rec.Active)
			require.Equal(t, tc.failed > 0, rec.UnbannedAt == nil)
		})
	}
}

func TestUnbanOnlyClosesCoveredBans(t *testing.T) {
	for _, tc := range []struct {
		name            string
		scope           PlayerActionScope
		scoped, stopped bool
		lifted          []uint
	}{
		{"instance", PlayerActionScope{InstanceID: 1}, false, false, []uint{1}},
		{"group", PlayerActionScope{NetworkID: 1}, false, false, []uint{3}},
		{"group-hidden", PlayerActionScope{NetworkID: 1}, true, false, nil},
		{"group-stopped", PlayerActionScope{NetworkID: 1}, false, true, nil},
		{"all", PlayerActionScope{}, false, false, []uint{1, 2, 3, 4}},
		{"visible", PlayerActionScope{}, true, false, []uint{1}},
		{"running", PlayerActionScope{}, false, true, []uint{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newPlayerTestDB(t)
			svc, worker := newUnbanService(t, db)
			one := mkBackend(t, db, "one", model.InstanceStatusRunning)
			status := model.InstanceStatusRunning
			if tc.stopped {
				status = model.InstanceStatusStopped
			}
			two := mkBackend(t, db, "two", status)
			net := model.Network{Name: "group"}
			require.NoError(t, db.Create(&net).Error)
			for _, inst := range []*model.Instance{one, two} {
				require.NoError(t, db.Create(&model.NetworkMember{NetworkID: net.ID, InstanceID: inst.ID}).Error)
				require.NoError(t, svc.recordBan("Alice", PlayerActionScope{InstanceID: inst.ID}, 1, []string{inst.UUID}))
			}
			both := []string{one.UUID, two.UUID}
			require.NoError(t, svc.recordBan("Alice", PlayerActionScope{NetworkID: net.ID}, 1, both))
			require.NoError(t, svc.recordBan("Alice", PlayerActionScope{}, 1, both))
			require.NoError(t, svc.recordBan("Bob", PlayerActionScope{}, 1, both))
			res, err := svc.Unban("Alice", tc.scope, []uint{one.ID}, tc.scoped)
			require.NoError(t, err)
			require.Equal(t, 0, res.Failed)
			require.Equal(t, tc.scoped || tc.stopped, res.ScopeIncomplete)
			if tc.scoped || tc.stopped || tc.scope.InstanceID > 0 {
				require.Equal(t, []string{one.UUID}, worker.calls)
			} else {
				require.ElementsMatch(t, []string{one.UUID, two.UUID}, worker.calls)
			}
			var lifted []uint
			require.NoError(t, db.Model(&model.BanRecord{}).Where("active = ?", false).Pluck("id", &lifted).Error)
			require.ElementsMatch(t, tc.lifted, lifted)
		})
	}
}

func TestUnbanKeepsNewBansWhileAwaitingReceipt(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	backend := mkBackend(t, db, "one", model.InstanceStatusRunning)
	scope := PlayerActionScope{InstanceID: backend.ID}
	require.NoError(t, svc.recordBan("Alice", scope, 1, []string{backend.UUID}))
	worker.onDispatch = func() {
		require.NoError(t, svc.recordBan("Alice", PlayerActionScope{InstanceID: backend.ID, Reason: "new"}, 1, []string{backend.UUID}))
	}
	res, err := svc.Unban("Alice", scope, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, res.Succeeded)
	var active []model.BanRecord
	require.NoError(t, db.Where("active = ?", true).Find(&active).Error)
	require.Len(t, active, 1)
	require.Equal(t, "new", active[0].Reason)
}

func TestUnbanUsesOriginalNetworkMembers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		leave  int
		global bool
	}{
		{"added", 0, false},
		{"removed", 1, false},
		{"all-replaced", 2, false},
		{"global-includes-former-member", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newPlayerTestDB(t)
			svc, worker := newUnbanService(t, db)
			one := mkBackend(t, db, "one", model.InstanceStatusRunning)
			two := mkBackend(t, db, "two", model.InstanceStatusRunning)
			network := model.Network{Name: "group"}
			require.NoError(t, db.Create(&network).Error)
			scope := PlayerActionScope{NetworkID: network.ID}
			for _, inst := range []*model.Instance{one, two} {
				require.NoError(t, db.Create(&model.NetworkMember{NetworkID: network.ID, InstanceID: inst.ID}).Error)
			}
			res, err := svc.Ban("Alice", scope, 1, nil, false)
			require.NoError(t, err)
			require.Equal(t, 2, res.Succeeded)
			require.Equal(t, []string{"ban", "ban"}, worker.actions)
			worker.calls, worker.actions = nil, nil

			for _, inst := range []*model.Instance{two, one}[:tc.leave] {
				require.NoError(t, db.Where("network_id = ? AND instance_id = ?", network.ID, inst.ID).Delete(&model.NetworkMember{}).Error)
			}
			added := mkBackend(t, db, "new", model.InstanceStatusRunning)
			require.NoError(t, db.Create(&model.NetworkMember{NetworkID: network.ID, InstanceID: added.ID}).Error)
			if tc.global {
				scope = PlayerActionScope{}
			}
			res, err = svc.Unban("Alice", scope, nil, false)
			require.NoError(t, err)
			incomplete := tc.leave > 0 && !tc.global
			require.Equal(t, incomplete, res.ScopeIncomplete)
			require.False(t, res.UnknownTargets)
			want := []string{one.UUID, two.UUID}
			if incomplete {
				want = want[:len(want)-tc.leave]
			}
			require.ElementsMatch(t, want, worker.calls)
			require.Equal(t, len(want), res.Succeeded)
			for _, action := range worker.actions {
				require.Equal(t, "unban", action)
			}
			var rec model.BanRecord
			require.NoError(t, db.First(&rec).Error)
			require.Equal(t, incomplete, rec.Active)
			require.Equal(t, incomplete, rec.UnbannedAt == nil)
			require.ElementsMatch(t, []string{one.UUID, two.UUID}, rec.TargetUUIDs)
			wire, err := json.Marshal(rec)
			require.NoError(t, err)
			require.NotContains(t, string(wire), two.UUID)
		})
	}
}

func TestUnbanConfirmedTargetsOnly(t *testing.T) {
	for _, allFailed := range []bool{false, true} {
		name := "partial"
		if allFailed {
			name = "no-receipt"
		}
		t.Run(name, func(t *testing.T) {
			db := newPlayerTestDB(t)
			svc, worker := newUnbanService(t, db)
			one := mkBackend(t, db, "one", model.InstanceStatusRunning)
			two := mkBackend(t, db, "two", model.InstanceStatusRunning)
			mkBackend(t, db, "offline", model.InstanceStatusStopped)
			worker.fail[two.UUID] = true
			worker.fail[one.UUID] = allFailed
			scope := PlayerActionScope{}
			res, err := svc.Ban("Alice", scope, 1, nil, false)
			require.NoError(t, err)
			require.Equal(t, 2, res.Total)
			worker.fail, worker.calls = nil, nil
			mkBackend(t, db, "new", model.InstanceStatusRunning)
			res, err = svc.Unban("Alice", scope, nil, false)
			require.NoError(t, err)
			require.Equal(t, allFailed, res.ScopeIncomplete)
			require.Equal(t, allFailed, res.UnknownTargets)
			var rec model.BanRecord
			require.NoError(t, db.First(&rec).Error)
			require.Equal(t, allFailed, rec.Active)
			if allFailed {
				require.Empty(t, worker.calls)
				require.Equal(t, []string{}, rec.TargetUUIDs)
			} else {
				require.Equal(t, []string{one.UUID}, worker.calls)
				require.Equal(t, worker.calls, rec.TargetUUIDs)
			}
		})
	}
}

func TestUnbanLegacyRecords(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	one := mkBackend(t, db, "one", model.InstanceStatusRunning)
	network := model.Network{Name: "group"}
	require.NoError(t, db.Create(&network).Error)
	require.NoError(t, db.Create(&model.NetworkMember{NetworkID: network.ID, InstanceID: one.ID}).Error)
	for _, scope := range []PlayerActionScope{{NetworkID: network.ID}, {}} {
		require.NoError(t, svc.recordBan("Alice", scope, 1, nil))
		res, err := svc.Unban("Alice", scope, nil, false)
		require.NoError(t, err)
		require.True(t, res.UnknownTargets)
		require.True(t, res.ScopeIncomplete)
		require.Zero(t, res.Total)
		require.Empty(t, worker.calls)
	}
	single := PlayerActionScope{InstanceID: one.ID}
	require.NoError(t, svc.recordBan("Alice", single, 1, nil))
	res, err := svc.Unban("Alice", single, nil, false)
	require.NoError(t, err)
	require.False(t, res.ScopeIncomplete)
	require.Equal(t, []string{one.UUID}, worker.calls)
	var active []model.BanRecord
	require.NoError(t, db.Where("active = ?", true).Find(&active).Error)
	require.Len(t, active, 2)
	// 无面板记录的原生封禁仍可按范围操作。
	res, err = svc.Unban("Bob", PlayerActionScope{}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, res.Succeeded)
	require.Equal(t, []string{one.UUID, one.UUID}, worker.calls)
}

func TestBanRecordTargetsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records.db")
	for round := 0; round <= 3; round++ {
		func() {
			db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
			require.NoError(t, err)
			raw, err := db.DB()
			require.NoError(t, err)
			defer func() { require.NoError(t, raw.Close()) }()
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.BanRecord{}))
			if round == 0 {
				require.NoError(t, db.Create(&model.BanRecord{PlayerName: "Legacy", Scope: model.BanScopeGlobal, OperatorID: 1}).Error)
				require.NoError(t, db.Migrator().DropColumn(&model.BanRecord{}, "TargetUUIDs"))
				require.False(t, db.Migrator().HasColumn(&model.BanRecord{}, "TargetUUIDs"))
				return
			}
			if round == 1 {
				require.NoError(t, db.Create(&model.BanRecord{PlayerName: "Current", Scope: model.BanScopeGlobal, OperatorID: 1, TargetUUIDs: []string{"a", "b"}}).Error)
			}
			var records []model.BanRecord
			require.NoError(t, db.Order("id").Find(&records).Error)
			require.Len(t, records, 2)
			require.True(t, records[0].Active)
			require.Nil(t, records[0].TargetUUIDs)
			require.Equal(t, []string{"a", "b"}, records[1].TargetUUIDs)
			t.Logf("启动轮次 %d，旧记录仍有效，目标快照 %v", round, records[1].TargetUUIDs)
		}()
	}
}

func TestUnbanKeepsHiddenNetworkRecord(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	one := mkBackend(t, db, "one", model.InstanceStatusRunning)
	two := mkBackend(t, db, "two", model.InstanceStatusRunning)
	network := model.Network{Name: "group"}
	require.NoError(t, db.Create(&network).Error)
	require.NoError(t, db.Create(&model.NetworkMember{NetworkID: network.ID, InstanceID: two.ID}).Error)
	// 原目标 one 已离组。调用者只能查看 one 的单服台账，不能关闭隐藏的群组台账。
	require.NoError(t, svc.recordBan("Alice", PlayerActionScope{NetworkID: network.ID}, 1, []string{one.UUID}))
	require.NoError(t, svc.recordBan("Alice", PlayerActionScope{InstanceID: one.ID}, 1, []string{one.UUID}))
	res, err := svc.Unban("Alice", PlayerActionScope{}, []uint{one.ID}, true)
	require.NoError(t, err)
	require.Equal(t, 1, res.Succeeded)
	require.Equal(t, []string{one.UUID}, worker.calls)
	active, err := svc.ListBans(BanFilter{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, active, 1)
	require.Equal(t, model.BanScopeNetwork, active[0].Scope)
}
