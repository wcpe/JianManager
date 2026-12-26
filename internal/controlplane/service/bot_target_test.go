package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestBotCreatePersistsAndDelegatesTarget(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点T", "node-target-create")
	instance := createBotScaleInstance(t, db, node.ID, "目标服", 25565)
	worker := &fakeBotScaleWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)

	bot, err := svc.Create(CreateBotRequest{
		InstanceID: instance.ID, Name: "TargetBot", Config: `{"auth":"offline"}`,
		Behavior: "follow", Target: "Steve",
	})
	require.NoError(t, err)
	require.Equal(t, "Steve", bot.Target)
	require.Len(t, worker.createBotCalls, 1)
	require.Equal(t, "follow", worker.createBotCalls[0].Behavior)
	require.Equal(t, "Steve", worker.createBotCalls[0].Target)

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "Steve", loaded.Target)
}

func TestBotUpdateBehaviorWithoutTargetPreservesExistingTarget(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点T", "node-target-preserve")
	instance := createBotScaleInstance(t, db, node.ID, "目标服", 25565)
	bot := createBotScaleBot(t, db, instance.ID, "legacy-target", model.BotStatusConnected, "idle")
	require.NoError(t, db.Model(&model.Bot{}).Where("id = ?", bot.ID).Update("target", "Steve").Error)
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(node.UUID, worker)

	require.NoError(t, svc.UpdateBehavior(bot.ID, "follow", "", false))
	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "Steve", loaded.Target)
	require.Equal(t, "Steve", worker.setBehaviorCalls[0].Target)
}

func TestBotUpdateBehaviorDelegatesAndPersistsTarget(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点T", "node-target-update")
	instance := createBotScaleInstance(t, db, node.ID, "目标服", 25565)
	bot := createBotScaleBot(t, db, instance.ID, "legacy-target", model.BotStatusConnected, "idle")
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(node.UUID, worker)

	require.NoError(t, svc.UpdateBehavior(bot.ID, "follow", "Alex"))
	require.Len(t, worker.setBehaviorCalls, 1)
	require.Equal(t, "follow", worker.setBehaviorCalls[0].Behavior)
	require.Equal(t, "Alex", worker.setBehaviorCalls[0].Target)

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "follow", loaded.Behavior)
	require.Equal(t, "Alex", loaded.Target)
}

func TestBotBatchSetBehaviorPersistsTarget(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点T", "node-target-batch")
	instance := createBotScaleInstance(t, db, node.ID, "目标服", 25565)
	bot := createBotScaleBot(t, db, instance.ID, "batch-target", model.BotStatusConnected, "idle")
	worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
	pool.SetWorkerClientForTest(node.UUID, worker)

	result, err := svc.Batch(BotBatchRequest{
		Action: BotBatchSetBehavior, IDs: []uint{bot.ID}, Behavior: "follow", Target: new("Alex"),
	}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Succeeded)
	require.Len(t, worker.setBehaviorCalls, 1)
	require.Equal(t, "Alex", worker.setBehaviorCalls[0].Target)

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "follow", loaded.Behavior)
	require.Equal(t, "Alex", loaded.Target)

	result, err = svc.Batch(BotBatchRequest{
		Action: BotBatchSetBehavior, IDs: []uint{bot.ID}, Behavior: "idle", Target: new(""),
	}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Succeeded)
	require.Len(t, worker.setBehaviorCalls, 2)
	require.Empty(t, worker.setBehaviorCalls[1].Target)
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Empty(t, loaded.Target)
}

func TestBotBatchSetBehaviorPreservesEachOmittedTarget(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	req := BotBatchRequest{Action: BotBatchSetBehavior, Behavior: "idle"}
	workers := make(map[uint]*fakeBotScaleWorker)
	want := make(map[uint]string)
	for _, target := range []string{"Alex", "Steve"} {
		node := createBotScaleNode(t, db, target, "node-"+target)
		instance := createBotScaleInstance(t, db, node.ID, "instance-"+target, 25565)
		bot := createBotScaleBot(t, db, instance.ID, "bot-"+target, model.BotStatusConnected, "follow")
		require.NoError(t, db.Model(&model.Bot{}).Where("id = ?", bot.ID).Update("target", target).Error)
		worker := &fakeBotScaleWorker{setBehaviorSuccess: true}
		pool.SetWorkerClientForTest(node.UUID, worker)
		workers[bot.ID], want[bot.ID] = worker, target
		req.IDs = append(req.IDs, bot.ID)
	}
	result, err := svc.Batch(req, nil, false)
	require.NoError(t, err)
	require.Equal(t, 2, result.Succeeded)
	for id, worker := range workers {
		require.Len(t, worker.setBehaviorCalls, 1)
		require.Equal(t, want[id], worker.setBehaviorCalls[0].Target)
		var loaded model.Bot
		require.NoError(t, db.First(&loaded, id).Error)
		require.Equal(t, want[id], loaded.Target)
		require.Equal(t, "idle", loaded.Behavior)
	}
}

