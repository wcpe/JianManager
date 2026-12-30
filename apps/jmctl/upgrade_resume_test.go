package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 原服务手动停止但开启了开机自启。断电后必须恢复原停止意图，不能直接结束待办。
func TestUpgradeStoppedServiceAutoStart(t *testing.T) {
	for _, role := range []string{"control-plane", "worker"} {
		for _, action := range []string{"upgrade", "rollback"} {
			t.Run(role+"/"+action, func(t *testing.T) {
				f := newManagedUpgradeFixture(t)
				f.opts.role = role
				if role == "worker" {
					f.opts.worker = "lobby"
				}
				name := f.opts.worker
				f.stopped[name] = true
				original := f.switchService
				f.switchService = func(ctx context.Context, root string, b, a jmctlManifestComponent, reg bool) error {
					require.NoError(t, original(ctx, root, b, a, reg))
					f.stopped[name] = false
					panic("切换后重启")
				}
				require.PanicsWithValue(t, "切换后重启", func() { _, _ = f.run() })
				f.switchService = original
				f.events = nil
				f.interrupted = true
				f.opts.action, f.opts.source, f.opts.dryRun = action, "", true
				preview, err := f.run()
				require.NoError(t, err)
				require.False(t, preview.Components[0].Running)
				require.Contains(t, preview.Components[0].ResumeStep, "停止")
				require.Empty(t, f.events)
				f.opts.dryRun, f.opts.expected = false, preview.Fingerprint
				if role == "worker" {
					require.NotNil(t, preview.Components[0].Impact)
					_, err = f.run()
					require.ErrorIs(t, err, errRefused)
					require.Empty(t, f.events)
					f.opts.accepted = []string{preview.Components[0].Impact.Fingerprint}
				}
				_, err = f.run()
				require.NoError(t, err)
				require.True(t, f.stopped[name])
				want := []string{"stop " + role + "/" + name + " v2"}
				if action == "rollback" {
					want = append(want, "switch "+role+"/"+name+" v1")
				}
				require.Equal(t, want, f.events)
				m, err := loadJmctlManifest(f.opts.root)
				require.NoError(t, err)
				require.Nil(t, m.PendingUpgrade)
			})
		}
	}
}

func TestUpgradeStopClientFailurePreservesIntent(t *testing.T) {
	for _, rejected := range []bool{false, true} {
		t.Run(map[bool]string{false: "lost-reply", true: "permission-denied"}[rejected], func(t *testing.T) {
			f := newManagedUpgradeFixture(t)
			f.opts.role = "control-plane"
			issue := errors.New("服务管理器连接中断")
			lifecycleCommand = func(ctx context.Context, n string, args ...string) ([]byte, error) {
				require.NoError(t, ctx.Err())
				if args[0] == "stop" {
					if rejected {
						return []byte("Access is denied"), issue
					}
					return nil, issue
				}
				require.Contains(t, []string{"queryex", "show"}, args[0])
				return []byte("LoadState=loaded\nActiveState=active\nMainPID=11\nSTATE : 4 RUNNING\r\nPID : 11\r\n"), nil
			}
			orig := f.lifecycle
			f.lifecycle = func(ctx context.Context, c componentTarget, act serviceAction, _ controlFlags) (any, error) {
				return manageService(ctx, serviceTarget{Name: c.Role, Unit: "unit", Managed: true}, act, 5*time.Second)
			}
			_, err := f.run()
			m, e := loadJmctlManifest(f.opts.root)
			require.NoError(t, e)
			if rejected {
				require.ErrorIs(t, err, ErrServicePermission)
				require.Nil(t, m.PendingUpgrade)
				return
			}
			require.ErrorIs(t, err, errPartial)
			require.ErrorIs(t, err, issue)
			require.NotNil(t, m.PendingUpgrade)
			require.True(t, m.PendingUpgrade.Running)
			f.opts.action, f.opts.source = "rollback", ""
			_, err = f.run()
			require.ErrorIs(t, err, errPartial, "上次指令效果不明时，不能立即将原代次判为已恢复")
			m, e = loadJmctlManifest(f.opts.root)
			require.NoError(t, e)
			require.NotNil(t, m.PendingUpgrade)
			f.opts.action = "upgrade"
			f.stopped[""] = true
			f.lifecycle = orig
			_, err = f.run()
			require.NoError(t, err)
			require.Equal(t, []string{"switch control-plane/ v2", "start control-plane/ v2"}, f.events)
		})
	}
}

