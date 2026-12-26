package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestParseBotLoadConnectionConfigDisablePhysics(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want *bool
	}{
		{name: "absent", raw: `{"server":"mc.example.test","port":25570}`},
		{name: "false", raw: `{"server":"mc.example.test","port":25570,"disablePhysics":false}`, want: boolPtr(false)},
		{name: "true", raw: `{"server":"mc.example.test","port":25570,"disablePhysics":true}`, want: boolPtr(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, err := parseBotLoadConnectionConfig(tt.raw)
			require.NoError(t, err)
			assertOptionalBool(t, tt.want, config.DisablePhysics)
		})
	}
}

func TestBuildRunningBotLoadAssignmentCarriesDisablePhysics(t *testing.T) {
	session := &model.BotStressSession{UUID: "session-disable-physics"}
	instance := &model.Instance{UUID: "instance-disable-physics"}
	allocation := BotLoadAllocation{ConnectStartAt: time.Unix(1700000000, 0).UTC(), ConnectIntervalMS: 100}
	tests := []struct {
		name string
		flag *bool
	}{
		{name: "absent"},
		{name: "false", flag: boolPtr(false)},
		{name: "true", flag: boolPtr(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bot := &model.Bot{UUID: "bot-disable-physics", Name: "Load_001", DesiredStateGeneration: 1}
			config := botLoadConnectionConfig{
				Server: "mc.example.test", Port: 25570, Username: "Load_001",
				Version: "1.21.11", Auth: "offline", DisablePhysics: tt.flag,
			}
			assignment, err := buildRunningBotLoadAssignment(bot, session, instance, config, allocation, 0, 1, "", 0)
			require.NoError(t, err)
			require.NotNil(t, assignment)
			assertOptionalBool(t, tt.flag, assignment.DisablePhysics)
		})
	}
}

func TestBotLoadAssignmentConfigHashIncludesDisablePhysics(t *testing.T) {
	base := &workerpb.BotAssignment{
		BotUuid: "bot-hash", InstanceUuid: "instance-hash", SessionUuid: "session-hash",
		Name: "Load_001", Host: "mc.example.test", Port: 25570, Username: "Load_001",
		Version: "1.21.11", Auth: "offline", ScenarioJson: `{"seed":1}`,
	}
	hash := func(flag *bool) string {
		base.DisablePhysics = flag
		return botLoadAssignmentConfigHash(base)
	}
	absent := hash(nil)
	require.NotEmpty(t, absent)
	require.Equal(t, absent, hash(nil), "同一配置摘要必须稳定")
	require.Equal(t, hash(boolPtr(true)), hash(boolPtr(true)), "显式 true 不依赖指针地址")

	disabled := hash(boolPtr(true))
	enabled := hash(boolPtr(false))
	require.NotEqual(t, absent, disabled, "显式关闭物理必须改变配置摘要")
	require.NotEqual(t, absent, enabled, "显式启用物理必须改变配置摘要")
	require.NotEqual(t, disabled, enabled, "true 与 false 的配置摘要必须不同")
}

func TestBotLoadExecutionStartAndRebuildCarryDisablePhysics(t *testing.T) {
	tests := []struct {
		name   string
		suffix string
		want   *bool
	}{
		{name: "absent"},
		{name: "false", suffix: `,"disablePhysics":false`, want: boolPtr(false)},
		{name: "true", suffix: `,"disablePhysics":true`, want: boolPtr(true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newBotLoadExecutionHarness(t, []int{2}, 2, nil)
			rawConfig := `{"server":"mc.example.test","port":25570,"auth":"offline","version":"1.20.4"` + tt.suffix + `}`
			require.NoError(t, h.db.Model(h.session).Update("config", rawConfig).Error)
			h.session.Config = rawConfig

			_, err := h.service.Start(context.Background(), h.session.ID, h.token)
			require.NoError(t, err)

			seen := 0
			for _, call := range h.dispatcher.Calls() {
				for _, assignment := range call.request.Assignments {
					seen++
					assertOptionalBool(t, tt.want, assignment.DisablePhysics)
					require.Equal(t, assignment.ConfigHash, botLoadAssignmentConfigHash(assignment))
				}
			}
			require.Equal(t, 2, seen)

			var bot model.Bot
			require.NoError(t, h.db.Where("stress_session_id = ?", h.session.ID).Order("id ASC").First(&bot).Error)
			rebuilt, err := h.service.rebuildRunningAssignment(context.Background(), h.session, &bot)
			require.NoError(t, err)
			require.NotNil(t, rebuilt)
			assertOptionalBool(t, tt.want, rebuilt.DisablePhysics)
		})
	}
}

func assertOptionalBool(t *testing.T, want, got *bool) {
	t.Helper()
	if want == nil {
		require.Nil(t, got)
		return
	}
	require.NotNil(t, got)
	require.Equal(t, *want, *got)
}

func TestBotCreateDelegatesDisablePhysics(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	tests := []struct {
		name   string
		config string
		want   bool
	}{
		{name: "absent", config: `{"auth":"offline"}`, want: false},
		{name: "false", config: `{"auth":"offline","disablePhysics":false}`, want: false},
		{name: "true", config: `{"auth":"offline","disablePhysics":true}`, want: true},
	}
	for _, tt := range tests {
		node := createBotScaleNode(t, db, "节点-"+tt.name, "node-physics-create-"+tt.name)
		instance := createBotScaleInstance(t, db, node.ID, "目标服-"+tt.name, 25565)
		worker := &fakeBotScaleWorker{}
		pool.SetWorkerClientForTest(node.UUID, worker)
		_, err := svc.Create(CreateBotRequest{
			InstanceID: instance.ID, Name: "PhysicsBot", Config: tt.config, Behavior: "idle",
		})
		require.NoError(t, err)
		require.Len(t, worker.createBotCalls, 1)
		require.Equal(t, tt.want, worker.createBotCalls[0].DisablePhysics)
	}
}

func TestBotBatchStartDelegatesDisablePhysics(t *testing.T) {
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewBotService(db, pool)
	node := createBotScaleNode(t, db, "节点Batch", "node-physics-batch")
	instance := createBotScaleInstance(t, db, node.ID, "目标服Batch", 25565)
	bot := createBotScaleBot(t, db, instance.ID, "BatchPhysicsBot", model.BotStatusConnected, "idle")
	require.NoError(t, db.Model(&bot).Update("config", `{"auth":"offline","disablePhysics":true}`).Error)
	worker := &fakeBotScaleWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)

	result, err := svc.Batch(BotBatchRequest{Action: BotBatchStart, IDs: []uint{bot.ID}}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Succeeded)
	require.Len(t, worker.createBotCalls, 1)
	require.True(t, worker.createBotCalls[0].DisablePhysics)
}

func TestBotStressSessionStartPassesDisablePhysicsToWorker(t *testing.T) {
	db := newBotStressSessionTestDB(t)
	inst := createBotStressInstance(t, db)
	var node model.Node
	require.NoError(t, db.First(&node, inst.NodeID).Error)
	worker := &fakeStressCreateBotWorker{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewBotStressSessionService(db, NewBotService(db, pool))

	sess, err := svc.Create(CreateBotStressSessionRequest{
		InstanceID: inst.ID, Count: 1, Behavior: "idle", NamePrefix: "stressp",
		Config: json.RawMessage(`{"auth":"offline","disablePhysics":true}`),
	})
	require.NoError(t, err)
	_, err = svc.Start(sess.ID)
	require.NoError(t, err)
	require.Len(t, worker.requests, 1)
	require.True(t, worker.requests[0].DisablePhysics)
}
