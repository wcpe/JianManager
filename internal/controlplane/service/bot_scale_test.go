package service

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	grpcapi "google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type fakeBotScaleWorker struct {
	workerpb.WorkerServiceClient
	listed             int
	listErr            error
	listNil            bool
	setBehaviorCalls   []*workerpb.SetBotBehaviorRequest
	createBotCalls     []*workerpb.CreateBotRequest
	deleteBotCalls     []*workerpb.DeleteBotRequest
	commandCalls       []*workerpb.SendBotCommandRequest
	listBotsResponse   *workerpb.ListBotsResponse
	setBehaviorSuccess bool
}

func (w *fakeBotScaleWorker) ListBots(context.Context, *workerpb.ListBotsRequest, ...grpcapi.CallOption) (*workerpb.ListBotsResponse, error) {
	w.listed++
	if w.listErr != nil || w.listNil {
		return nil, w.listErr
	}
	if w.listBotsResponse != nil {
		return w.listBotsResponse, nil
	}
	return &workerpb.ListBotsResponse{}, nil
}

func (w *fakeBotScaleWorker) SetBotBehavior(_ context.Context, req *workerpb.SetBotBehaviorRequest, _ ...grpcapi.CallOption) (*workerpb.SetBotBehaviorResponse, error) {
	w.setBehaviorCalls = append(w.setBehaviorCalls, req)
	if !w.setBehaviorSuccess {
		return &workerpb.SetBotBehaviorResponse{Success: false, Error: "切换失败"}, nil
	}
	return &workerpb.SetBotBehaviorResponse{Success: true}, nil
}

func (w *fakeBotScaleWorker) SendBotCommand(_ context.Context, req *workerpb.SendBotCommandRequest, _ ...grpcapi.CallOption) (*workerpb.SendBotCommandResponse, error) {
	w.commandCalls = append(w.commandCalls, req)
	return &workerpb.SendBotCommandResponse{Success: true}, nil
}

func (w *fakeBotScaleWorker) CreateBot(_ context.Context, req *workerpb.CreateBotRequest, _ ...grpcapi.CallOption) (*workerpb.CreateBotResponse, error) {
	w.createBotCalls = append(w.createBotCalls, req)
	return &workerpb.CreateBotResponse{Success: true, Status: "connecting"}, nil
}

func (w *fakeBotScaleWorker) DeleteBot(_ context.Context, req *workerpb.DeleteBotRequest, _ ...grpcapi.CallOption) (*workerpb.DeleteBotResponse, error) {
	w.deleteBotCalls = append(w.deleteBotCalls, req)
	return &workerpb.DeleteBotResponse{Success: true}, nil
}

func newBotScaleDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.Instance{}, &model.BotStressSession{}, &model.BotLoadBatch{}, &model.Bot{}))
	return db
}

