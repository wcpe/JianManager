package process

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorldBackupExcludesLifecycleWithoutHoldingLocks(t *testing.T) {
	m := NewManager(t.TempDir())
	// 这里只测实例互斥和释放，不把宿主所有进程的枚举耗时算进锁等待。
	m.inspectBackupDir = func(ctx context.Context, dir string) error {
		require.NotEmpty(t, dir)
		return ctx.Err()
	}
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	for _, id := range []string{"target", "other"} {
		require.NoError(t, m.Create(id, id, "test", "", t.TempDir(), nil, false, ProcessTypeDirect, "", "", 0, 0))
		m.instances[id].strategy = &launchConfigStrategy{state: StateStopped}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir, release, err := m.BeginWorldBackup(ctx, "target")
	require.NoError(t, err)
	defer release()
	require.Equal(t, m.instances["target"].WorkDir, dir)
	require.NoError(t, m.instances["target"].operationMu.LockContext(ctx))
	m.instances["target"].operationMu.Unlock()
	_, _, err = m.BeginWorldBackup(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupInProgress)
	_, err = m.PreflightStart("target")
	require.ErrorIs(t, err, ErrWorldBackupInProgress)
	require.ErrorIs(t, m.StartContext(ctx, "target"), ErrWorldBackupInProgress)
	require.ErrorIs(t, m.RestartContext(ctx, "target"), ErrWorldBackupInProgress)
	_, err = m.AdoptForeignRuntime("target")
	require.Error(t, err)
	_, err = m.AdoptInPlaceRuntime("target")
	require.Error(t, err)
	require.Error(t, m.RestartIfRunning("target"))
	require.ErrorIs(t, m.Remove("target"), ErrWorldBackupInProgress)
	require.NoError(t, m.Start("other"))
	require.NoError(t, m.CheckWorldBackupStopped(ctx, "target"))
	release()
	_, nextRelease, err := m.BeginWorldBackup(ctx, "target")
	require.NoError(t, err)
	release()
	require.ErrorIs(t, m.Start("target"), ErrWorldBackupInProgress)
	nextRelease()
	require.NoError(t, m.Start("target"))
	_, _, err = m.BeginWorldBackup(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupNotStopped)
}

func TestWorldBackupRejectsUncertainStateAndLiveProcesses(t *testing.T) {
	ctx := context.Background()
	m := NewManager(t.TempDir())
	const id = "server"
	require.NoError(t, m.Create(id, id, "test", "", t.TempDir(), nil, false, ProcessTypeDaemon, "", "", 0, 0))
	inst := m.instances[id]
	assertBlocked := func() {
		t.Helper()
		_, _, err := m.BeginWorldBackup(ctx, id)
		require.ErrorIs(t, err, ErrWorldBackupNotStopped)
	}
	for _, state := range []InstanceState{"", StateRunning, StateStarting, StateStopping, StateCrashed} {
		inst.State = state
		assertBlocked()
	}
	inst.State = StateStopped
	inst.strategy = &launchConfigStrategy{state: StateStopping}
	assertBlocked()
	inst.strategy = nil
	inst.AdoptedPID = os.Getpid()
	assertBlocked()
	inst.AdoptedPID = 0
	m.SetForeignRuntimes(map[string]ForeignRuntime{id: {PID: os.Getpid()}})
	assertBlocked()
	m.SetForeignRuntimes(nil)
	pidFile := filepath.Join(m.pidDir, id+".pid")
	for _, contents := range []string{"invalid", strconv.Itoa(os.Getpid())} {
		require.NoError(t, os.WriteFile(pidFile, []byte(contents), 0600))
		assertBlocked()
	}
	require.NoError(t, os.Remove(pidFile))
	_, release, err := m.BeginWorldBackup(ctx, id)
	require.NoError(t, err)
	defer release()
	m.SetForeignRuntimes(map[string]ForeignRuntime{id: {PID: os.Getpid()}})
	require.ErrorIs(t, m.CheckWorldBackupStopped(ctx, id), ErrWorldBackupNotStopped)
}

func TestWorldBackupRestoreReservationIsScopedAndReentrantSafe(t *testing.T) {
	m := NewManager(t.TempDir())
	// 这里只测实例互斥和释放，不把宿主所有进程的枚举耗时算进锁等待。
	m.inspectBackupDir = func(ctx context.Context, dir string) error {
		require.NotEmpty(t, dir)
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, id := range []string{"target", "other"} {
		require.NoError(t, m.Create(id, id, "test", "", t.TempDir(), nil, false, ProcessTypeDirect, "", "", 0, 0))
	}
	inst := m.instances["target"]
	inst.State = StateCrashed
	_, release, err := m.BeginBackupRestore(ctx, "target")
	require.NoError(t, err)
	defer release()
	require.ErrorIs(t, m.CheckWorldBackupStopped(ctx, "target"), ErrWorldBackupNotStopped)
	require.ErrorIs(t, m.StartContext(ctx, "target"), ErrWorldBackupInProgress)
	require.ErrorIs(t, m.Remove("target"), ErrWorldBackupInProgress)
	_, _, err = m.BeginBackupRestore(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupInProgress)
	_, otherRelease, err := m.BeginWorldBackup(ctx, "other")
	require.NoError(t, err)
	defer otherRelease()
	release()
	inst.State = StateStopped
	_, finish, err := m.BeginWorldBackup(ctx, "target")
	require.NoError(t, err)
	defer finish()
	release()
	_, _, err = m.BeginBackupRestore(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupInProgress)
	finish()
	inst.State = StateRunning
	_, _, err = m.BeginBackupRestore(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupNotStopped)
}

func TestWorldBackupChecksDockerRestartPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		allowed        bool
	}{
		{"已退出且禁重启", `{"State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, true},
		{"刚创建且禁重启", `{"State":{"Status":"created"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, true},
		{"已退出但总是重启", `{"State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"always"}}}`, false},
		{"手工停止例外", `{"State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"unless-stopped"}}}`, false},
		{"失败自动重启", `{"State":{"Status":"exited"},"HostConfig":{"RestartPolicy":{"Name":"on-failure"}}}`, false},
		{"缺少主机配置", `{"State":{"Status":"exited"}}`, false},
		{"缺少策略", `{"State":{"Status":"created"},"HostConfig":{}}`, false},
		{"运行中", `{"State":{"Status":"running"},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, false},
		{"状态冲突", `{"State":{"Status":"exited","Restarting":true},"HostConfig":{"RestartPolicy":{"Name":"no"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 仅在回环端口模拟本次检查，不依赖节点上的 Docker 守护进程。
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/_ping") {
					w.Header().Set("API-Version", "1.47")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/info"):
					_, _ = fmt.Fprint(w, `{"ID":"test-engine"}`)
					return
				case strings.HasSuffix(r.URL.Path, "/containers/json"):
					_, _ = fmt.Fprint(w, `[{"Id":"test-id","Names":["/jianmanager-docker"],"State":"exited","Labels":{"com.jianmanager.instance":"docker","com.jianmanager.managed":"true"}}]`)
					return
				}
				if !strings.HasSuffix(r.URL.Path, "/containers/test-id/json") {
					t.Errorf("意外检查路径 %s", r.URL.Path)
					http.Error(w, "请求错误", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"Id":"test-id","Name":"/jianmanager-docker","Config":{"Labels":{"com.jianmanager.instance":"docker","com.jianmanager.managed":"true"}},`+tc.response[1:])
			}))
			defer srv.Close()
			t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
			t.Setenv("DOCKER_TLS_VERIFY", "")
			t.Setenv("DOCKER_CERT_PATH", "")
			m := NewManager(t.TempDir())
			require.NoError(t, m.Create("docker", "docker", "", "", t.TempDir(), nil, false, ProcessTypeDocker, "", "", 0, 0))
			_, release, err := m.BeginWorldBackup(t.Context(), "docker")
			if release != nil {
				defer release()
			}
			if tc.allowed {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrWorldBackupNotStopped)
			}
		})
	}
}

// 宿主进程检查未通过时必须撤销预留，后续请求可以重新检查。
func TestWorldBackupReleasesAfterProcessCheckFailure(t *testing.T) {
	m := NewManager(t.TempDir())
	root := t.TempDir()
	require.NoError(t, m.Create("target", "target", "test", "", root, nil, false, ProcessTypeDirect, "", "", 0, 0))
	calls := 0
	m.inspectBackupDir = func(ctx context.Context, dir string) error {
		calls++
		require.Equal(t, root, dir)
		if calls == 1 {
			return ErrWorldBackupNotStopped
		}
		return ctx.Err()
	}
	_, _, err := m.BeginWorldBackup(t.Context(), "target")
	require.ErrorIs(t, err, ErrWorldBackupNotStopped)
	_, release, err := m.BeginWorldBackup(t.Context(), "target")
	require.NoError(t, err)
	defer release()
	require.Equal(t, 2, calls)
}
