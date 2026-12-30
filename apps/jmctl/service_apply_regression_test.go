package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 所有平台共用模拟的系统注册记录，测试不得连接本机 SCM 或 systemd。
type mockRegistration struct {
	plan                      ServiceRegistrationPlan
	component                 jmctlManifestComponent
	registered, running, auto bool
	imagePath, unitPath       string
	env                       []string
	mutations                 []string
	fail                      string
}

func mockService(t *testing.T, platform string) *mockRegistration {
	t.Helper()
	root := filepath.Join(t.TempDir(), "管理 节点")
	c := jmctlManifestComponent{Role: "control-plane", ServiceName: "jianmanager-" + deploymentID(root) + "-cp", Managed: true, ProgramPath: "cp/versions/v1/control-plane.exe", ConfigPath: "cp/control-plane.yml", DataPath: "cp/data", SHA256: testJmctlSHA([]byte("program"))}
	plan, err := buildServiceRegistrationPlan(root, c, platform)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(plan.ProgramPath), 0o700))
	require.NoError(t, os.WriteFile(plan.ProgramPath, []byte("program"), 0o755))
	require.NoError(t, os.WriteFile(plan.Arguments[0], []byte("config"), 0o600))
	require.NoError(t, writeJmctlManifest(root, &jmctlManifest{SchemaVersion: 1, DeploymentID: deploymentID(root), ServiceScope: "system", Revision: 1, Components: []jmctlManifestComponent{c}}))
	fake := &mockRegistration{plan: plan, component: c, unitPath: plan.unitPath(), imagePath: plan.scmImagePath()}
	oldCmd, oldInspect, oldRecovery := serviceApplyCommand, readSCMRegistration, configureSCMRecovery
	oldPaths := checkServicePaths
	checkServicePaths = func(ServiceRegistrationPlan) error { return nil }
	t.Cleanup(func() {
		serviceApplyCommand, readSCMRegistration, configureSCMRecovery = oldCmd, oldInspect, oldRecovery
		checkServicePaths = oldPaths
	})
	readSCMRegistration = func(name string) (scmRegistration, error) {
		require.Equal(t, plan.ServiceName, name)
		if !fake.registered {
			return scmRegistration{}, ErrServiceTargetUnknown
		}
		return scmRegistration{registrationState: registrationState{Stopped: !fake.running, AutoStart: fake.auto}, ImagePath: fake.imagePath, Environment: fake.env}, nil
	}
	configureSCMRecovery = func(p ServiceRegistrationPlan) error {
		require.Equal(t, []int{5, 15, 30}, p.SCMRestartDelays)
		fake.mutations = append(fake.mutations, "recovery")
		if fake.fail == "recovery" {
			return os.ErrPermission
		}
		return nil
	}
	serviceApplyCommand = func(ctx context.Context, exe string, args ...string) ([]byte, error) {
		require.NoError(t, ctx.Err())
		require.NotContains(t, strings.Join(args, " "), "\x00")
		if fake.plan.ServiceScope == "user" {
			require.Equal(t, "systemctl", exe)
			require.Equal(t, "--user", args[0])
			args = args[1:]
		}
		if args[0] == "show" {
			require.Equal(t, "systemctl", exe)
			require.Equal(t, plan.ServiceName+".service", args[1])
			if !fake.registered {
				return []byte("ActiveState=inactive\nLoadState=not-found\n"), nil
			}
			state, file, pid := "inactive", "linked", 0
			if fake.running {
				state, pid = "active", 123
			}
			if fake.auto {
				file = "enabled"
			}
			return []byte(fmt.Sprintf("ActiveState=%s\nMainPID=%d\nId=%s.service\nLoadState=loaded\nFragmentPath=%s\nUnitFileState=%s\nNeedDaemonReload=no\n", state, pid, plan.ServiceName, fake.unitPath, file)), nil
		}
		fake.mutations = append(fake.mutations, args[0])
		if args[0] == fake.fail {
			return nil, os.ErrPermission
		}
		switch args[0] {
		case "create":
			require.Equal(t, []string{"create", plan.ServiceName, "binPath=", "\"" + plan.ProgramPath + "\" \"" + plan.Arguments[0] + "\"", "start=", "demand"}, args)
			fake.registered = true
		case "ADD":
			require.Equal(t, "reg.exe", exe)
			require.Equal(t, []string{"REG_MULTI_SZ", "/s", "|", "/d"}, args[5:9])
			fake.env = strings.Split(args[9], "|")
			require.Equal(t, plan.Environment, fake.env)
		case "link":
			require.Equal(t, plan.unitPath(), args[1])
			fake.registered = true
		case "enable":
			require.Equal(t, plan.unitPath(), args[1])
			fake.auto = true
		case "config":
			fake.auto = args[3] == "auto"
		case "disable", "delete":
			fake.registered, fake.auto = false, false
		case "daemon-reload":
		default:
			t.Fatalf("unexpected command %s %v", exe, args)
		}
		return nil, nil
	}
	return fake
}

