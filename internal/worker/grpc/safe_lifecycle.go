package grpc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/proto/workerpb"
)

// SafeLifecycleServer 与普通生命周期服务共用管理器，不复用会强杀的命令。
type SafeLifecycleServer struct {
	workerpb.UnimplementedSafeLifecycleServiceServer
	server *Server
}

func NewSafeLifecycleServer(s *Server) *SafeLifecycleServer {
	return &SafeLifecycleServer{server: s}
}

func (s *SafeLifecycleServer) Inspect(ctx context.Context, req *workerpb.SafeLifecycleTarget) (*workerpb.SafeLifecycleReceipt, error) {
	if (req.GetObserveVelocity() && req.GetObserveBackend()) || len(req.GetBackendCompanions()) > 0 && !req.GetObserveBackend() {
		return nil, status.Error(codes.InvalidArgument, "运行观测类型冲突")
	}
	if req.GetObserveVelocity() || req.GetObserveBackend() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		result, err := s.server.manager.InspectRuntime(ctx, req, func(ctx context.Context, pid int, dir string, port int, out *workerpb.SafeLifecycleReceipt) error {
			started, ping := runtimeProbe(ctx, pid, port)
			var err error
			if req.GetObserveBackend() {
				out.Backend, err = backendObservation(ctx, dir, port, started, ping, req.BackendCompanions...)
			} else {
				out.Velocity, err = velocityObservation(ctx, dir, port, started, ping)
			}
			return err
		})
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, "实例运行值尚未核实")
		}
		return result, nil
	}
	out, err := s.server.manager.InspectSafeLifecycle(ctx, req)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "当前实例无法确认安全停服条件")
	}
	return out, nil
}

func (s *SafeLifecycleServer) Stop(ctx context.Context, req *workerpb.SafeStopRequest) (*workerpb.SafeLifecycleReceipt, error) {
	native := s.server.manager.NativeGame(req.GetTarget().GetInstanceUuid(), int(req.GetTarget().GetServerPort()))
	out, err := s.server.manager.StopSafelyContext(ctx, req, func(pid, port int) bool {
		if native {
			v := s.server.nativeMetrics(ctx, req.GetTarget().GetInstanceUuid(), port)
			return v.PlayersAvailable && v.OnlinePlayers == 0
		}
		// 禁止复用采集缓存。直探失败、缺少玩家计数与仍有玩家同样阻断停止。
		limited, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		start, ping := runtimeProbe(limited, pid, port)
		stamp, e := start()
		if e != nil {
			return false
		}
		v, pingErr := ping()
		again, e := start()
		return e == nil && stamp == again && pingErr == nil && v != nil && v.PlayersOnline == 0
	})
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "安全停服未确认，请检查节点条件和实际进程")
	}
	return out, nil
}
