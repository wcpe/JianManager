package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBuildServiceRegistrationPlan(t *testing.T) {
	root := t.TempDir()
	plan, err := BuildServiceRegistrationPlan(root, jmctlManifestComponent{Role: "worker", NodeName: "lobby", ProgramPath: "workers/lobby/versions/v1/worker.exe", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ServiceName != "jianmanager-worker-lobby" || !plan.AutoStart {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if !strings.Contains(plan.ProgramPath, filepath.Join("workers", "lobby")) {
		t.Fatalf("unexpected program path: %s", plan.ProgramPath)
	}
	if runtime.GOOS == "linux" && !strings.Contains(plan.SystemdUnit, "ExecStart=") {
		t.Fatalf("missing systemd command: %s", plan.SystemdUnit)
	}
	if runtime.GOOS == "windows" && len(plan.SCMCommand) == 0 {
		t.Fatal("missing SCM command")
	}
}

func TestWriteServiceRegistrationPlans(t *testing.T) {
	root := t.TempDir()
	paths, err := WriteServiceRegistrationPlans(root, []jmctlManifestComponent{{Role: "control-plane", ProgramPath: "cp/versions/v1/control-plane.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("expected plan files")
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing plan %s: %v", path, err)
		}
	}
}
func TestServiceStablePaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Jian Manager 中文")
	for _, tc := range []struct{ role, node, dir string }{
		{"control-plane", "", "cp"}, {"worker", "east", "workers/east"},
	} {
		component := jmctlManifestComponent{Role: tc.role, NodeName: tc.node, ServiceName: "jianmanager-abc-" + tc.role,
			ProgramPath: tc.dir + "/versions/v1/" + tc.role, ConfigPath: tc.dir + "/my config.yml", DataPath: tc.dir + "/my data"}
		plan, err := BuildServiceRegistrationPlan(root, component)
		if err != nil {
			t.Fatal(err)
		}
		if plan.WorkingDirectory != filepath.Join(root, tc.dir) || len(plan.Arguments) != 1 || plan.Arguments[0] != filepath.Join(root, component.ConfigPath) {
			t.Fatalf("service %s misdirected: %+v", tc.role, plan)
		}
		want := []string{"JIANMANAGER_JMCTL_MANAGED=1", "JIANMANAGER_JMCTL_SERVICE=" + component.ServiceName,
			"JIANMANAGER_DATA_DIR=" + filepath.Join(root, component.DataPath), "JIANMANAGER_JMCTL_WORKDIR=" + plan.WorkingDirectory}
		if strings.Join(plan.Environment, "\n") != strings.Join(want, "\n") {
			t.Fatalf("wrong service environment: %v", plan.Environment)
		}
	}
}
func TestRenderSystemdServicePaths(t *testing.T) {
	plan := ServiceRegistrationPlan{
		Role: "worker", WorkingDirectory: "/srv/面板 100%/workers/east",
		ProgramPath: "/srv/面板 100%/workers/east/versions/1/worker",
		Arguments:   []string{"/srv/面板 100%/workers/east/worker.yml"},
		Environment: []string{"JIANMANAGER_DATA_DIR=/srv/面板 100%/workers/east/data"},
	}
	unit := RenderSystemdUnit(plan)
	for _, line := range []string{
		"WorkingDirectory=/srv/面板 100%%/workers/east",
		"ExecStart=:\"/srv/面板 100%%/workers/east/versions/1/worker\" \"/srv/面板 100%%/workers/east/worker.yml\"",
		"Environment=\"JIANMANAGER_DATA_DIR=/srv/面板 100%%/workers/east/data\"",
		"KillMode=process", "RestartPreventExitStatus=78", "StartLimitBurst=4",
	} {
		if !strings.Contains(unit, "\n"+line+"\n") {
			t.Fatalf("missing %q in %s", line, unit)
		}
	}
}

func TestServicePlanSafePublication(t *testing.T) {
	root := t.TempDir()
	cp := jmctlManifestComponent{Role: "control-plane", ServiceName: "jianmanager-main", ProgramPath: "cp/v1/control-plane"}
	for _, bad := range []string{"../bad", "--help", "foo.service", "bad\nname"} {
		invalid := cp
		invalid.ServiceName = bad
		if _, err := BuildServiceRegistrationPlan(root, invalid); err == nil {
			t.Fatalf("invalid service name %q accepted", bad)
		}
	}
	paths, err := WriteServiceRegistrationPlans(root, []jmctlManifestComponent{cp})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[0], []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := cp
	other.ServiceName = "jianmanager-new"
	if _, err := WriteServiceRegistrationPlans(root, []jmctlManifestComponent{other, cp}); err == nil {
		t.Fatal("expected conflict")
	}
	data, err := os.ReadFile(paths[0])
	if err != nil || string(data) != "original" {
		t.Fatalf("existing plan replaced: %v %q", err, data)
	}
	if _, err = os.Stat(filepath.Join(root, "services", other.ServiceName+".json")); !os.IsNotExist(err) {
		t.Fatalf("new plan not rolled back: %v", err)
	}
}