func (f *mockRegistration) apply(t *testing.T, action ServiceApplyAction) error {
	t.Helper()
	result, err := registrationPreview(f.plan, action, false)
	require.NoError(t, err)
	return executeRegistration(t.Context(), &result, f.component.SHA256)
}

func TestRegistrationBothPlatforms(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			f := mockService(t, platform)
			f.plan.AutoStart = true
			require.NoError(t, f.apply(t, ServiceApplyActionApply))
			require.True(t, f.registered && f.auto)
			if platform == "linux" {
				require.Equal(t, []string{"link", "daemon-reload", "enable"}, f.mutations)
			} else {
				require.Equal(t, []string{"create", "ADD", "recovery", "config"}, f.mutations)
			}
			f.mutations = nil
			require.NoError(t, f.apply(t, ServiceApplyActionApply))
			require.Empty(t, f.mutations)
			f.running = true
			require.Error(t, f.apply(t, ServiceApplyActionRemove))
			require.Empty(t, f.mutations)
			require.NoError(t, f.apply(t, ServiceApplyActionDisable))
			require.True(t, f.registered && !f.auto && f.running)
			if platform == "linux" {
				require.Equal(t, []string{"disable", "link", "daemon-reload"}, f.mutations)
			}
			require.NoError(t, f.apply(t, ServiceApplyActionEnable))
			f.running = false
			require.NoError(t, f.apply(t, ServiceApplyActionRemove))
			require.False(t, f.registered)
		})
	}
}

func TestRegistrationRejectsForeignService(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			f := mockService(t, platform)
			f.registered = true
			f.imagePath += " --other"
			f.unitPath += ".other"
			f.env = f.plan.Environment
			for _, action := range []ServiceApplyAction{ServiceApplyActionApply, ServiceApplyActionRemove, ServiceApplyActionEnable, ServiceApplyActionDisable} {
				require.ErrorIs(t, f.apply(t, action), ErrServiceNotManaged)
			}
			require.Empty(t, f.mutations)
		})
	}
}

func TestRegistrationPartialFailure(t *testing.T) {
	for _, tc := range []struct {
		platform, fail string
		want           []string
	}{
		{"windows", "create", []string{"create"}},
		{"windows", "ADD", []string{"create", "ADD", "delete"}},
		{"windows", "recovery", []string{"create", "ADD", "recovery", "delete"}},
		{"linux", "link", []string{"link"}},
		{"linux", "enable", []string{"link", "daemon-reload", "enable", "disable", "daemon-reload"}},
	} {
		t.Run(tc.platform+"-"+tc.fail, func(t *testing.T) {
			f := mockService(t, tc.platform)
			f.plan.AutoStart = true
			f.fail = tc.fail
			require.ErrorIs(t, f.apply(t, ServiceApplyActionApply), os.ErrPermission)
			require.Equal(t, tc.want, f.mutations)
			require.False(t, f.registered)
		})
	}
}

func TestRegistrationChecksContent(t *testing.T) {
	t.Run("linux", func(t *testing.T) {
		f := mockService(t, "linux")
		require.NoError(t, f.apply(t, ServiceApplyActionApply))
		f.mutations = nil
		require.NoError(t, os.WriteFile(f.unitPath, []byte(strings.ReplaceAll(f.plan.SystemdUnit, "cp", "ab")), 0o644))
		require.ErrorIs(t, f.apply(t, ServiceApplyActionEnable), ErrServiceNotManaged)
		require.Empty(t, f.mutations)
	})
	t.Run("windows", func(t *testing.T) {
		f := mockService(t, "windows")
		require.NoError(t, f.apply(t, ServiceApplyActionApply))
		f.mutations = nil
		f.env = slices.Delete(f.env, 0, 1)
		require.ErrorIs(t, f.apply(t, ServiceApplyActionRemove), ErrServiceNotManaged)
		require.Empty(t, f.mutations)
	})
}

