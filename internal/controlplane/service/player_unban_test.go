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
	return &workerpb.SendPluginCommandResponse{Success: ok, Outcome: "receipt", RequestId: r.Command.RequestId}, nil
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
			name = "all-rejected"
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
	_, err = svc.Unban("Bob", PlayerActionScope{}, nil, false)
	require.ErrorIs(t, err, ErrBanNotFound)
	res, err = svc.Unban("Bob", PlayerActionScope{Native: true}, nil, false)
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
				require.NoError(t, db.Migrator().DropColumn(&model.BanRecord{}, "UncertainTargetUUIDs"))
				require.NoError(t, db.Migrator().DropColumn(&model.BanRecord{}, "UnbannedTargetUUIDs"))
				require.False(t, db.Migrator().HasColumn(&model.BanRecord{}, "UnbannedTargetUUIDs"))
				require.False(t, db.Migrator().HasColumn(&model.BanRecord{}, "UncertainTargetUUIDs"))
				require.False(t, db.Migrator().HasColumn(&model.BanRecord{}, "TargetUUIDs"))
				return
			}
			if round == 1 {
				require.NoError(t, db.Create(&model.BanRecord{PlayerName: "Current", Scope: model.BanScopeGlobal, OperatorID: 1, TargetUUIDs: []string{"a", "b"}, UncertainTargetUUIDs: []string{"c"}, UnbannedTargetUUIDs: []string{"a"}}).Error)
			}
			var records []model.BanRecord
			require.NoError(t, db.Order("id").Find(&records).Error)
			require.Len(t, records, 2)
			require.True(t, records[0].Active)
			require.Nil(t, records[0].TargetUUIDs)
			require.Nil(t, records[0].UncertainTargetUUIDs)
			require.Nil(t, records[0].UnbannedTargetUUIDs)
			require.Equal(t, []string{"a"}, records[1].UnbannedTargetUUIDs)
			require.Equal(t, []string{"c"}, records[1].UncertainTargetUUIDs)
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

// 模拟后端先执行，再丢失封禁回执。后续解封必须覆盖所有可能已生效的目标。
type lostBanReceiptWorker struct {
	workerpb.WorkerServiceClient
	missing  string
	failure  string
	banned   map[string]bool
	unbanned []string
}

func (w *lostBanReceiptWorker) SendPluginCommand(_ context.Context, r *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	resp := &workerpb.SendPluginCommandResponse{Success: true, Outcome: "receipt", RequestId: r.Command.RequestId}
	switch r.Command.Action {
	case "ban":
		w.banned[r.InstanceUuid] = true
		if r.InstanceUuid == w.missing {
			resp.Success = false
			switch w.failure {
			case "rpc":
				return nil, context.DeadlineExceeded
			case "timeout":
				resp.Error = "主线程执行超时"
			case "legacy":
				resp.Outcome = ""
			default:
				resp.Outcome = "transport"
			}
		}
	case "unban":
		w.unbanned = append(w.unbanned, r.InstanceUuid)
		w.banned[r.InstanceUuid] = false
	}
	return resp, nil
}

func TestUnbanIncludesUnacknowledgedTargets(t *testing.T) {
	for _, tc := range []struct {
		name    string
		single  bool
		failure string
	}{
		{"partial", false, "transport"},
		{"single", true, "transport"},
		{"rpc", false, "rpc"},
		{"unknown-legacy", true, "legacy"},
		{"main-thread-timeout", false, "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newPlayerTestDB(t)
			svc, _ := newUnbanService(t, db)
			a := mkBackend(t, db, "a", model.InstanceStatusRunning)
			b := mkBackend(t, db, "b", model.InstanceStatusRunning)
			w := &lostBanReceiptWorker{missing: b.UUID, failure: tc.failure, banned: map[string]bool{}}
			svc.pool.SetWorkerClientForTest("unban-test-node", w)
			scope := PlayerActionScope{}
			expected := []string{b.UUID}
			if tc.single {
				scope.InstanceID = b.ID
			}
			result, err := svc.Ban("Example", scope, 1, nil, false)
			require.NoError(t, err)
			require.Equal(t, 1, result.Failed)
			require.True(t, result.Results[len(result.Results)-1].OutcomeUnknown)
			require.True(t, w.banned[b.UUID])
			var record model.BanRecord
			require.NoError(t, db.First(&record).Error)
			require.Equal(t, []string{b.UUID}, record.UncertainTargetUUIDs)
			body, err := json.Marshal(record)
			require.NoError(t, err)
			require.NotContains(t, string(body), b.UUID)
			mkBackend(t, db, "added", model.InstanceStatusRunning)
			scope.RecordUUID = record.UUID
			if !tc.single {
				// 无权覆盖 B 时，A 的成功回执仍不能关闭整条记录。
				partial, err := svc.Unban("Example", scope, []uint{a.ID}, true)
				require.NoError(t, err)
				require.True(t, partial.ScopeIncomplete)
				require.True(t, w.banned[b.UUID])
				require.Equal(t, []string{a.UUID}, w.unbanned)
				var current model.BanRecord
				require.NoError(t, db.First(&current).Error)
				require.True(t, current.Active)
				w.unbanned = nil
			}
			res, err := svc.Unban("Example", scope, nil, false)
			require.NoError(t, err)
			require.False(t, res.ScopeIncomplete)
			require.Equal(t, expected, w.unbanned)
			require.False(t, w.banned[b.UUID])
			var current model.BanRecord
			require.NoError(t, db.First(&current).Error)
			require.False(t, current.Active)
		})
	}
}

