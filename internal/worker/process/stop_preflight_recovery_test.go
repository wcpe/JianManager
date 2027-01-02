package process

import (
	"bufio"
	"context"
	"errors"
	"github.com/moby/moby/client"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	containertypes "github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/require"
)

type stopRecoveryDocker struct {
	*managedTestDocker
	removeErr error
	removedID string
}

func (f *stopRecoveryDocker) ContainerRemove(_ context.Context, id string, _ client.ContainerRemoveOptions) error {
	f.removedID = id
	return f.removeErr
}

func TestManagedStopDockerTimeoutRecovery(t *testing.T) {
	// 句柄清理后的静态预检仍须向引擎核验同名容器，不能凭清除失败标记直接放行。
	var absent atomic.Bool
	fakePreflightDocker(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = w.Write([]byte("{\"ID\":\"test-engine\"}"))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			_, _ = w.Write([]byte("[]"))
			return
		}
		if absent.Load() &&
			(strings.HasSuffix(r.URL.Path, "/containers/"+containerNamePrefix+"docker-a/json") || strings.HasSuffix(r.URL.Path, "/containers/fakecontainerid0001/json")) {
			http.Error(w, "missing", http.StatusNotFound)
			return
		}
		http.Error(w, "unknown", http.StatusServiceUnavailable)
	})
	m := NewManager(t.TempDir())
	fake := &stopRecoveryDocker{managedTestDocker: &managedTestDocker{
		fakeDockerClient: newFakeDockerClient(), restart: containertypes.RestartPolicyDisabled,
	}}
	d := newDockerStrategy(m, CommandSpec{UUID: "docker-a", Image: "example", StopCommand: "end"})
	d.cli = fake
	require.NoError(t, d.Start(t.Context()))
	t.Cleanup(func() {
		fake.signalExit(0)
		_ = fake.attachConn.Close()
		d.wg.Wait()
		_ = d.Close()
		m.waitInstanceIndexIdle(3 * time.Second)
	})
	inst := &Instance{UUID: d.spec.UUID, State: StateRunning, processType: ProcessTypeDocker, strategy: d}
	m.instances[inst.UUID] = inst
	e := m.SnapshotStop(t.Context())
	require.Len(t, e.Targets, 1)
	target := e.Targets[0]
	m.SetManagedStopping(true)
	read := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(fake.attachConn).ReadString('\n')
		read <- line
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := m.StopManagedTarget(ctx, target)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case line := <-read:
		require.Equal(t, "end\n", line)
	case <-time.After(2 * time.Second):
		t.Fatal("未收到优雅停止命令")
	}
	m.SetManagedStopping(false)
	require.NotEmpty(t, inst.stopFailure)

	fake.removeErr = errors.New("容器未移除")
	require.ErrorIs(t, m.Kill(inst.UUID), fake.removeErr)
	require.Equal(t, target.ContainerID, fake.removedID)
	require.NotEmpty(t, inst.stopFailure)
	require.Same(t, d, inst.strategy)
	fake.removeErr = nil
	require.NoError(t, m.Kill(inst.UUID))
	require.Equal(t, target.ContainerID, fake.removedID)
	require.Empty(t, inst.stopFailure)
	require.Nil(t, inst.strategy)
	require.NotEmpty(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Blockers)
	absent.Store(true)
	require.Empty(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Blockers)
}
