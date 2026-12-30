//go:build linux

package process

import (
	"io"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/metrics"
)

// TestMCStubExitAfterEventsDisconnect 先请求一次 /metrics，确保 HTTP 执行器已处理请求。事件接收端先退出时，
// 无论 wrapper 写入 stop 还是直接关闭 stdin，JVM 都必须自己结束。
func TestMCStubExitAfterEventsDisconnect(t *testing.T) {
	classes := compileMCStub(t)
	for _, mode := range []string{"eof", "stop"} {
		t.Run(mode, func(t *testing.T) {
			command, listener := mcStubStartCommand(t, classes, "disconnect", true)
			// exec 让测试直接持有 Java 的进程句柄。断言超时时由测试上下文回收。
			cmd := exec.CommandContext(t.Context(), "sh", "-c", "exec "+command)
			cmd.Env = filterJavaToolOptions(os.Environ())
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			done := make(chan error, 1)
			go func() {
				done <- cmd.Wait()
				close(done)
			}()
			t.Cleanup(func() { <-done })

			events, port := awaitMCStub(t, listener)
			require.NoError(t, metrics.HTTPHealthProbe(healthScanProbeHost, port))
			// 让下一次事件写入确定遇到断连，不依赖 TCP 缓冲区时序。
			require.NoError(t, events.(*net.TCPConn).SetLinger(0))
			require.NoError(t, events.Close())
			if mode == "stop" {
				_, err = io.WriteString(stdin, "stop\n")
				require.NoError(t, err)
			}
			require.NoError(t, stdin.Close())
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				t.Fatal("事件接收端断开后 Java 夹具仍未退出")
			}
		})
	}
}

// TestAdoptMetricsFixtureCleanup 不显式调用 Manager.Stop，覆盖巡检用例只依赖 t.Cleanup 的路径。
func TestAdoptMetricsFixtureCleanup(t *testing.T) {
	javaToolchain(t)
	var wrapper *realWrapperProc
	var javaPID int
	if !t.Run("probe", func(t *testing.T) {
		h := newRealAdoptHarness(t, healthyStubProbe)
		wrapper = h.wrapper
		javaPID = waitPIDRecord(t, h.pidDir, h.uuid).JavaPID
		require.NoError(t, metrics.HTTPHealthProbe(healthScanProbeHost, h.probePort))
		h.adopt(t)
	}) {
		return
	}
	require.True(t, wrapper.waitExit(time.Second))
	require.True(t, wrapper.Cmd.ProcessState.Success(), "wrapper 应在回收 Java 后正常退出")
	require.False(t, isPIDAliveLocal(javaPID), "子测试清理完成后不能遗留 Java")
}