func TestManagedRegistrationAutoStart(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("unsupported service platform")
	}
	f := mockService(t, runtime.GOOS)
	root := f.plan.InstallRoot
	// 升级记录重读后值相同、指针不同，不能据此认定组件在操作中被替换。
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	m.Components[0].PreviousVersion = &upgradeRevision{}
	require.NoError(t, writeJmctlManifest(root, m))
	ctx := t.Context()
	require.ErrorIs(t, verifyRegisteredTarget(ctx, root, f.component), ErrServiceTargetUnknown)
	bad := f.plan
	bad.ProgramPath += ".modified"
	_, err = ApplyServiceRegistrationPlan(ctx, bad, ServiceApplyActionApply, false, 0)
	require.ErrorIs(t, err, ErrServiceNotManaged)
	for _, action := range []ServiceApplyAction{"", ServiceApplyActionStart, ServiceApplyActionStop, ServiceApplyActionRestart} {
		_, err = ApplyManagedService(ctx, ServiceApplyRequest{Root: root, Role: "cp", Action: action})
		require.Error(t, err)
	}
	require.Empty(t, f.mutations)
	_, err = ApplyServiceRegistrationPlan(ctx, f.plan, ServiceApplyActionApply, false, 0)
	require.NoError(t, err)
	require.NoError(t, verifyRegisteredTarget(ctx, root, f.component))
	for _, action := range []ServiceApplyAction{ServiceApplyActionEnable, ServiceApplyActionDisable} {
		result, err := ApplyManagedService(ctx, ServiceApplyRequest{Root: root, Role: "cp", Action: action})
		require.NoError(t, err)
		require.True(t, result.Changed)
		manifest, err := loadJmctlManifest(root)
		require.NoError(t, err)
		require.NotNil(t, manifest.Components[0].PreviousVersion)
		require.Equal(t, action == ServiceApplyActionEnable, manifest.Components[0].AutoStart)
		require.Equal(t, action == ServiceApplyActionDisable, manifest.Components[0].DisableAutostart)
	}
}

func TestUserServiceRegistrationAndRecovery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail-%v", fail), func(t *testing.T) {
			f := mockService(t, "linux")
			f.component.ServiceScope = "user"
			f.component.AutoStart = true
			plan, err := buildServiceRegistrationPlan(f.plan.InstallRoot, f.component, "linux")
			require.NoError(t, err)
			require.Contains(t, plan.SystemdUnit, "WantedBy=default.target\n")
			require.NotContains(t, plan.SystemdUnit, "multi-user.target")
			f.plan = plan
			if fail {
				f.fail = "enable"
				require.ErrorIs(t, f.apply(t, ServiceApplyActionApply), os.ErrPermission)
				require.Equal(t, []string{"link", "daemon-reload", "enable", "disable", "daemon-reload"}, f.mutations)
				require.False(t, f.registered)
				return
			}
			require.NoError(t, f.apply(t, ServiceApplyActionApply))
			require.True(t, f.registered && f.auto)
			require.NoError(t, f.apply(t, ServiceApplyActionDisable))
			require.True(t, f.registered && !f.auto)
			require.NoError(t, f.apply(t, ServiceApplyActionEnable))
			require.NoError(t, f.apply(t, ServiceApplyActionRemove))
			require.False(t, f.registered)
		})
	}
}

func TestRegistrationRejectsUnsupportedScopes(t *testing.T) {
	root := t.TempDir()
	c := jmctlManifestComponent{Role: "control-plane", ProgramPath: "cp/control-plane", ServiceScope: "user"}
	_, err := buildServiceRegistrationPlan(root, c, "windows")
	require.ErrorIs(t, err, ErrServiceUnsupported)
	c.ServiceScope = "unknown"
	_, err = buildServiceRegistrationPlan(root, c, "linux")
	require.ErrorIs(t, err, ErrServiceUnsupported)
}

func TestUserServiceDoesNotFallbackToSystem(t *testing.T) {
	f := mockService(t, "linux")
	f.plan.ServiceScope = "user"
	calls := 0
	serviceApplyCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls++
		require.Equal(t, "systemctl", name)
		require.Equal(t, []string{"--user", "show"}, args[:2])
		return nil, os.ErrPermission
	}
	require.ErrorIs(t, f.apply(t, ServiceApplyActionApply), os.ErrPermission)
	require.Equal(t, 1, calls)
}

