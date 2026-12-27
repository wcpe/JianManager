package bot

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

type assignmentClient struct {
	testFleetClient
	failOnce bool
	reject   string
	accepted atomic.Int32
}

func (c *assignmentClient) CreateBots(ctx context.Context, req *pb.CreateBotsRequest, opts ...grpc.CallOption) (*pb.CreateBotsResponse, error) {
	if c.failOnce {
		c.failOnce = false
		return nil, errors.New("创建请求未收到回执")
	}
	resp, err := c.testFleetClient.CreateBots(ctx, req, opts...)
	if err != nil {
		return nil, err
	}
	for _, r := range resp.Results {
		if r.BotId == c.reject {
			r.Accepted = false
			r.ErrorCode = "REJECTED"
			continue
		}
		c.accepted.Add(1)
	}
	return resp, nil
}

func TestShardedReconcileCountsOnlyNewBots(t *testing.T) {
	s := newTestSharded(t, 2, 4, []int{1, 1})
	for i, id := range []string{"a", "b"} {
		m := s.shards[i]
		m.bots[id] = &BotState{ID: id, Status: "connected"}
		m.transport = &grpcTransport{client: &testFleetClient{}, inject: m.handleEvent}
		s.rememberShard(id, i)
	}
	s.shards[1].capacity.ActiveBots = 0
	s.shards[1].capacity.ConnectingBots = 1
	s.shards[1].bots["b"].Status = "connecting"
	configs := []BotConfig{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "overflow"}}
	evt, err := s.ApplyBotBatch(t.Context(), "req", "batch", "key", configs)
	require.NoError(t, err)
	require.Len(t, evt.Results, len(configs))
	for i, cfg := range configs[:4] {
		require.Equal(t, cfg.ID, evt.Results[i].BotID)
		require.True(t, evt.Results[i].Accepted, "Bot %s", cfg.ID)
		idx, _ := s.routeShard(cfg.ID)
		require.Equal(t, i%2, idx)
	}
	require.Equal(t, "capacity_insufficient", evt.Results[4].ErrorCode)
}

func TestShardedRetryDoesNotReplayUnconfirmedAssignment(t *testing.T) {
	s := newTestSharded(t, 2, 6, []int{0, 1})
	clients := []*assignmentClient{{failOnce: true}, {}}
	for i, m := range s.shards {
		m.transport = &grpcTransport{client: clients[i], inject: m.handleEvent}
	}
	cfg := []BotConfig{{ID: "retry", Generation: 2}}
	evt, err := s.ApplyBotBatch(t.Context(), "r1", "batch1", "key1", cfg)
	require.NoError(t, err)
	require.False(t, evt.Results[0].Accepted)
	require.NotContains(t, s.shards[0].DesiredSnapshot(), "retry")
	s.shards[0].capacity.ActiveBots, s.shards[1].capacity.ActiveBots = 1, 0
	evt, err = s.ApplyBotBatch(t.Context(), "r2", "batch2", "key2", cfg)
	require.NoError(t, err)
	require.True(t, evt.Results[0].Accepted)
	owner, _ := s.routeShard("retry")
	require.Equal(t, 0, owner, "传输失败无法断言子进程未执行，重试必须回到原片")
	require.NoError(t, s.shards[1-owner].replayDesiredRunning(t.Context()))
	require.EqualValues(t, 1, clients[0].accepted.Load()+clients[1].accepted.Load())
}

func TestReconcileRejectedItemsKeepOnlyPreviouslyAdmittedState(t *testing.T) {
	s := newTestSharded(t, 2, 6, []int{0, 0})
	for _, m := range s.shards {
		m.transport = &grpcTransport{client: &assignmentClient{reject: "b"}, inject: m.handleEvent}
	}
	evt, err := s.ApplyBotBatch(t.Context(), "r1", "b1", "k1", []BotConfig{{ID: "a", Generation: 1}, {ID: "b", Generation: 1}, {ID: "c", Generation: 1}})
	require.NoError(t, err)
	require.False(t, evt.Accepted)
	require.True(t, evt.Results[0].Accepted)
	require.False(t, evt.Results[1].Accepted)
	require.True(t, evt.Results[2].Accepted)
	require.NotContains(t, s.DesiredSnapshot(), "b")
	_, owner := s.routeShard("b")
	require.Nil(t, owner)

	s.shards[0].transport.client = &assignmentClient{reject: "a"}
	evt, err = s.ApplyBotBatch(t.Context(), "r2", "b2", "k2", []BotConfig{{ID: "a", Generation: 2}})
	require.NoError(t, err)
	require.False(t, evt.Results[0].Accepted)
	idx, _ := s.routeShard("a")
	require.Equal(t, 0, idx)
	require.EqualValues(t, 1, s.DesiredSnapshot()["a"].Generation)
}

func (c *assignmentClient) StopBots(_ context.Context, req *pb.StopBotsRequest, _ ...grpc.CallOption) (*pb.StopBotsResponse, error) {
	if c.failOnce {
		c.failOnce = false
		return nil, errors.New("停止失败")
	}
	r := &pb.BotItemResult{BotId: req.BotIds[0], Accepted: true, Status: "stopped"}
	if req.Generation < 3 {
		r.Accepted, r.Status, r.ErrorCode = false, "rejected", "STALE_GENERATION"
	}
	return &pb.StopBotsResponse{Results: []*pb.BotItemResult{r}}, nil
}

func TestFailedStopRetainsOriginalShard(t *testing.T) {
	s := newTestSharded(t, 2, 4, []int{0, 0})
	m := s.shards[1]
	m.transport = &grpcTransport{client: &assignmentClient{failOnce: true}, inject: m.handleEvent}
	m.rememberDesiredRunning([]BotConfig{{ID: "original", Generation: 3}})
	s.rememberShard("original", 1)
	for _, req := range []string{"transport", "stale"} {
		event, err := s.StopBotBatch(t.Context(), req, []string{"original"}, 2, "stop")
		require.NoError(t, err)
		require.False(t, event.Results[0].Accepted)
		require.False(t, event.Accepted, "分片停止失败不应上报整批成功")
		idx, _ := s.routeShard("original")
		require.Equal(t, 1, idx)
		require.Equal(t, "running", m.DesiredSnapshot()["original"].DesiredState)
	}
	event, err := s.StopBotBatch(t.Context(), "stop", []string{"original"}, 4, "stop")
	require.NoError(t, err)
	require.True(t, event.Results[0].Accepted)
	require.True(t, event.Accepted)
	_, owner := s.routeShard("original")
	require.Nil(t, owner)
	require.Equal(t, "stopped", m.DesiredSnapshot()["original"].DesiredState)
}

func TestLegacyCreateStaysOnExistingShard(t *testing.T) {
	s := newTestSharded(t, 2, 4, []int{2, 0})
	for _, m := range s.shards {
		m.transport = &grpcTransport{client: &testFleetClient{}, inject: m.handleEvent}
	}
	s.shards[0].bots["one"] = &BotState{ID: "one", Status: "connected"}
	s.rememberShard("one", 0)
	require.NoError(t, s.CreateBots([]BotConfig{{ID: "one"}}))
	idx, _ := s.routeShard("one")
	require.Equal(t, 0, idx)
}