func createBotScaleNode(t *testing.T, db *gorm.DB, name, uuid string) model.Node {
	t.Helper()
	node := model.Node{Name: name, UUID: uuid, Host: "127.0.0.1", GRPCPort: 9100, WSPort: 9200, Secret: "secret", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	return node
}

func createBotScaleInstance(t *testing.T, db *gorm.DB, nodeID uint, name string, port int) model.Instance {
	t.Helper()
	inst := model.Instance{
		NodeID:       nodeID,
		Name:         name,
		Type:         model.InstanceTypeMinecraftJava,
		Role:         model.InstanceRoleBackend,
		ProcessType:  model.ProcessTypeDirect,
		Status:       model.InstanceStatusRunning,
		StartCommand: "java -jar server.jar",
		WorkDir:      "/srv/" + name,
		ServerPort:   port,
	}
	require.NoError(t, db.Create(&inst).Error)
	return inst
}

func createBotScaleBot(t *testing.T, db *gorm.DB, instanceID uint, name string, status model.BotStatus, behavior string) model.Bot {
	t.Helper()
	bot := model.Bot{InstanceID: instanceID, Name: name, Status: status, Behavior: behavior, Config: `{"auth":"offline"}`}
	require.NoError(t, db.Create(&bot).Error)
	return bot
}

func TestBotScaleMissingRuntimeAfterWorkerRestart(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "node", "sandbox-node")
	inst := createBotScaleInstance(t, db, node.ID, "game", 25565)
	item := createBotScaleBot(t, db, inst.ID, "visitor", model.BotStatusConnected, "idle")
	require.NoError(t, db.Model(&item).Update("desired_state", model.BotDesiredRunning).Error)

	// 未取到快照不能认定进程已经离开。
	before, err := svc.GetByID(item.ID)
	require.NoError(t, err)
	require.Equal(t, model.BotStatusConnected, before.Status)

	worker := &fakeBotScaleWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	list, err := svc.ListPaged(BotListQuery{}, nil, false)
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	require.Equal(t, model.BotStatusDisconnected, list.Items[0].Status)
	require.Equal(t, model.BotDesiredRunning, list.Items[0].DesiredState)
	require.Equal(t, botStatusErrorCodeMissing, list.Items[0].LastError)
	summary, err := svc.Summary(BotFilter{}, "", nil, false)
	require.NoError(t, err)
	require.Zero(t, summary.ByStatus["connected"])

	worker.listBotsResponse = &workerpb.ListBotsResponse{Bots: []*workerpb.BotInfo{{BotUuid: item.UUID, Status: "connected"}}}
	live, err := svc.GetByID(item.ID)
	require.NoError(t, err)
	require.Equal(t, model.BotStatusConnected, live.Status)
	require.Empty(t, live.LastError)
	worker.listBotsResponse = nil
	gone, err := svc.GetByID(item.ID)
	require.NoError(t, err)
	require.Equal(t, model.BotStatusDisconnected, gone.Status)
}

func TestBotScaleServiceListSummaryAndWorkerRefresh(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	nodeA := createBotScaleNode(t, db, "节点A", "node-a")
	nodeB := createBotScaleNode(t, db, "节点B", "node-b")
	instA := createBotScaleInstance(t, db, nodeA.ID, "生存服", 25565)
	instB := createBotScaleInstance(t, db, nodeB.ID, "空岛服", 25566)
	botA := createBotScaleBot(t, db, instA.ID, "GuardBot", model.BotStatusConnecting, "guard")
	createBotScaleBot(t, db, instB.ID, "PatrolBot", model.BotStatusError, "patrol")

	worker := &fakeBotScaleWorker{setBehaviorSuccess: true, listBotsResponse: &workerpb.ListBotsResponse{Bots: []*workerpb.BotInfo{{BotUuid: botA.UUID, Status: "connected"}}}}
	pool.SetWorkerClientForTest(nodeA.UUID, worker)

	query := BotListQuery{Filter: BotFilter{NodeID: &nodeA.ID}, Page: 0, PageSize: 200}
	list, err := svc.ListPaged(query, []uint{instA.ID}, true)
	require.NoError(t, err)
	require.Equal(t, int64(1), list.Total)
	require.Equal(t, 1, list.Page)
	require.Equal(t, 100, list.PageSize)
	require.Len(t, list.Items, 1)
	require.Equal(t, model.BotStatusConnected, list.Items[0].Status)
	require.Equal(t, 1, worker.listed)

	summary, err := svc.Summary(BotFilter{}, "node", []uint{instA.ID}, true)
	require.NoError(t, err)
	require.Equal(t, int64(1), summary.Total)
	require.Equal(t, int64(1), summary.ByStatus[string(model.BotStatusConnected)])
	require.Equal(t, "node", summary.GroupBy)
	require.Len(t, summary.Groups, 1)
	require.Equal(t, "节点A", summary.Groups[0].Label)
	require.Equal(t, int64(1), summary.Groups[0].Online)
}