func TestUnbanRecordRetryDoesNotExpandOrAffectReban(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	a := mkBackend(t, db, "a", model.InstanceStatusRunning)
	b := mkBackend(t, db, "b", model.InstanceStatusRunning)
	n := model.Network{Name: "group"}
	require.NoError(t, db.Create(&n).Error)
	group := PlayerActionScope{NetworkID: n.ID}
	require.NoError(t, db.Create(&model.NetworkMember{NetworkID: n.ID, InstanceID: a.ID}).Error)
	_, err := svc.Ban("Example", group, 1, nil, false)
	require.NoError(t, err)
	var record model.BanRecord
	require.NoError(t, db.First(&record).Error)
	require.NoError(t, db.Create(&model.NetworkMember{NetworkID: n.ID, InstanceID: b.ID}).Error)
	worker.calls = nil
	target := PlayerActionScope{RecordUUID: record.UUID}
	worker.onDispatch = func() {
		_, err := svc.Unban("Example", target, nil, false)
		require.ErrorIs(t, err, ErrPlayerActionPending)
		_, err = svc.Ban("example", group, 1, nil, false)
		require.ErrorIs(t, err, ErrPlayerActionPending)
	}
	res, err := svc.Unban("Example", target, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, res.Succeeded)
	require.Equal(t, []string{a.UUID}, worker.calls)
	worker.onDispatch = nil
	_, err = svc.Ban("Example", group, 1, nil, false)
	require.NoError(t, err)
	worker.calls = nil
	target.NetworkID = n.ID
	res, err = svc.Unban("Example", target, nil, false)
	require.NoError(t, err)
	require.True(t, res.AlreadyUnbanned)
	require.Zero(t, res.Total)
	require.Empty(t, worker.calls)
	active, err := svc.ListBans(BanFilter{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, active, 1)
	require.NotEqual(t, record.UUID, active[0].UUID)
}

func TestUnbanRecordRequiresMatchingVisibleScope(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	a := mkBackend(t, db, "a", model.InstanceStatusRunning)
	b := mkBackend(t, db, "b", model.InstanceStatusRunning)
	require.NoError(t, svc.recordBan("Example", PlayerActionScope{InstanceID: a.ID}, 1, []string{a.UUID}))
	var record model.BanRecord
	require.NoError(t, db.First(&record).Error)
	for _, other := range []PlayerActionScope{
		{RecordUUID: record.UUID, NetworkID: 1},
		{RecordUUID: record.UUID, InstanceID: b.ID},
		{RecordUUID: "missing"},
	} {
		_, err := svc.Unban("Example", other, nil, false)
		require.ErrorIs(t, err, ErrBanNotFound)
	}
	scope := PlayerActionScope{RecordUUID: record.UUID}
	_, err := svc.Unban("Other", scope, nil, false)
	require.ErrorIs(t, err, ErrBanNotFound)
	_, err = svc.Unban("Example", scope, []uint{b.ID}, true)
	require.ErrorIs(t, err, ErrBanNotFound)
	scope.Native = true
	_, err = svc.Unban("Example", scope, nil, false)
	require.ErrorIs(t, err, ErrInvalidBanScope)
	require.Empty(t, worker.calls)
}

func TestUnbanLegacySingleEmptySnapshot(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	one := mkBackend(t, db, "one", model.InstanceStatusRunning)
	scope := PlayerActionScope{InstanceID: one.ID}
	// 上一版本在没拿到回执时只留下 target_uuids=[]，新列在数据库里为 NULL。
	require.NoError(t, svc.recordBan("LegacySingle", scope, 1, []string{}))
	var old model.BanRecord
	require.NoError(t, db.First(&old).Error)
	require.Nil(t, old.UncertainTargetUUIDs)
	require.Equal(t, []string{}, old.TargetUUIDs)
	result, err := svc.Unban("LegacySingle", PlayerActionScope{RecordUUID: old.UUID}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Succeeded)
	require.Equal(t, []string{one.UUID}, worker.calls)
	// 新版本对明确拒绝与回执未知分别存储，不能因单服兼容而向确知未封禁的实例下发。
	worker.fail[one.UUID] = true
	_, err = svc.Ban("Rejected", scope, 1, nil, false)
	require.NoError(t, err)
	var current model.BanRecord
	require.NoError(t, db.Where("player_name = ?", "Rejected").First(&current).Error)
	require.Equal(t, []string{}, current.UncertainTargetUUIDs)
	worker.calls = nil
	result, err = svc.Unban("Rejected", PlayerActionScope{RecordUUID: current.UUID}, nil, false)
	require.NoError(t, err)
	require.Zero(t, result.Total)
	require.Empty(t, worker.calls)
}

func TestUnbanRetrySkipsCompletedTargetsAfterReban(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, worker := newUnbanService(t, db)
	a := mkBackend(t, db, "a", model.InstanceStatusRunning)
	b := mkBackend(t, db, "b", model.InstanceStatusRunning)
	_, err := svc.Ban("Example", PlayerActionScope{}, 1, nil, false)
	require.NoError(t, err)
	var record model.BanRecord
	require.NoError(t, db.First(&record).Error)
	target := PlayerActionScope{RecordUUID: record.UUID}
	worker.calls = nil
	worker.fail[b.UUID] = true
	part, err := svc.Unban("Example", target, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, part.Failed)
	require.Equal(t, 1, part.Succeeded)
	require.Equal(t, []string{a.UUID, b.UUID}, worker.calls)
	var pending model.BanRecord
	require.NoError(t, db.First(&pending).Error)
	require.True(t, pending.Active)
	require.Equal(t, []string{a.UUID}, pending.UnbannedTargetUUIDs)
	// 模拟面板重启。重试旧记录不能影响 A 后来单独下发的封禁。
	svc = NewPlayerService(db, svc.pool)
	_, err = svc.Ban("Example", PlayerActionScope{InstanceID: a.ID}, 1, nil, false)
	require.NoError(t, err)
	worker.calls = nil
	worker.fail[b.UUID] = false
	result, err := svc.Unban("Example", target, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Succeeded)
	require.Equal(t, []string{b.UUID}, worker.calls)
	var closed model.BanRecord
	require.NoError(t, db.First(&closed, record.ID).Error)
	require.False(t, closed.Active)
	require.Equal(t, []string{a.UUID, b.UUID}, closed.UnbannedTargetUUIDs)
	body, err := json.Marshal(closed)
	require.NoError(t, err)
	require.NotContains(t, string(body), a.UUID)
	active, err := svc.ListBans(BanFilter{ActiveOnly: true})
	require.NoError(t, err)
	require.Len(t, active, 1)
	require.Equal(t, a.ID, active[0].ScopeID)
}

// 已下发的解封没有收到回执时，重试旧记录必须保护后来重新生效的同名封禁。
type pendingTargetWorker struct {
	workerpb.WorkerServiceClient
	failUnban  string
	banOutcome string
	status     map[string]bool
	unbans     []string
}

func (w *pendingTargetWorker) SendPluginCommand(_ context.Context, r *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	id := r.InstanceUuid
	resp := &workerpb.SendPluginCommandResponse{RequestId: r.Command.RequestId, Outcome: "receipt", Success: true}
	switch r.Command.Action {
	case "ban":
		if w.banOutcome != "not_sent" {
			w.status[id] = true
		}
		if w.banOutcome != "" {
			resp.Success = false
			resp.Outcome = w.banOutcome
			resp.Error = "探针未连接"
		}
	case "unban":
		w.unbans = append(w.unbans, id)
		w.status[id] = false
		if w.failUnban == id {
			resp.Success = false
			resp.Outcome = "transport"
			resp.Error = "探针未连接"
		}
	}
	return resp, nil
}

func TestUnbanPendingTargetProtectsNewerBan(t *testing.T) {
	for _, tc := range []struct{ name, oldName, newName, secondOutcome string }{
		{"confirmed", "Example", "Example", ""},
		{"uncertain", "Example", "example", "transport"},
		{"localized", "Éxample", "éXample", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newPlayerTestDB(t)
			svc, _ := newUnbanService(t, db)
			a := mkBackend(t, db, "a", model.InstanceStatusRunning)
			b := mkBackend(t, db, "b", model.InstanceStatusRunning)
			w := &pendingTargetWorker{failUnban: b.UUID, status: map[string]bool{}}
			svc.pool.SetWorkerClientForTest("unban-test-node", w)
			_, err := svc.Ban(tc.oldName, PlayerActionScope{}, 1, nil, false)
			require.NoError(t, err)
			var record model.BanRecord
			require.NoError(t, db.First(&record).Error)
			target := PlayerActionScope{RecordUUID: record.UUID}
			first, err := svc.Unban(tc.oldName, target, nil, false)
			require.NoError(t, err)
			require.Equal(t, 1, first.Succeeded)
			require.True(t, first.Results[1].OutcomeUnknown)
			require.False(t, w.status[b.UUID])
			w.failUnban = ""
			w.banOutcome = tc.secondOutcome
			_, err = svc.Ban(tc.newName, PlayerActionScope{InstanceID: b.ID}, 1, nil, false)
			require.NoError(t, err)
			w.unbans = nil
			// 重启后再次操作旧记录，必须按实际落库的目标和回执重新核对。
			svc = NewPlayerService(db, svc.pool)
			next, err := svc.Unban(tc.oldName, target, []uint{a.ID, b.ID}, true)
			require.NoError(t, err)
			require.True(t, next.ScopeIncomplete)
			require.True(t, next.RecheckRequired)
			require.Zero(t, next.Total)
			require.Empty(t, w.unbans)
			require.True(t, w.status[b.UUID])
			var old model.BanRecord
			require.NoError(t, db.First(&old, record.ID).Error)
			require.True(t, old.Active)
			require.Equal(t, []string{a.UUID}, old.UnbannedTargetUUIDs)
			encoded, err := json.Marshal(next)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), b.UUID)
		})
	}
}

