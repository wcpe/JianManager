package main

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEnrollmentHintUsesExactRootAndArgv(t *testing.T) {
	root := filepath.Join(t.TempDir(), "第二套 用户's $test")
	hint, argv := enrollmentInstruction(root, "lobby")
	require.Equal(t, []string{"worker", "enroll", "--dir", root, "--name", "lobby"}, argv)
	require.Contains(t, hint, "--dir '"+filepath.Dir(root))
	if runtime.GOOS == "windows" {
		require.Contains(t, hint, "用户''s $test' --name lobby")
	} else {
		require.Contains(t, hint, "用户'\\''s $test' --name lobby")
	}
}

func TestFleetApprovalRejectsChangedScope(t *testing.T) {
	m := &jmctlManifest{DeploymentID: "demo", Revision: 8}
	items := []deploymentOperation{
		{Role: "worker", Node: "first", State: "等待中断确认", observed: fleetObservation{true, 21, 88}, Impact: &impactPreview{Fingerprint: "stop-a"}},
		{Role: "worker", Node: "second", State: "保持原状"},
	}
	plan := fleetFingerprint("stop", m, items)
	items[0].State = "计划执行"
	items[0].accept = "stop-a"
	require.Equal(t, plan, fleetFingerprint("stop", m, items), "确认本身不应改变计划")
	require.NotEqual(t, plan, fleetFingerprint("restart", m, items))
	require.NotEqual(t, plan, fleetFingerprint("stop", m, items[:1]))
	m.Revision++
	require.NotEqual(t, plan, fleetFingerprint("stop", m, items))
	m.Revision--
	items[1].observed = fleetObservation{true, 22, 89}
	require.NotEqual(t, plan, fleetFingerprint("stop", m, items), "空载节点从停止变为运行")
	items[1].observed = fleetObservation{}
	items[0].observed.Generation++
	require.NotEqual(t, plan, fleetFingerprint("stop", m, items), "相同 PID 换代")
	items[0].observed.Generation--
	items[0].Impact.Fingerprint = "stop-b"
	require.NotEqual(t, plan, fleetFingerprint("stop", m, items), "影响已变化")
}

func TestOnlyManualPanelStartAllowedDuringWorkerRecovery(t *testing.T) {
	m := &jmctlManifest{PendingUpgrade: &upgradePending{Role: "worker", Phase: "verifying"}}
	cp := componentTarget{Role: "control-plane", Manifest: m}
	require.True(t, canRunComponentAction(cp, "start"))
	for _, op := range []string{"restart", "stop", "enable", "uninstall", "apply"} {
		require.False(t, canRunComponentAction(cp, op))
	}
	require.False(t, canRunComponentAction(componentTarget{Role: "worker", Manifest: m}, "start"))
	m.PendingInstall = &pendingInstall{}
	require.False(t, canRunComponentAction(cp, "start"))
	m.PendingInstall = nil
	m.PendingUpgrade.Role = "control-plane"
	require.False(t, canRunComponentAction(cp, "start"))
}

func TestInstallExplicitOfflineNeedsLocalSource(t *testing.T) {
	root := t.TempDir()
	for _, flag := range []string{"--online=false", "-online=false", "--online=0"} {
		_, err := parseInstallCLIArgs([]string{"worker", "--dir", root, flag})
		require.Error(t, err)
		o, err := parseInstallCLIArgs([]string{"worker", "--dir", root, flag, "--source", root})
		require.NoError(t, err)
		require.False(t, o.online)
	}
}

// 只拦截本测试模拟的 SCM。没有任何真实服务调用。
func TestConcurrentWorkerStartNeverIssuesNativeStop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SCM")
	}
	req := installTestRequest(t)
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	target, err := selectManifestComponent(req.Destination, m, "worker", "lobby")
	require.NoError(t, err)
	target.Component.InstallPhase = "enrolled"
	plan, err := managedRegistrationPlan(target.Root, target.Component)
	require.NoError(t, err)
	old, orig := lifecycleCommand, readSCMRegistration
	paths := checkServicePaths
	checkServicePaths = func(ServiceRegistrationPlan) error { return nil }
	t.Cleanup(func() { checkServicePaths = paths })
	t.Cleanup(func() { lifecycleCommand, readSCMRegistration = old, orig })
	readSCMRegistration = func(string) (scmRegistration, error) {
		return scmRegistration{registrationState: registrationState{Stopped: true}, ImagePath: plan.scmImagePath(), Environment: plan.Environment}, nil
	}
	var calls []string
	lifecycleCommand = func(_ context.Context, n string, args ...string) ([]byte, error) {
		calls = append(calls, args[0])
		if args[0] == "queryex" {
			if len(calls) == 1 {
				return []byte("STATE : 1 STOPPED\r\nPID : 0\r\n"), nil
			}
			return []byte("STATE : 4 RUNNING\r\nPID : 345\r\n"), nil
		}
		return nil, errors.New("unexpected service mutation")
	}
	_, err = executeLifecycle(context.Background(), target, serviceRestart, controlFlags{})
	require.Equal(t, []string{"queryex", "queryex"}, calls)
	require.ErrorIs(t, err, errRefused)
}

func TestStopAfterSubmissionKeepsUnknownOutcome(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("service manager required")
	}
	old := lifecycleCommand
	t.Cleanup(func() { lifecycleCommand = old })
	for _, tc := range []string{"late", "missing", "running"} {
		t.Run(tc, func(t *testing.T) {
			calls := 0
			unknown := errors.New("unavailable")
			lifecycleCommand = func(_ context.Context, n string, args ...string) ([]byte, error) {
				if args[0] == "stop" {
					return nil, nil
				}
				calls++
				if calls == 3 && tc == "missing" {
					return nil, unknown
				}
				if calls == 2 && tc != "late" {
					return []byte("LoadState=loaded\nActiveState=inactive\nMainPID=0\nSTATE : 1 STOPPED\r\nPID : 0\r\n"), nil
				}
				return []byte("LoadState=loaded\nActiveState=active\nMainPID=11\nSTATE : 4 RUNNING\r\nPID : 11\r\n"), nil
			}
			_, err := manageService(context.Background(), serviceTarget{Name: "control-plane", Unit: "unit", Managed: true}, serviceStop, 100*time.Millisecond)
			require.ErrorIs(t, err, errPartial)
			if tc == "late" {
				require.ErrorIs(t, err, ErrServiceTimeout)
			}
			if tc == "missing" {
				require.ErrorIs(t, err, unknown)
			}
		})
	}
}