func TestBotScaleBatchDelegatesAndSkipsOutOfScope(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	nodeA := createBotScaleNode(t, db, "节点A", "node-a")
	nodeB := createBotScaleNode(t, db, "节点B", "node-b")
	instA := createBotScaleInstance(t, db, nodeA.ID, "生存服", 25565)
	instB := createBotScaleInstance(t, db, nodeB.ID, "空岛服", 25566)
	botA := createBotScaleBot(t, db, instA.ID, "GuardBot", model.BotStatusConnected, "idle")
	botB := createBotScaleBot(t, db, instB.ID, "PatrolBot", model.BotStatusConnected, "idle")
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(nodeA.UUID, worker)

	res, err := svc.Batch(BotBatchRequest{
		Action:   BotBatchSetBehavior,
		IDs:      []uint{botA.ID, botB.ID, 99999},
		Behavior: "follow",
		Target:   new("Steve"),
	}, []uint{instA.ID}, true)
	require.NoError(t, err)
	require.Equal(t, 1, res.Requested)
	require.Equal(t, 1, res.Succeeded)
	require.Equal(t, 0, res.Failed)
	require.Equal(t, 2, res.Skipped)
	require.Len(t, worker.setBehaviorCalls, 1)
	require.Equal(t, botA.UUID, worker.setBehaviorCalls[0].BotUuid)
	require.Equal(t, "follow", worker.setBehaviorCalls[0].Behavior)
	require.Equal(t, "Steve", worker.setBehaviorCalls[0].Target)

	var updatedA model.Bot
	require.NoError(t, db.First(&updatedA, botA.ID).Error)
	require.Equal(t, "follow", updatedA.Behavior)
	var updatedB model.Bot
	require.NoError(t, db.First(&updatedB, botB.ID).Error)
	require.Equal(t, "idle", updatedB.Behavior)
}

func TestBotServiceUpdateBehaviorSeparatesFleetLedger(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点A", "node-a")
	instance := createBotScaleInstance(t, db, node.ID, "生存服", 25565)
	legacy := createBotScaleBot(t, db, instance.ID, "legacy", model.BotStatusConnected, "idle")
	fleetBatch := createBotScaleBot(t, db, instance.ID, "fleet-batch", model.BotStatusConnected, "idle")
	fleetSession := createBotScaleBot(t, db, instance.ID, "fleet-session", model.BotStatusConnected, "idle")
	loadBatchID, stressSessionID := uint(11), uint(12)
	require.NoError(t, db.Model(&fleetBatch).Update("load_batch_id", loadBatchID).Error)
	require.NoError(t, db.Model(&fleetSession).Update("stress_session_id", stressSessionID).Error)
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(node.UUID, worker)

	for _, botID := range []uint{fleetBatch.ID, fleetSession.ID} {
		err := svc.UpdateBehavior(botID, "guard", "")
		require.ErrorIs(t, err, ErrBotFleetManaged)
	}
	require.Empty(t, worker.setBehaviorCalls)

	require.NoError(t, svc.UpdateBehavior(legacy.ID, "follow", "Steve"))
	require.Len(t, worker.setBehaviorCalls, 1)
	for _, bot := range []model.Bot{fleetBatch, fleetSession} {
		var loaded model.Bot
		require.NoError(t, db.First(&loaded, bot.ID).Error)
		require.Equal(t, "idle", loaded.Behavior)
	}
	var loadedLegacy model.Bot
	require.NoError(t, db.First(&loadedLegacy, legacy.ID).Error)
	require.Equal(t, "follow", loadedLegacy.Behavior)

	require.ErrorIs(t, svc.SendCommand(fleetBatch.ID, "/say hello"), ErrBotFleetManaged)
	require.Empty(t, worker.commandCalls)
	require.NoError(t, svc.SendCommand(legacy.ID, "/say hello"))
	require.Len(t, worker.commandCalls, 1)
	require.Len(t, worker.setBehaviorCalls, 1)
}

func TestBotServiceUpdateBehaviorWorkerFailureKeepsLedger(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点A", "node-a")
	instance := createBotScaleInstance(t, db, node.ID, "生存服", 25565)
	bot := createBotScaleBot(t, db, instance.ID, "legacy", model.BotStatusConnected, "idle")
	worker := &fakeBotScaleWorker{setBehaviorSuccess: false}
	pool.SetWorkerClientForTest(node.UUID, worker)

	require.Error(t, svc.UpdateBehavior(bot.ID, "follow", "Steve"))
	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "idle", loaded.Behavior)
}

