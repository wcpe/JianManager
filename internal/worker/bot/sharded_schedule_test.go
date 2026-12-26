package bot

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

type scheduleClient struct {
	pb.BotWorkerServiceClient
	calls   []string
	release []*pb.CommandScheduleReleaseResult
}

func (c *scheduleClient) ApplyCommandSchedules(_ context.Context, req *pb.ApplyCommandSchedulesRequest, _ ...grpc.CallOption) (*pb.ApplyCommandSchedulesResponse, error) {
	c.calls = append(c.calls, "apply")
	return &pb.ApplyCommandSchedulesResponse{Results: []*pb.CommandScheduleItemResult{{ScheduleRunId: req.Items[0].ScheduleRunId, Accepted: true}}}, nil
}

func (c *scheduleClient) ReleaseCommandSchedules(_ context.Context, _ *pb.ReleaseCommandSchedulesRequest, _ ...grpc.CallOption) (*pb.ReleaseCommandSchedulesResponse, error) {
	c.calls = append(c.calls, "release")
	return &pb.ReleaseCommandSchedulesResponse{Results: c.release}, nil
}

func (c *scheduleClient) CancelCommandSchedules(_ context.Context, req *pb.CancelCommandSchedulesRequest, _ ...grpc.CallOption) (*pb.CancelCommandSchedulesResponse, error) {
	c.calls = append(c.calls, "cancel")
	return &pb.CancelCommandSchedulesResponse{Results: []*pb.CommandScheduleCancelResult{{ScheduleRunId: req.Items[0].ScheduleRunId, Accepted: true, AlreadyCancelled: true}}}, nil
}

func TestCommandScheduleOnlyReachesOwner(t *testing.T) {
	s := newTestSharded(t, 2, 6, []int{0, 1})
	clients := [2]scheduleClient{}
	for i, m := range s.shards {
		clients[i].release = []*pb.CommandScheduleReleaseResult{{ScheduleRunId: "plan", Accepted: true, AlreadyReleased: true}}
		m.transport = &grpcTransport{client: &clients[i], inject: m.handleEvent}
	}
	s.rememberShard("owned", 1)
	applied, err := s.ApplyCommandSchedule(t.Context(), "apply", CommandScheduleCommand{BotUUID: "owned", ScheduleRunID: "plan"}, time.Second)
	require.NoError(t, err)
	require.True(t, applied.Accepted)
	require.Equal(t, "command-schedule-accepted", applied.Evt)
	released, err := s.ReleaseCommandSchedule(t.Context(), "release", CommandScheduleReleaseCommand{BotUUID: "owned", ScheduleRunID: "plan"}, time.Second)
	require.NoError(t, err)
	require.True(t, released.Accepted)
	require.True(t, released.AlreadyReleased)
	cancelled, err := s.CancelCommandSchedule(t.Context(), "cancel", CommandScheduleCancelCommand{BotUUID: "owned", ScheduleRunID: "plan"}, time.Second)
	require.NoError(t, err)
	require.True(t, cancelled.AlreadyCancelled)
	require.Empty(t, clients[0].calls)
	require.Equal(t, []string{"apply", "release", "cancel"}, clients[1].calls)

	_, err = s.ApplyCommandSchedule(t.Context(), "unknown", CommandScheduleCommand{BotUUID: "missing", ScheduleRunID: "next"}, time.Second)
	require.Error(t, err)
	require.Empty(t, clients[0].calls)
	require.Len(t, clients[1].calls, 3)
}

func TestCommandScheduleReleaseRequiresSingleMatchingReceipt(t *testing.T) {
	ok := &pb.CommandScheduleReleaseResult{ScheduleRunId: "plan", Accepted: true}
	for name, replies := range map[string][]*pb.CommandScheduleReleaseResult{
		"missing": nil, "nil": {nil}, "duplicate": {ok, ok}, "wrong": {{ScheduleRunId: "other", Accepted: true}},
		"rejected": {{ScheduleRunId: "plan", ErrorCode: "COMMAND_SCHEDULE_REJECTED"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestShard(2, 1)
			m.transport = &grpcTransport{client: &scheduleClient{release: replies}, inject: m.handleEvent}
			evt, err := m.ReleaseCommandSchedule(t.Context(), "r", CommandScheduleReleaseCommand{BotUUID: "owned", ScheduleRunID: "plan"}, time.Second)
			require.NoError(t, err)
			require.False(t, evt.Accepted)
			if name == "rejected" {
				require.Equal(t, "COMMAND_SCHEDULE_REJECTED", evt.ErrorCode)
			} else {
				require.NotEmpty(t, evt.Error)
			}
		})
	}
}
