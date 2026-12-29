package service

import (
	"context"
	"testing"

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
	onDispatch func()
}

func (w *unbanWorker) SendPluginCommand(_ context.Context, r *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.calls = append(w.calls, r.InstanceUuid)
	if w.onDispatch != nil {
		w.onDispatch()
	}
	ok := r.Wait && r.Command.Action == "unban" && !w.fail[r.InstanceUuid]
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
			require.NoError(t, svc.recordBan("Alice", PlayerActionScope{}, 1))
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
				require.NoError(t, svc.recordBan("Alice", PlayerActionScope{InstanceID: inst.ID}, 1))
			}
			require.NoError(t, svc.recordBan("Alice", PlayerActionScope{NetworkID: net.ID}, 1))
			require.NoError(t, svc.recordBan("Alice", PlayerActionScope{}, 1))
			require.NoError(t, svc.recordBan("Bob", PlayerActionScope{}, 1))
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
	require.NoError(t, svc.recordBan("Alice", scope, 1))
	worker.onDispatch = func() {
		require.NoError(t, svc.recordBan("Alice", PlayerActionScope{InstanceID: backend.ID, Reason: "new"}, 1))
	}
	res, err := svc.Unban("Alice", scope, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, res.Succeeded)
	var active []model.BanRecord
	require.NoError(t, db.Where("active = ?", true).Find(&active).Error)
	require.Len(t, active, 1)
	require.Equal(t, "new", active[0].Reason)
}