func TestUnbanNewerRecordOnlyProtectsPendingTargets(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, w := newUnbanService(t, db)
	a := mkBackend(t, db, "a", model.InstanceStatusRunning)
	b := mkBackend(t, db, "b", model.InstanceStatusRunning)
	c := mkBackend(t, db, "c", model.InstanceStatusRunning)
	require.NoError(t, svc.recordBan("Example", PlayerActionScope{}, 1, []string{a.UUID, b.UUID}))
	var first model.BanRecord
	require.NoError(t, db.First(&first).Error)
	// 操作员只看得见 a、b；更新的群组当前只包含 c，但封禁时也覆盖 a、b。
	group := model.Network{Name: "private"}
	require.NoError(t, db.Create(&group).Error)
	require.NoError(t, db.Create(&model.NetworkMember{NetworkID: group.ID, InstanceID: c.ID}).Error)
	newer := model.BanRecord{Scope: model.BanScopeNetwork, ScopeID: group.ID, PlayerName: "example", TargetUUIDs: []string{a.UUID, b.UUID, c.UUID}, UnbannedTargetUUIDs: []string{a.UUID}, OperatorID: 1, Active: true}
	require.NoError(t, db.Create(&newer).Error)
	result, err := svc.Unban("Example", PlayerActionScope{RecordUUID: first.UUID}, []uint{a.ID, b.ID}, true)
	require.NoError(t, err)
	require.Equal(t, []string{a.UUID}, w.calls)
	require.True(t, result.RecheckRequired)
	require.True(t, result.ScopeIncomplete)
	require.Equal(t, 1, result.Succeeded)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(raw), newer.UUID)
	require.NotContains(t, string(raw), group.Name)
	require.NotContains(t, string(raw), b.UUID)
	require.NotContains(t, string(raw), c.UUID)
	var old model.BanRecord
	require.NoError(t, db.First(&old, first.ID).Error)
	require.True(t, old.Active)
	require.Equal(t, []string{a.UUID}, old.UnbannedTargetUUIDs)
}

func TestUnbanExcludesDefinitelyUnsentTarget(t *testing.T) {
	db := newPlayerTestDB(t)
	svc, _ := newUnbanService(t, db)
	b := mkBackend(t, db, "b", model.InstanceStatusRunning)
	// 该服已有独立封禁，且 Worker 明确未发出本次命令。
	w := &pendingTargetWorker{banOutcome: "not_sent", status: map[string]bool{b.UUID: true}}
	svc.pool.SetWorkerClientForTest("unban-test-node", w)
	result, err := svc.Ban("Example", PlayerActionScope{InstanceID: b.ID}, 1, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Failed)
	require.False(t, result.Results[0].OutcomeUnknown)
	var record model.BanRecord
	require.NoError(t, db.First(&record).Error)
	require.Equal(t, []string{}, record.UncertainTargetUUIDs)
	require.Empty(t, record.TargetUUIDs)
	result, err = svc.Unban("Example", PlayerActionScope{RecordUUID: record.UUID}, nil, false)
	require.NoError(t, err)
	require.Zero(t, result.Total)
	require.Empty(t, w.unbans)
	require.True(t, w.status[b.UUID])
}