func TestRegistrationRejectsUnsafeSystemPaths(t *testing.T) {
	f := mockService(t, "linux")
	checkServicePaths = func(plan ServiceRegistrationPlan) error {
		require.Equal(t, f.plan, plan)
		return ErrServicePermission
	}
	require.ErrorIs(t, f.apply(t, ServiceApplyActionApply), ErrServicePermission)
	require.NoFileExists(t, f.plan.unitPath())
	f.registered = true
	require.ErrorIs(t, f.apply(t, ServiceApplyActionEnable), ErrServicePermission)
	require.Empty(t, f.mutations)
}

func TestSCMRegistrationAndStartRejectUnsafePaths(t *testing.T) {
	f := mockService(t, "windows")
	checkServicePaths = func(plan ServiceRegistrationPlan) error {
		require.Equal(t, f.plan, plan)
		return ErrServicePermission
	}
	require.ErrorIs(t, f.apply(t, ServiceApplyActionApply), ErrServicePermission)
	require.Empty(t, f.mutations)
	// 即使原有注册的路径和环境都匹配，权限已变化时也不能继续启动或启用自启。
	f.registered, f.env = true, f.plan.Environment
	_, err := queryRegistration(t.Context(), f.plan)
	require.ErrorIs(t, err, ErrServicePermission)
	require.ErrorIs(t, f.apply(t, ServiceApplyActionEnable), ErrServicePermission)
	require.Empty(t, f.mutations)
}

func TestSCMSwitchChecksBothServicePaths(t *testing.T) {
	f, sw := mockServiceSwitch(t, "windows", true)
	for _, denied := range []string{sw.from.ProgramPath, sw.to.ProgramPath} {
		checkServicePaths = func(plan ServiceRegistrationPlan) error {
			if plan.ProgramPath == denied {
				return ErrServicePermission
			}
			return nil
		}
		require.ErrorIs(t, sw.apply(t.Context()), ErrServicePermission)
		require.Empty(t, f.mutations)
	}
}

func TestServicePlanGRPCBind(t *testing.T) {
	root := t.TempDir()
	for _, platform := range []string{"linux", "windows"} {
		for _, addr := range []string{"127.0.0.1", "::1"} {
			c := jmctlManifestComponent{Role: "control-plane", ProgramPath: "cp/control-plane", GRPCBind: addr}
			plan, err := buildServiceRegistrationPlan(root, c, platform)
			require.NoError(t, err)
			require.Contains(t, plan.Environment, "JIANMANAGER_JMCTL_GRPC_BIND="+addr)
			if platform == "linux" {
				require.Contains(t, plan.SystemdUnit, `Environment="JIANMANAGER_JMCTL_GRPC_BIND=`+addr+`"`)
			}
		}
		for _, addr := range []string{"localhost", "127.0.0.1:9100", "127.0.0.1\nBAD=1"} {
			_, err := buildServiceRegistrationPlan(root, jmctlManifestComponent{Role: "control-plane", ProgramPath: "cp/control-plane", GRPCBind: addr}, platform)
			require.Error(t, err)
		}
	}
}

func TestRegistrationRequiresVerifiedInputs(t *testing.T) {
	f := mockService(t, runtime.GOOS)
	root := f.plan.InstallRoot
	req := ServiceApplyRequest{Root: root, Role: "cp", Action: ServiceApplyActionApply}
	require.NoError(t, os.WriteFile(f.plan.ProgramPath, []byte("changed"), 0o755))
	_, err := ApplyManagedService(t.Context(), req)
	require.ErrorContains(t, err, "校验失败")
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	m.Components[0].ServiceName = ""
	require.NoError(t, writeJmctlManifest(root, m))
	_, err = ApplyManagedService(t.Context(), req)
	require.ErrorIs(t, err, ErrServiceNotManaged)
	m.Components[0] = jmctlManifestComponent{
		Role: "worker", NodeName: "west", Managed: true, ServiceName: "jianmanager-west", InstallPhase: "pending-enrollment",
		ProgramPath: "workers/west/worker", ConfigPath: "workers/west/worker.yml", DataPath: "workers/west/data",
	}
	require.NoError(t, writeJmctlManifest(root, m))
	req.Role, req.Worker, req.Action = "worker", "west", ServiceApplyActionEnable
	_, err = ApplyManagedService(t.Context(), req)
	require.ErrorContains(t, err, "节点身份尚未保存")
	require.Empty(t, f.mutations)
}
