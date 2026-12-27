package grpc

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

// 测试进程复用自身作为原生子进程。与生产一样通过套接字握手，不需要脚本解释器或游戏服。
func TestMain(m *testing.M) {
	if os.Getenv("JM_TEST_BOT_CHILD") != "1" || len(os.Args) != 3 || !strings.HasPrefix(os.Args[1], "--grpc-socket=") {
		os.Exit(m.Run())
	}
	generation, err := strconv.ParseInt(strings.TrimPrefix(os.Args[2], "--worker-epoch-generation="), 10, 64)
	if err != nil || generation <= 0 {
		panic("无效的测试子进程世代")
	}
	maxBots, err := strconv.ParseInt(os.Getenv("JM_BOT_WORKER_MAX_BOTS"), 10, 64)
	if err != nil {
		panic(err)
	}
	lis, err := net.Listen("unix", strings.TrimPrefix(os.Args[1], "--grpc-socket="))
	if err != nil {
		panic(err)
	}
	defer lis.Close()
	server := grpc.NewServer()
	pb.RegisterBotWorkerServiceServer(server, &testBotChild{generation: generation, maxBots: maxBots, states: make(chan *pb.BotStateSnapshot, 8)})
	if err := server.Serve(lis); err != nil {
		panic(err)
	}
}

type testBotChild struct {
	pb.UnimplementedBotWorkerServiceServer
	generation int64
	maxBots    int64
	states     chan *pb.BotStateSnapshot
}

func (c *testBotChild) StreamEvents(_ *pb.StreamEventsRequest, stream grpc.ServerStreamingServer[pb.BotWorkerEvent]) error {
	ready := &pb.WorkerReadyPayload{
		WorkerEpoch: fmt.Sprintf("epoch-%d", c.generation), WorkerEpochGeneration: c.generation,
		MaxBots: c.maxBots, Features: []string{"fleet-v1"}, CapacityGeneration: c.generation,
	}
	if err := stream.Send(&pb.BotWorkerEvent{EventSeq: 1, WorkerEpochGeneration: c.generation, Payload: &pb.BotWorkerEvent_WorkerReady{WorkerReady: ready}}); err != nil {
		return err
	}
	for seq := uint64(2); ; seq++ {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case state := <-c.states:
			state.EventSeq = seq
			err := stream.Send(&pb.BotWorkerEvent{EventSeq: seq, WorkerEpochGeneration: c.generation,
				Payload: &pb.BotWorkerEvent_BotState{BotState: &pb.BotStatePayload{Bots: []*pb.BotStateSnapshot{state}}}})
			if err != nil {
				return err
			}
		}
	}
}

func (c *testBotChild) CreateBots(ctx context.Context, req *pb.CreateBotsRequest) (*pb.CreateBotsResponse, error) {
	resp := &pb.CreateBotsResponse{}
	for _, cfg := range req.Bots {
		// 故意不返回会话字段，证明归属来自准入账本而不是快照推断。
		select {
		case c.states <- &pb.BotStateSnapshot{Id: cfg.Id, Status: pb.BotStatus_BOT_STATUS_CONNECTED, WorkerEpochGeneration: c.generation}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		resp.Results = append(resp.Results, &pb.BotItemResult{BotId: cfg.Id, Accepted: true, Status: "connecting"})
	}
	return resp, nil
}

func (c *testBotChild) StopBots(_ context.Context, req *pb.StopBotsRequest) (*pb.StopBotsResponse, error) {
	resp := &pb.StopBotsResponse{}
	for _, id := range req.BotIds {
		resp.Results = append(resp.Results, &pb.BotItemResult{BotId: id, Accepted: true, Status: "stopped"})
	}
	return resp, nil
}
