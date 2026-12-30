package main

import (
	"context"
	"testing"
	"time"
)

func TestApplyServiceRegistrationPlanDryRun(t *testing.T) {
	plan := ServiceRegistrationPlan{
		Platform: "linux", Role: "worker", ServiceName: "jianmanager-worker-lobby",
		ProgramPath: t.TempDir() + "/worker", WorkingDirectory: t.TempDir(),
		Arguments:   []string{"--data-dir", t.TempDir() + "/data"},
		Environment: []string{"JIANMANAGER_JMCTL_MANAGED=1"},
		SCMCommand:  []string{"sc.exe", "create", "jianmanager-worker-lobby"},
		SystemdUnit: "[Service]\nEnvironment=JIANMANAGER_JMCTL_MANAGED=1\n",
	}
	result, err := ApplyServiceRegistrationPlan(context.Background(), plan, ServiceApplyActionApply, true, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !result.DryRun || result.Changed || len(result.Commands) == 0 {
		t.Fatalf("unexpected dry-run result: %+v", result)
	}
	if len(result.Commands[0]) == 0 {
		t.Fatalf("unexpected empty command: %+v", result.Commands)
	}
}

func TestApplyServiceRegistrationPlanRejectsUnknownAction(t *testing.T) {
	plan := ServiceRegistrationPlan{Platform: "linux", ServiceName: "jianmanager-cp", ProgramPath: "/tmp/control-plane"}
	_, err := ApplyServiceRegistrationPlan(context.Background(), plan, ServiceApplyAction("unknown"), true, time.Second)
	if err == nil {
		t.Fatal("expected invalid action error")
	}
}