func TestBuildRunningBotLoadAssignmentCarriesTarget(t *testing.T) {
	session := &model.BotStressSession{UUID: "session-target", Config: `{"server":"127.0.0.1","port":25565}`}
	bot := &model.Bot{UUID: "bot-target", Name: "TargetBot", Target: "Steve", CohortKey: "c1", DesiredStateGeneration: 2}
	instance := &model.Instance{UUID: "instance-target"}
	allocation := BotLoadAllocation{ConnectStartAt: time.UnixMilli(1_700_000_000_000), ConnectIntervalMS: 1000}

	assignment, err := buildRunningBotLoadAssignment(
		bot, session, instance, botLoadConnectionConfig{Server: "127.0.0.1", Port: 25565},
		allocation, 0, 1, "", 0,
	)
	require.NoError(t, err)
	require.Equal(t, "Steve", assignment.Target)
	require.NotEmpty(t, botLoadAssignmentConfigHash(assignment))
}

func TestBotLoadAssignmentConfigHashIncludesTarget(t *testing.T) {
	base := &workerpb.BotAssignment{
		BotUuid: "b1", InstanceUuid: "i1", SessionUuid: "s1",
		Name: "b1", Host: "127.0.0.1", Port: 25565,
	}
	changed := &workerpb.BotAssignment{
		BotUuid: "b1", InstanceUuid: "i1", SessionUuid: "s1",
		Name: "b1", Host: "127.0.0.1", Port: 25565, Target: "Steve",
	}
	require.NotEqual(t, botLoadAssignmentConfigHash(base), botLoadAssignmentConfigHash(changed))
}

func TestBotStressSession_CreatePersistsTargetAndSnapshot(t *testing.T) {
	db := newBotStressSessionTestDB(t)
	inst := createBotStressInstance(t, db)
	svc := newBotStressSessionService(t, db)

	sess, err := svc.Create(CreateBotStressSessionRequest{
		InstanceID: inst.ID, Count: 1, Behavior: "follow", Target: "Steve", NamePrefix: "stress",
	})
	require.NoError(t, err)
	require.Equal(t, "Steve", sess.Target)

	var row model.BotStressSession
	require.NoError(t, db.First(&row, sess.ID).Error)
	require.Equal(t, "Steve", row.Target)
	scenario, err := ParseScenarioSnapshot(row.ScenarioSnapshot)
	require.NoError(t, err)
	require.NotNil(t, scenario.Cohorts[0].Steps[0].LegacyBehavior)
	require.Equal(t, "follow", scenario.Cohorts[0].Steps[0].LegacyBehavior.Behavior)
	require.Equal(t, "Steve", scenario.Cohorts[0].Steps[0].LegacyBehavior.Target)
}

func TestBotStressSession_StartPassesTargetToWorker(t *testing.T) {
	db := newBotStressSessionTestDB(t)
	inst := createBotStressInstance(t, db)
	var node model.Node
	require.NoError(t, db.First(&node, inst.NodeID).Error)
	worker := &fakeStressCreateBotWorker{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewBotStressSessionService(db, NewBotService(db, pool))

	sess, err := svc.Create(CreateBotStressSessionRequest{
		InstanceID: inst.ID, Count: 1, Behavior: "follow", Target: "Steve", NamePrefix: "stress",
	})
	require.NoError(t, err)
	_, err = svc.Start(sess.ID)
	require.NoError(t, err)

	require.Len(t, worker.requests, 1)
	require.Equal(t, "follow", worker.requests[0].Behavior)
	require.Equal(t, "Steve", worker.requests[0].Target)
	var bot model.Bot
	require.NoError(t, db.Where("stress_session_id = ?", sess.ID).First(&bot).Error)
	require.Equal(t, "Steve", bot.Target)
}
