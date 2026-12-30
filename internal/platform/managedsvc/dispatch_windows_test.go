//go:build windows

package managedsvc

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/svc"
)

type serviceExit struct {
	specific bool
	code     uint32
}

// 直接驱动 Handler，不向操作系统注册服务。虚拟时间覆盖超过一个进度周期的清理过程。
func TestServiceHandlerExitWhileAwaitingRegistration(t *testing.T) {
	for _, source := range []string{"stop", "shutdown", "ipc", "closed-channel"} {
		t.Run(source, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cleanup := make(chan struct{})
				handler := serviceHandler{ctx: ctx, cancel: cancel, run: func() int {
					<-ctx.Done()
					<-cleanup
					return 0
				}}
				requests := make(chan svc.ChangeRequest)
				changes := make(chan svc.Status)
				done := make(chan serviceExit, 1)
				go func() {
					specific, code := handler.Execute(nil, requests, changes)
					done <- serviceExit{specific, code}
				}()
				require.Equal(t, svc.StartPending, (<-changes).State)
				running := <-changes
				require.Equal(t, svc.Running, running.State)
				require.Equal(t, svc.AcceptStop|svc.AcceptShutdown, running.Accepts)
				requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
				require.Equal(t, running, <-changes)

				switch source {
				case "stop":
					requests <- svc.ChangeRequest{Cmd: svc.Stop}
				case "shutdown":
					requests <- svc.ChangeRequest{Cmd: svc.Shutdown}
				case "ipc":
					cancel()
				case "closed-channel":
					close(requests)
				}
				stopping := <-changes
				require.ErrorIs(t, ctx.Err(), context.Canceled)
				require.Equal(t, svc.StopPending, stopping.State)
				require.Positive(t, stopping.WaitHint)
				require.Positive(t, stopping.CheckPoint)
				if source != "closed-channel" {
					requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
					require.Equal(t, stopping, <-changes)
				}
				start := time.Now()
				next := <-changes
				require.Equal(t, svc.StopPending, next.State)
				require.Greater(t, next.CheckPoint, stopping.CheckPoint)
				require.Less(t, time.Since(start), time.Duration(stopping.WaitHint)*time.Millisecond)
				close(cleanup)
				require.Equal(t, serviceExit{}, <-done)
			})
		})
	}
}

func TestServiceHandlerReportsStartupErrorToSCM(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changes := make(chan svc.Status, 3)
	handler := serviceHandler{ctx: ctx, cancel: cancel, run: func() int { return configExitCode }}
	specific, code := handler.Execute(nil, nil, changes)
	require.True(t, specific)
	require.Equal(t, uint32(configExitCode), code)
	require.Equal(t, svc.StartPending, (<-changes).State)
	require.Equal(t, svc.Running, (<-changes).State)
	require.Equal(t, svc.StopPending, (<-changes).State)
}