func TestUpgradeUnconfirmedStopRequiresFreshAcknowledgement(t *testing.T) {
	f := newManagedUpgradeFixture(t)
	f.opts.role = "control-plane"
	f.lifecycle = func(context.Context, componentTarget, serviceAction, controlFlags) (any, error) {
		return nil, errPartial
	}
	_, err := f.run()
	require.ErrorIs(t, err, errPartial)
	f.opts.action, f.opts.source, f.opts.dryRun = "rollback", "", true
	preview, err := f.run()
	require.NoError(t, err)
	require.Contains(t, preview.Warning, "延迟退出")
	f.opts.expected, f.opts.dryRun = preview.Fingerprint, false
	_, err = f.run()
	require.ErrorIs(t, err, errPartial)
	m, e := loadJmctlManifest(f.opts.root)
	require.NoError(t, e)
	require.NotNil(t, m.PendingUpgrade)
	m.LastOperation.UpdatedAt = time.Now().Add(-2 * time.Minute).UTC()
	require.NoError(t, writeJmctlManifest(f.opts.root, m))
	f.opts.expected = ""
	_, err = f.run()
	require.ErrorIs(t, err, errPartial)
	f.opts.dryRun = true
	preview, err = f.run()
	require.NoError(t, err)
	f.opts.expected, f.opts.dryRun = preview.Fingerprint, false
	_, err = f.run()
	require.ErrorIs(t, err, errPartial)
	require.ErrorContains(t, err, "延迟退出")
	m, e = loadJmctlManifest(f.opts.root)
	require.NoError(t, e)
	require.Nil(t, m.PendingUpgrade)
	require.Empty(t, f.events)
}

func TestUpgradeRequiresCompleteWorkerBackup(t *testing.T) {
	for _, duringResume := range []bool{true, false} {
		t.Run(map[bool]string{true: "resume", false: "before-commit"}[duringResume], func(t *testing.T) {
			f := newManagedUpgradeFixture(t)
			f.opts.role, f.opts.worker = "worker", "lobby"
			remove := func(m *jmctlManifest) {
				c, ok := findManifestServiceComponent(m, "worker", "lobby")
				require.True(t, ok)
				backup, err := upgradeBackup(f.opts.root, m.PendingUpgrade.ID)
				require.NoError(t, err)
				require.NoError(t, os.Remove(emergencyBinary(filepath.Join(backup, c.ProgramPath))))
			}
			if duringResume {
				orig := f.switchService
				f.switchService = func(context.Context, string, jmctlManifestComponent, jmctlManifestComponent, bool) error {
					panic("进入切换阶段")
				}
				require.PanicsWithValue(t, "进入切换阶段", func() { _, _ = f.run() })
				f.switchService = orig
				m, e := loadJmctlManifest(f.opts.root)
				require.NoError(t, e)
				remove(m)
			} else {
				orig := f.healthy
				f.healthy = func(ctx context.Context, c componentTarget, expected string) (string, error) {
					if c.Component.Version == "v2" {
						remove(c.Manifest)
					}
					return orig(ctx, c, expected)
				}
			}
			_, err := f.run()
			require.Error(t, err)
			m, e := loadJmctlManifest(f.opts.root)
			require.NoError(t, e)
			c, ok := findManifestServiceComponent(m, "worker", "lobby")
			require.True(t, ok)
			require.Equal(t, "v1", c.Version)
			require.Nil(t, c.PreviousVersion)
			if duringResume {
				f.opts.action, f.opts.source = "rollback", ""
				_, err = f.run()
				require.NoError(t, err)
			}
			require.False(t, f.stopped["lobby"])
		})
	}
}
