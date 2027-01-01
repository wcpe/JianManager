package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// 在写完停机检查点、尚未发出命令时模拟进程退出。续办只能核对原服务，不能猜测并补发停机。
func TestUpgradeRollbackBeforeStopCanCancel(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "control-plane"
	_, err := f.run()
	require.NoError(t, err)
	f.opts.action, f.opts.source = "rollback", ""
	f.events = nil
	orig := f.running
	f.running = func(context.Context, componentTarget) (fleetObservation, error) {
		panic("停机前中断")
	}
	require.PanicsWithValue(t, "停机前中断", func() { _, _ = f.run() })
	f.running = orig
	f.opts.dryRun = true
	result, err := f.run()
	require.NoError(t, err)
	require.Equal(t, "v2", result.Version)
	require.Empty(t, f.events)
	f.opts.dryRun, f.opts.expected = false, result.Fingerprint
	_, err = f.run()
	require.NoError(t, err)
	require.Empty(t, f.events)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.Nil(t, m.PendingUpgrade)
	require.Equal(t, "v2", f.current[""])
	f.opts.expected = ""
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, "v1", f.current[""])
}

func TestUpgradeInterruptedDuringStopRequiresConfirmation(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "control-plane"
	orig := f.lifecycle
	f.lifecycle = func(_ context.Context, _ componentTarget, action serviceAction, flags controlFlags) (any, error) {
		require.Equal(t, serviceStop, action)
		require.NotNil(t, flags.expected)
		panic("系统接收指令后中断")
	}
	require.PanicsWithValue(t, "系统接收指令后中断", func() { _, _ = f.run() })
	f.lifecycle = orig
	f.opts.action, f.opts.source = "rollback", ""
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	require.Empty(t, f.events)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.NotNil(t, m.PendingUpgrade)
	require.Equal(t, &fleetObservation{Running: true, PID: 11, Generation: 22}, m.PendingUpgrade.UnconfirmedStop)
	f.stopped[""] = true
	_, err = f.run()
	require.NoError(t, err)
	require.Equal(t, []string{"start control-plane/ v1"}, f.events)
}

func TestUpgradeCPStopTimeoutPreservesOriginalIntent(t *testing.T) {
	for _, failure := range []error{ErrServiceTimeout, errPartial} {
		t.Run(failure.Error(), func(t *testing.T) {
			f := newManagedUpgradeFixture(t)
			f.opts.role = "control-plane"
			orig := f.lifecycle
			f.lifecycle = func(context.Context, componentTarget, serviceAction, controlFlags) (any, error) {
				return nil, failure
			}
			_, err := f.run()
			require.ErrorIs(t, err, failure)
			require.ErrorIs(t, err, errPartial)
			m, err := loadJmctlManifest(f.opts.root)
			require.NoError(t, err)
			require.NotNil(t, m.PendingUpgrade)
			require.Equal(t, "stopping", m.PendingUpgrade.Phase)
			require.True(t, m.PendingUpgrade.Running)
			f.stopped[""], f.lifecycle = true, orig
			_, err = f.run()
			require.NoError(t, err)
			require.Equal(t, []string{"switch control-plane/ v2", "start control-plane/ v2"}, f.events)
			require.False(t, f.stopped[""])
		})
	}
}

func TestUpgradeBrokenTargetRestartsOriginal(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(map[bool]string{true: "missing", false: "damaged"}[missing], func(t *testing.T) {
			f := newManagedUpgradeFixture(t)
			f.opts.role = "control-plane"
			orig := f.lifecycle
			f.lifecycle = func(ctx context.Context, c componentTarget, act serviceAction, o controlFlags) (any, error) {
				result, err := orig(ctx, c, act, o)
				if act == serviceStop {
					next := c.Manifest.PendingUpgrade.Next.component(c)
					path := filepath.Join(c.Root, next.ProgramPath)
					if missing {
						require.NoError(t, os.Remove(path))
					} else {
						require.NoError(t, os.WriteFile(path, []byte("broken"), 0600))
					}
				}
				return result, err
			}
			// 此处实际服务仍指向旧版。补偿不应对其发起任何切换。
			f.switchService = func(context.Context, string, jmctlManifestComponent, jmctlManifestComponent, bool) error {
				t.Fatal("已核实原服务，不能重复切换")
				return nil
			}
			_, err := f.run()
			require.ErrorContains(t, err, "已恢复原程序")
			require.Equal(t, []string{"stop control-plane/ v1", "start control-plane/ v1"}, f.events)
			m, err := loadJmctlManifest(f.opts.root)
			require.NoError(t, err)
			require.Nil(t, m.PendingUpgrade)
		})
	}
}