func TestBotServiceBatchSetBehaviorSeparatesFleetLedger(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点A", "node-a")
	instance := createBotScaleInstance(t, db, node.ID, "生存服", 25565)
	legacy := createBotScaleBot(t, db, instance.ID, "legacy", model.BotStatusConnected, "idle")
	fleetBatch := createBotScaleBot(t, db, instance.ID, "fleet-batch", model.BotStatusConnected, "idle")
	fleetSession := createBotScaleBot(t, db, instance.ID, "fleet-session", model.BotStatusConnected, "idle")
	loadBatchID, stressSessionID := uint(11), uint(12)
	require.NoError(t, db.Model(&fleetBatch).Update("load_batch_id", loadBatchID).Error)
	require.NoError(t, db.Model(&fleetSession).Update("stress_session_id", stressSessionID).Error)
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(node.UUID, worker)

	result, err := svc.Batch(BotBatchRequest{
		Action: BotBatchSetBehavior, IDs: []uint{legacy.ID, fleetBatch.ID, fleetSession.ID}, Behavior: "guard",
	}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 3, result.Requested)
	require.Equal(t, 1, result.Succeeded)
	require.Equal(t, 2, result.Failed)
	require.Len(t, result.Errors, 2)
	for _, item := range result.Errors {
		require.Equal(t, BotFleetManagedErrorCode, item.ErrorCode)
	}
	require.Len(t, worker.setBehaviorCalls, 1)
	require.Equal(t, legacy.UUID, worker.setBehaviorCalls[0].BotUuid)

	for _, test := range []struct {
		id       uint
		behavior string
	}{{legacy.ID, "guard"}, {fleetBatch.ID, "idle"}, {fleetSession.ID, "idle"}} {
		var loaded model.Bot
		require.NoError(t, db.First(&loaded, test.id).Error)
		require.Equal(t, test.behavior, loaded.Behavior)
	}
}

func TestBotServiceBatchSetBehaviorWorkerFailureKeepsLedger(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点A", "node-a")
	instance := createBotScaleInstance(t, db, node.ID, "生存服", 25565)
	bot := createBotScaleBot(t, db, instance.ID, "legacy", model.BotStatusConnected, "idle")
	pool.SetWorkerClientForTest(node.UUID, &fakeBotScaleWorker{setBehaviorSuccess: false})

	result, err := svc.Batch(BotBatchRequest{Action: BotBatchSetBehavior, IDs: []uint{bot.ID}, Behavior: "guard"}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Failed)
	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "idle", loaded.Behavior)
}

func TestBotScaleDeletedTargetUsesRecordedWorkerForObservationOnly(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "node", "sandbox-node")
	inst := createBotScaleInstance(t, db, node.ID, "game", 25565)
	missing := createBotScaleBot(t, db, inst.ID, "missing", model.BotStatusConnected, "idle")
	live := createBotScaleBot(t, db, inst.ID, "live", model.BotStatusConnecting, "idle")
	require.NoError(t, db.Model(&model.Bot{}).Where("instance_id = ?", inst.ID).
		Updates(map[string]any{"desired_state": model.BotDesiredRunning, "worker_id": node.UUID}).Error)
	require.NoError(t, db.Delete(&inst).Error)

	// 目标已删除和节点暂时离线都不能证明 Bot 已经消失。
	before, err := svc.GetByID(missing.ID)
	require.NoError(t, err)
	require.Equal(t, model.BotStatusConnected, before.Status)

	worker := &fakeBotScaleWorker{listBotsResponse: &workerpb.ListBotsResponse{
		Bots: []*workerpb.BotInfo{{BotUuid: live.UUID, Status: "connected"}},
	}}
	pool.SetWorkerClientForTest(node.UUID, worker)
	list, err := svc.ListPaged(BotListQuery{}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, worker.listed)
	require.Len(t, list.Items, 2)
	require.Equal(t, model.BotStatusDisconnected, list.Items[0].Status)
	require.Equal(t, botStatusErrorCodeMissing, list.Items[0].LastError)
	require.Equal(t, model.BotDesiredRunning, list.Items[0].DesiredState)
	require.Equal(t, missing.DesiredStateGeneration, list.Items[0].DesiredStateGeneration)
	require.Equal(t, missing.Config, list.Items[0].Config)
	require.Equal(t, model.BotStatusConnected, list.Items[1].Status)

	worker.listBotsResponse = nil
	after, err := svc.GetByID(live.ID)
	require.NoError(t, err)
	require.Equal(t, model.BotStatusDisconnected, after.Status)
	summary, err := svc.Summary(BotFilter{}, "", nil, false)
	require.NoError(t, err)
	require.Zero(t, summary.ByStatus["connected"])
	require.EqualValues(t, 2, summary.ByStatus["disconnected"])
	require.Error(t, svc.SendCommand(live.ID, "test"))
	require.Empty(t, worker.commandCalls)
}

