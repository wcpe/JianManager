package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	pb "github.com/wcpe/JianManager/proto/botgamepb"
)

type gameTestClient struct {
	state     *pb.GameSnapshot
	calls     []*pb.GameAction
	snapshots int
	next      func(*gameTestClient)
}

func (c *gameTestClient) Snapshot(_ context.Context, _ *pb.GameTarget, _ ...grpc.CallOption) (*pb.GameSnapshot, error) {
	c.snapshots++
	if c.next != nil {
		c.next(c)
	}
	return proto.Clone(c.state).(*pb.GameSnapshot), nil
}
func (c *gameTestClient) Act(_ context.Context, a *pb.GameAction, _ ...grpc.CallOption) (*pb.GameReceipt, error) {
	if a.Connection != c.state.Connection || a.SpawnRound != c.state.SpawnRound {
		return nil, status.Error(codes.Aborted, "stale")
	}
	c.calls = append(c.calls, a)
	if a.Action == "command" && a.Text == "/list" {
		c.state.Messages = append(c.state.Messages, &pb.GameMessage{Cursor: 9, Text: "Players online"})
	}
	if a.Action == "move_to" {
		c.state.X = a.X
	}
	return &pb.GameReceipt{Action: a.Action, Accepted: true, MessageCursor: 8}, nil
}
func gameTestSetup(t *testing.T) (*BotGameService, model.Bot, *gameTestClient, *fakeBotScaleWorker) {
	t.Helper()
	db := newBotScaleDB(t)
	pool := cpgrpc.NewClientPool()
	node := createBotScaleNode(t, db, "node", "test-node")
	inst := createBotScaleInstance(t, db, node.ID, "world", 25565)
	b := createBotScaleBot(t, db, inst.ID, "Pilot", model.BotStatusConnected, "idle")
	w := &fakeBotScaleWorker{}
	pool.SetWorkerClientForTest(node.UUID, w)
	c, ok := pool.Get(node.UUID)
	require.True(t, ok)
	g := &gameTestClient{state: &pb.GameSnapshot{Connection: "c1", SpawnRound: 2, Ready: true, Behavior: "idle", HealthKnown: true, Health: 20,
		Inventory: &pb.GameWindow{Size: 46, StateId: 5, Slots: []*pb.GameSlot{{ItemId: 4, Count: 3}}},
		Messages:  []*pb.GameMessage{{Cursor: 8, Text: "stale online"}}}}
	c.BotGame = g
	return NewBotGameService(NewBotService(db, pool), nil, nil, nil, nil), b, g, w
}
func gameTestReport(t *testing.T, s *BotGameService, id uint) BotTestReport {
	t.Helper()
	var r BotTestReport
	require.Eventually(t, func() bool { r, _ = s.Report(id); return r.EndedAt != nil }, 3*time.Second, 5*time.Millisecond)
	return r
}
func TestBotGameBoundaries(t *testing.T) {
	s, b, g, _ := gameTestSetup(t)
	ctx := context.Background()
	_, err := s.Act(ctx, b.ID, &pb.GameAction{Action: "jump", BotId: "other", Connection: "c1"})
	require.ErrorIs(t, err, ErrGameInvalid)
	_, err = s.Act(ctx, b.ID, &pb.GameAction{Action: "jump", Connection: "old"})
	require.ErrorContains(t, err, "stale")
	require.NoError(t, s.bots.db.Model(&b).Update("stress_session_id", 12).Error)
	_, err = s.Act(ctx, b.ID, &pb.GameAction{Action: "jump", Connection: "c1", SpawnRound: 2})
	require.ErrorIs(t, err, ErrBotFleetManaged)
	_, err = s.StartTest(b.ID, nil, []BotTestStep{{Kind: "wait_ready"}}, false)
	require.ErrorIs(t, err, ErrBotFleetManaged)
	_, err = s.Snapshot(ctx, b.ID)
	require.ErrorIs(t, err, ErrBotFleetManaged)
	require.Empty(t, g.calls)
	require.Zero(t, g.snapshots)
}
func TestBotGameStepsObserveAndRedact(t *testing.T) {
	s, b, g, _ := gameTestSetup(t)
	steps := []BotTestStep{{Kind: "connect"}, {Kind: "command", Action: &pb.GameAction{Action: "command", Text: "/list"}}, {Kind: "wait_message", Text: "online"}, {Kind: "assert_item", ItemID: 4, Count: 3}, {Kind: "assert_health", Minimum: 20}, {Kind: "move_to", Action: &pb.GameAction{Action: "move_to", X: 2, Radius: .8}}, {Kind: "assert_position", Action: &pb.GameAction{Action: "move_to", X: 2, Radius: .5}}}
	start, err := s.StartTest(b.ID, nil, steps, false)
	require.NoError(t, err)
	start.Steps[0].Kind = "tampered"
	r := gameTestReport(t, s, b.ID)
	require.Equal(t, "completed", r.State)
	require.Equal(t, "connect", r.Steps[0].Kind)
	require.Len(t, g.calls, 3)
	require.Equal(t, "stop", g.calls[2].Action)
	require.Equal(t, b.UUID, g.calls[0].BotId)
	raw, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "/list")
	require.NotContains(t, string(raw), "online")
	_, err = s.StartTest(b.ID, nil, []BotTestStep{{Kind: "wait_message", Text: "online", TimeoutMS: 35}, {Kind: "jump", Action: &pb.GameAction{Action: "jump"}}}, false)
	require.NoError(t, err)
	r = gameTestReport(t, s, b.ID)
	require.Equal(t, "failed", r.State)
	require.Equal(t, "skipped", r.Steps[1].State)
	require.Len(t, g.calls, 3)
}
func TestBotGameCancelAndExclusion(t *testing.T) {
	s, b, _, w := gameTestSetup(t)
	steps := []BotTestStep{{Kind: "wait", DurationMS: 5000}, {Kind: "disconnect"}}
	report, err := s.StartTest(b.ID, nil, steps, false)
	require.NoError(t, err)
	require.ErrorIs(t, s.CancelTest(b.ID, "wrong"), ErrGameMissing)
	_, err = s.StartTest(b.ID, nil, steps, false)
	require.ErrorIs(t, err, ErrGameBusy)
	require.ErrorIs(t, s.bots.SendCommand(b.ID, "/list"), ErrGameBusy)
	result, err := s.bots.Batch(BotBatchRequest{IDs: []uint{b.ID}, Action: BotBatchStop}, nil, false)
	require.NoError(t, err)
	require.Equal(t, 1, result.Failed)
	require.Equal(t, "BOT_BUSY", result.Errors[0].ErrorCode)
	require.NoError(t, s.CancelTest(b.ID, report.ID))
	done := gameTestReport(t, s, b.ID)
	require.Equal(t, "cancelled", done.State)
	require.Empty(t, w.deleteBotCalls)
	_, err = s.Act(context.Background(), b.ID, &pb.GameAction{Action: "jump", Connection: "c1", SpawnRound: 2})
	require.NoError(t, err)
}
func TestBotGameWindowAndCleanupRejectReplacement(t *testing.T) {
	s, b, g, w := gameTestSetup(t)
	g.state.Window = &pb.GameWindow{Id: 7, Size: 45, StateId: 4}
	g.next = func(c *gameTestClient) {
		if c.snapshots == 2 {
			c.state.Window = nil
		}
		if c.snapshots == 3 {
			c.state.Connection = "replacement"
		}
	}
	_, err := s.StartTest(b.ID, nil, []BotTestStep{{Kind: "wait_window"}, {Kind: "click_slot", Container: true, Action: &pb.GameAction{Action: "click_slot", Slot: 4}}}, true)
	require.NoError(t, err)
	r := gameTestReport(t, s, b.ID)
	require.Equal(t, "failed", r.State)
	require.Contains(t, r.Steps[1].Detail, "容器")
	require.Equal(t, "failed", r.Cleanup)
	require.Empty(t, g.calls)
	require.Empty(t, w.deleteBotCalls)
}
func TestBotGameRejectInvalidPlans(t *testing.T) {
	for _, plan := range [][]BotTestStep{nil, make([]BotTestStep, 65), {{Kind: "wait_ready"}, {Kind: "connect"}}, {{Kind: "wait_ready", Action: &pb.GameAction{Action: "jump"}}}, {{Kind: "wait", DurationMS: 10, TimeoutMS: 5}}, {{Kind: "switch_server"}}, {{Kind: "click_slot", Container: true, Action: &pb.GameAction{Action: "click_slot"}}}, {{Kind: "attack", Action: &pb.GameAction{Action: "command", Text: "/list"}}}, {{Kind: "chat", Action: &pb.GameAction{Action: "chat", Text: "/list"}}}} {
		require.ErrorIs(t, checkTestSteps(plan), ErrGameInvalid)
	}
}

// 实测客户端会停在半径边缘。浮点微差不能导致已到达的 Bot 原地等到超时。
func TestBotGameMoveRadius(t *testing.T) {
	s, b, g, _ := gameTestSetup(t)
	g.state.X = .80000001
	step := BotTestStep{Kind: "move_to", Action: &pb.GameAction{Action: "move_to", Radius: .8}, TimeoutMS: 1500}
	_, err := s.StartTest(b.ID, nil, []BotTestStep{step}, false)
	require.NoError(t, err)
	require.Equal(t, "completed", gameTestReport(t, s, b.ID).State)
	require.Empty(t, g.calls)
	g.state.X = 1
	g.state.Y = .6
	_, err = s.StartTest(b.ID, nil, []BotTestStep{step}, false)
	require.NoError(t, err)
	require.Equal(t, "completed", gameTestReport(t, s, b.ID).State)
	require.Len(t, g.calls, 2)
	require.InDelta(t, .52915, g.calls[0].Radius, .00001)
}