func TestUpgradeRestartAfterCommitBeforeCheckpoint(t *testing.T) {
	for _, restore := range []bool{true, false} {
		t.Run(map[bool]string{true: "restore", false: "resume"}[restore], func(t *testing.T) {
			f := newManagedUpgradeFixture(t)
			f.opts.role, f.opts.worker = "worker", "lobby"
			switchService := f.switchService
			f.switchService = func(ctx context.Context, root string, b, a jmctlManifestComponent, registered bool) error {
				require.NoError(t, switchService(ctx, root, b, a, registered))
				f.stopped["lobby"] = false
				panic("注册已切换后主机重启")
			}
			require.PanicsWithValue(t, "注册已切换后主机重启", func() { _, _ = f.run() })
			f.switchService = switchService
			f.events = nil
			if restore {
				f.interrupted = true
				f.opts.action, f.opts.source, f.opts.dryRun = "rollback", "", true
				preview, err := f.run()
				require.NoError(t, err)
				require.NotNil(t, preview.Components[0].Impact)
				require.Equal(t, "stop-lobby-v2", preview.Components[0].Impact.Fingerprint)
				f.opts.dryRun = false
				_, err = f.run()
				require.ErrorIs(t, err, errRefused)
				require.Empty(t, f.events)
				f.opts.accepted = []string{"stop-lobby-v2"}
			}
			_, err := f.run()
			require.NoError(t, err)
			m, err := loadJmctlManifest(f.opts.root)
			require.NoError(t, err)
			require.Nil(t, m.PendingUpgrade)
			if restore {
				require.Equal(t, []string{"stop worker/lobby v2", "switch worker/lobby v1", "start worker/lobby v1"}, f.events)
			} else {
				require.Empty(t, f.events)
				require.Equal(t, "v2", f.current["lobby"])
			}
		})
	}
}

func TestUpgradeRestoreResumesAfterOriginalAutoStart(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role, f.opts.worker = "worker", "lobby"
	f.failHealth = true
	orig := f.switchService
	f.switchService = func(ctx context.Context, root string, b, a jmctlManifestComponent, registered bool) error {
		require.NoError(t, orig(ctx, root, b, a, registered))
		if a.Version == "v1" {
			f.stopped["lobby"] = false
			panic("恢复注册后主机重启")
		}
		return nil
	}
	require.PanicsWithValue(t, "恢复注册后主机重启", func() { _, _ = f.run() })
	f.switchService = orig
	f.events = nil
	f.opts.action, f.opts.source = "rollback", ""
	_, err := f.run()
	require.NoError(t, err)
	require.Empty(t, f.events)
	m, err := loadJmctlManifest(f.opts.root)
	require.NoError(t, err)
	require.Nil(t, m.PendingUpgrade)
	require.Equal(t, "recovered", m.LastOperation.Phase)
	require.Equal(t, "v1", f.current["lobby"])
}

func TestServiceSwitchRecognizesRunningRegistration(t *testing.T) {
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			f, s := mockServiceSwitch(t, platform, true)
			require.NoError(t, s.apply(t.Context()))
			writeSwitchFixturePlan(t, s.from)
			f.running = true
			f.mutations = nil
			got, err := s.observe(t.Context(), true)
			require.NoError(t, err)
			require.True(t, got.atTarget)
			require.False(t, got.Stopped)
			require.ErrorContains(t, s.apply(t.Context()), "尚未停止")
			require.Empty(t, f.mutations)
			_, err = readSwitchPlan(s.from, s.from)
			require.NoError(t, err)
		})
	}
}