func TestBotScaleOrphanReconcileOnWorkerReconnect(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "node", "sandbox-node")
	inst := createBotScaleInstance(t, db, node.ID, "game", 25565)
	bot := createBotScaleBot(t, db, inst.ID, "visitor", model.BotStatusConnected, "idle")
	worker := &fakeBotScaleWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	result, err := svc.Batch(BotBatchRequest{Action: BotBatchStart, IDs: []uint{bot.ID}}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Succeeded)
	require.NoError(t, db.First(&bot, bot.ID).Error)
	require.Equal(t, node.UUID, bot.WorkerID)
	require.NoError(t, svc.ReconcileOrphanedBots(t.Context(), node.UUID))
	require.Zero(t, worker.listed)
	require.NoError(t, db.Delete(&inst).Error)
	require.NoError(t, svc.ReconcileOrphanedBots(t.Context(), "other-worker"))
	summary, err := svc.Summary(BotFilter{}, "", nil, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, summary.ByStatus["connecting"])
	worker.listErr = context.DeadlineExceeded
	require.ErrorIs(t, svc.ReconcileOrphanedBots(t.Context(), node.UUID), context.DeadlineExceeded)
	worker.listErr, worker.listNil = nil, true
	require.Error(t, svc.ReconcileOrphanedBots(t.Context(), node.UUID))
	summary, err = svc.Summary(BotFilter{}, "", nil, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, summary.ByStatus["connecting"])
	worker.listNil = false
	for range 2 {
		require.NoError(t, svc.ReconcileOrphanedBots(t.Context(), node.UUID))
	}
	require.Equal(t, 3, worker.listed)
	summary, err = svc.Summary(BotFilter{}, "", nil, false)
	require.NoError(t, err)
	require.Zero(t, summary.ByStatus["connecting"])
	require.EqualValues(t, 1, summary.ByStatus["disconnected"])
}

func TestBotIndependentControlRejectsManagedTargets(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "test", "node")
	inst := createBotScaleInstance(t, db, node.ID, "hub", 25565)
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(node.UUID, worker)
	independent := createBotScaleBot(t, db, inst.ID, "solo", model.BotStatusStopped, "idle")
	for _, field := range []string{"stress_session_id", "load_batch_id"} {
		managed := createBotScaleBot(t, db, inst.ID, field, model.BotStatusConnected, "roam")
		require.NoError(t, db.Model(&managed).Update(field, 12).Error)
		require.ErrorIs(t, svc.SendCommand(managed.ID, "/list"), ErrBotFleetManaged)
		require.ErrorIs(t, svc.Delete(managed.ID), ErrBotFleetManaged)
		for _, a := range []BotBatchAction{BotBatchStart, BotBatchStop, BotBatchDelete, BotBatchSetBehavior} {
			r, err := svc.Batch(BotBatchRequest{Action: a, IDs: []uint{managed.ID, independent.ID}, Behavior: "idle"}, nil, false)
			require.NoError(t, err)
			require.Equal(t, 1, r.Failed)
			require.Equal(t, BotFleetManagedErrorCode, r.Errors[0].ErrorCode)
			require.Equal(t, managed.ID, r.Errors[0].BotID)
			if a == BotBatchStart {
				require.Equal(t, 1, r.Succeeded)
			}
			if a == BotBatchDelete {
				independent = createBotScaleBot(t, db, inst.ID, "next_"+field, model.BotStatusStopped, "idle")
			}
		}
		var after model.Bot
		require.NoError(t, db.First(&after, managed.ID).Error)
		require.Equal(t, model.BotStatusConnected, after.Status)
		require.Equal(t, "roam", after.Behavior)
	}
	require.Empty(t, worker.commandCalls)
	require.Len(t, worker.createBotCalls, 2)
}
