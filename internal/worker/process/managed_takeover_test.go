package process

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func TestManagedTakeoverWaitsForRealControlConnection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		connect bool
	}{
		{"recovered", true},
		{"exhausted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			const id = "lobby"
			pf := daemon.NewPIDFile(writeOrphanPIDRecord(t, dir, id))
			rec, err := pf.ReadRecord()
			require.NoError(t, err)
			rec.Generation = "first"
			rec.SocketAddr = daemon.SocketAddr(dir, id)
			require.NoError(t, pf.WriteRecord(*rec))
			m := NewManager(dir)
			m.recoverVerifyOwner = func(int, string, string, bool) bool { return true }
			m.recoverPIDAlive = func(pid int) bool { return pid == rec.WrapperPID || pid == rec.JavaPID }
			m.recoverMigrate = func(int, string) (daemon.CgroupMigration, error) {
				return daemon.CgroupMigration{Protected: 2}, nil
			}
			a, b := net.Pipe()
			defer func() { _ = a.Close() }()
			defer func() { _ = b.Close() }()
			m.SetRecoverRetryBackoff([]time.Duration{time.Millisecond})
			first := true
			m.recoverDial = func(d *daemonStrategy, _ string) error {
				if first || !tc.connect {
					first = false
					return errors.New("模拟接管失败")
				}
				d.conn = a
				return nil
			}
			sleep, release, entered := blockingSleepFactory()
			m.recoverSleep = sleep
			defer release()
			n, err := m.RecoverDaemonInstances()
			require.NoError(t, err)
			require.Zero(t, n)
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("未进入后台重试")
			}
			pending := m.DaemonTakeoverStatus(t.Context())
			require.False(t, pending.Complete())
			require.Equal(t, []string{id}, pending.Pending)
			require.Empty(t, pending.Failed)
			release()
			require.True(t, m.WaitStartupTakeover(5*time.Second))
			settled := m.DaemonTakeoverStatus(t.Context())
			require.Empty(t, settled.Pending)
			require.Equal(t, tc.connect, settled.Complete())
			if tc.connect {
				require.Equal(t, []string{id}, settled.Recovered)
				data, err := json.Marshal(settled)
				require.NoError(t, err)
				var status struct {
					Daemons []struct {
						InstanceUUID, Generation string
						WrapperPID, JavaPID      int
					}
				}
				require.NoError(t, json.Unmarshal(data, &status))
				require.Len(t, status.Daemons, 1, "不能只报告已接管的实例标识，必须提供进程身份")
				require.Equal(t, id, status.Daemons[0].InstanceUUID)
				require.Equal(t, rec.Generation, status.Daemons[0].Generation)
				require.Equal(t, rec.WrapperPID, status.Daemons[0].WrapperPID)
				require.Equal(t, rec.JavaPID, status.Daemons[0].JavaPID)
				rec.Generation = "second"
				require.NoError(t, pf.WriteRecord(*rec))
				require.False(t, m.DaemonTakeoverStatus(t.Context()).Complete(), "旧代次连接不代表新实例已接管")
			} else {
				require.Equal(t, []string{id}, settled.Failed)
			}
		})
	}
}

func TestManagedTakeoverFailsClosed(t *testing.T) {
	var missing *Manager
	require.True(t, missing.DaemonTakeoverStatus(t.Context()).Unknown)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.True(t, NewManager(t.TempDir()).DaemonTakeoverStatus(ctx).Unknown)
}