func TestServiceSwitchOnlyPendingRecoveryMayDiscardBadSource(t *testing.T) {
	f, s := mockServiceSwitch(t, runtime.GOOS, true)
	original := f.component
	next := original
	next.Version = "v2"
	next.ProgramPath = "cp/versions/v2/" + installBinaryName("control-plane")
	next.SHA256 = testJmctlSHA([]byte("new"))
	ctx, root := t.Context(), s.from.InstallRoot
	require.NoError(t, switchManagedServiceBinary(ctx, root, original, next, true))
	require.NoError(t, os.Remove(s.to.ProgramPath))
	require.NoError(t, os.Remove(filepath.Dir(s.to.ProgramPath)))
	require.ErrorContains(t, switchManagedServiceBinary(ctx, root, next, original, true), "校验失败")
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	m.PendingUpgrade = &upgradePending{Action: "upgrade", Phase: "restoring", Role: original.Role, Next: upgradeRecord(next, ""), Registered: true, Running: true}
	require.NoError(t, writeJmctlManifest(root, m))
	f.running = true
	require.Error(t, switchManagedServiceBinary(ctx, root, next, original, true))
	f.running = false
	require.NoError(t, switchManagedServiceBinary(ctx, root, next, original, true))
	checkSwitchFixture(t, f, s.from)
}

func TestUpgradePendingKeepsDockerEndpoint(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:0")
	f := newManagedUpgradeFixture(t)
	p := upgradePending{Action: "upgrade", Role: "worker", DockerEndpoint: "changed"}
	target := componentTarget{Root: f.opts.root, Role: "worker", Worker: "lobby"}
	require.ErrorContains(t, p.verifyEngine(t.Context(), target), "端点")
	p.Action = "rollback"
	require.NoError(t, p.verifyEngine(t.Context(), target))
}

func TestUpgradeDockerIdentityNeedsOneWorker(t *testing.T) {
	for _, args := range [][]string{{"--docker-engine-id", "example"}, {"worker", "--docker-engine-id", "example"}, {"cp", "--docker-engine-id", "example"}} {
		_, err := parseUpgradeOptions("", "upgrade", args)
		require.Error(t, err)
	}
	options, err := parseUpgradeOptions("", "upgrade", []string{"worker", "--name", "lobby", "--docker-engine-id", "example", "--dry-run"})
	require.NoError(t, err)
	require.Equal(t, "example", options.dockerEngineID)
}

func TestUpgradeLegacyDockerPreviewAndCommit(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "worker"
	f.opts.worker = "survival"
	f.opts.dryRun = true
	dir := filepath.Join(f.opts.root, "workers", "survival", "data", "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "instances.json"), []byte("{\"instances\":[{\"uuid\":\"old\",\"state\":\"STOPPED\",\"processType\":\"docker\"}]}"), 0600))
	var switched atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			t.Error("不得修改引擎")
		}
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("API-Version", "1.47")
		case strings.HasSuffix(r.URL.Path, "/version"):
			_, _ = w.Write([]byte("{\"ApiVersion\":\"1.47\",\"Version\":\"example\"}"))
		case strings.HasSuffix(r.URL.Path, "/info"):
			if switched.Load() {
				_, _ = w.Write([]byte("{\"ID\":\"replacement\"}"))
			} else {
				_, _ = w.Write([]byte("{\"ID\":\"fixture-daemon\"}"))
			}
		default:
			http.Error(w, "unexpected", 400)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	for _, name := range []string{"DOCKER_API_VERSION", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"} {
		t.Setenv(name, "")
	}
	_, err := f.run()
	require.ErrorContains(t, err, "--docker-engine-id")
	f.opts.dockerEngineID = "fixture-daemon"
	plan, err := f.run()
	require.NoError(t, err)
	require.Len(t, plan.Components, 1)
	require.Len(t, plan.Components[0].DockerEndpoint, 64)
	require.NoFileExists(t, filepath.Join(dir, ".jm-docker-engine"))
	f.opts.expected = plan.Fingerprint
	f.opts.dryRun = false
	switched.Store(true)
	_, err = f.run()
	require.Error(t, err)
	require.Empty(t, f.events)
	require.NoFileExists(t, filepath.Join(dir, ".jm-docker-engine"))
	switched.Store(false)
	_, err = f.run()
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, ".jm-docker-engine"))
	require.Equal(t, "v2", f.current["survival"])
}
