package process

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func TestManagedReconnectRejectsForeignWrapperBeforeDial(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "workers", "lobby", "data", "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	data := fmt.Sprintf("{\"schemaVersion\":1,\"installRoot\":%q,\"deploymentId\":\"test\",\"components\":[{\"role\":\"worker\",\"managed\":true,\"nodeName\":\"lobby\",\"programPath\":\"workers/lobby/versions/v1/worker.exe\",\"version\":\"v1\",\"dataPath\":\"workers/lobby/data\"}]}", root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "install.json"), []byte(data), 0600))
	id := fmt.Sprintf("wrong-owner-%d", os.Getpid())
	addr := daemon.SocketAddr(dir, id)
	listener, err := daemon.Listen(addr)
	require.NoError(t, err)
	defer listener.Close()
	accepted := make(chan struct{})
	go func() {
		conn, e := listener.Accept()
		if e == nil {
			close(accepted)
			_ = conn.Close()
		}
	}()
	record := daemon.PIDRecord{InstanceUUID: id, WrapperPID: os.Getpid(), SocketAddr: addr, Generation: "test", WorkDir: filepath.Join(dir, "sample")}
	require.NoError(t, daemon.NewPIDFile(daemon.PIDFileName(dir, id)).WriteRecord(record))
	d := newDaemonStrategy(NewManager(dir), CommandSpec{UUID: id, WorkDir: record.WorkDir, ProcessType: ProcessTypeDaemon})
	defer d.Close()
	require.Error(t, d.Reconnect(addr))
	select {
	case <-accepted:
		t.Fatal("不属于本节点的管道不应先建立连接")
	case <-time.After(120 * time.Millisecond):
	}
}

func TestWindowsTakeoverRetryRequiresOriginalPIDRecord(t *testing.T) {
	for _, what := range []string{"removed", "generation", "pid"} {
		t.Run(what, func(t *testing.T) {
			dir := t.TempDir()
			id := fmt.Sprintf("retry-%s-%d", what, os.Getpid())
			addr := daemon.SocketAddr(dir, id)
			listener, err := daemon.Listen(addr)
			require.NoError(t, err)
			defer listener.Close()
			accepted := make(chan bool, 1)
			go func() {
				conn, e := listener.Accept()
				accepted <- e == nil
				if conn != nil {
					_ = conn.Close()
				}
			}()
			pf := daemon.NewPIDFile(daemon.PIDFileName(dir, id))
			r := daemon.PIDRecord{InstanceUUID: id, WrapperPID: os.Getpid(), SocketAddr: addr, Generation: "old", WorkDir: dir}
			if what == "pid" {
				r.WrapperPID = os.Getppid()
			}
			require.NoError(t, pf.WriteRecord(r))
			// 记录早于本进程，首拨必定在连接前拒绝。重试前模拟目录清理或另一代启动。
			stale := time.Unix(1, 0)
			require.NoError(t, os.Chtimes(pf.Path(), stale, stale))
			m := NewManager(dir)
			m.SetRecoverRetryBackoff([]time.Duration{time.Millisecond})
			changed := make(chan error, 1)
			m.recoverSleep = func(time.Duration) {
				switch what {
				case "removed":
					changed <- os.Remove(pf.Path())
					return
				case "generation":
					r.Generation = "new"
				case "pid":
					r.WrapperPID = os.Getpid()
				}
				changed <- pf.WriteRecord(r)
			}
			n, err := m.RecoverDaemonInstances()
			require.NoError(t, err)
			require.Zero(t, n)
			require.True(t, m.WaitStartupTakeover(4*time.Second))
			select {
			case e := <-changed:
				require.NoError(t, e)
			default:
				t.Fatal("未触发重试")
			}
			_ = listener.Close()
			select {
			case connected := <-accepted:
				require.False(t, connected, "重试不得抢占新代连接")
			case <-time.After(time.Second):
				t.Fatal("监听未关闭")
			}
			_, ok := m.GetInstance(id)
			require.False(t, ok)
		})
	}
}
