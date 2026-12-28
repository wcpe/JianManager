package bot

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type signalClient struct {
	pb.BotWorkerServiceClient
	request *pb.SignalActionsRequest
	results []*pb.SignalItemResult
	err     error
}

func (c *signalClient) SignalActions(_ context.Context, req *pb.SignalActionsRequest, _ ...grpc.CallOption) (*pb.SignalActionsResponse, error) {
	c.request = req
	return &pb.SignalActionsResponse{Results: c.results}, c.err
}

func TestSignalActionsCombinesRepliesByID(t *testing.T) {
	for _, owner := range []int{0, 1} {
		t.Run([]string{"首片接受", "末片接受"}[owner], func(t *testing.T) {
			s := newTestSharded(t, 2, 6, []int{0, 1})
			clients := [2]signalClient{}
			for i, m := range s.shards {
				m.transport = &grpcTransport{client: &clients[i], inject: m.handleEvent}
			}
			// 缺少本地路由的信号会发给每片，只有目标分片的回执代表成功。
			clients[owner].results = []*pb.SignalItemResult{
				{SignalId: "owned", Accepted: true},
				{SignalId: "skip", Skipped: true},
				{SignalId: "broadcast", Accepted: true, Status: "delivered"},
			}
			clients[1-owner].results = []*pb.SignalItemResult{
				{SignalId: "broadcast", ErrorCode: "NOT_FOUND"},
				{SignalId: "skip", ErrorCode: "NOT_FOUND"},
			}
			s.rememberShard("known", owner)
			req := []ActionSignal{
				{SignalID: "broadcast", BotID: "unrouted", SessionID: "s", Generation: 5, ActionRunID: "action", StepID: "one", Type: "done", ObservedAt: 101, Payload: []byte(`{"ok":true}`)},
				{SignalID: "owned", BotID: "known"}, {SignalID: "skip", BotID: "unrouted"},
			}
			result, err := s.SignalActions(t.Context(), "signal", req)
			require.NoError(t, err)
			require.Equal(t, "signal", result.RequestID)
			require.Len(t, clients[owner].request.Signals, 3)
			require.Len(t, clients[1-owner].request.Signals, 2)
			want := &pb.ActionSignal{SignalId: "broadcast", BotId: "unrouted", SessionId: "s", Generation: 5, ActionRunId: "action", StepId: "one", Type: "done", ObservedAtUnixMs: 101, PayloadJson: `{"ok":true}`}
			for i := range clients {
				require.True(t, proto.Equal(want, clients[i].request.Signals[0]))
			}
			require.Equal(t, []SignalItemResult{
				{SignalID: "broadcast", Accepted: true, Status: "delivered"},
				{SignalID: "owned", Accepted: true},
				{SignalID: "skip", Skipped: true},
			}, result.SignalResults)
		})
	}
}

func TestSignalActionsTransportFailureIsPerSignal(t *testing.T) {
	s := newTestSharded(t, 2, 6, []int{0, 1})
	for _, m := range s.shards {
		m.transport = &grpcTransport{client: &signalClient{err: errors.New("fixture")}, inject: m.handleEvent}
	}
	result, err := s.SignalActions(t.Context(), "failed", []ActionSignal{{SignalID: "failed", BotID: "unrouted"}})
	require.NoError(t, err)
	require.Len(t, result.SignalResults, 1)
	require.False(t, result.SignalResults[0].Accepted)
	require.Equal(t, "GRPC_TRANSPORT", result.SignalResults[0].ErrorCode)
}
