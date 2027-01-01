package service

import (
	"context"
	"testing"
)

func TestGuardManagedSelfUpdate(t *testing.T) {
	svc := &SelfUpdateService{}
	svc.SetManagedByJmctl(true)
	if err := svc.guardManagedSelfUpdate(); err != ErrManagedSelfUpdateBlocked {
		t.Fatalf("managed deployment should be blocked, got %v", err)
	}
	svc.SetManagedByJmctl(false)
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "0")
	if err := svc.guardManagedSelfUpdate(); err != nil {
		t.Fatalf("unmanaged deployment should keep legacy behavior, got %v", err)
	}
}

func TestManagedSelfUpdateEntrypointsBlockBeforeDependencies(t *testing.T) {
	svc := &SelfUpdateService{}
	svc.SetManagedByJmctl(true)
	if _, _, err := svc.UpgradeControlPlane(context.Background(), ""); err != ErrManagedSelfUpdateBlocked {
		t.Fatalf("control-plane upgrade should be blocked, got %v", err)
	}
	if _, _, err := svc.RollbackControlPlane(context.Background()); err != ErrManagedSelfUpdateBlocked {
		t.Fatalf("control-plane rollback should be blocked, got %v", err)
	}
}

// 受管面板仍可维护未受管节点，节点自己核验自身的托管状态。
func TestManagedPanelDelegatesNodeRollback(t *testing.T) {
	svc := &SelfUpdateService{nodeRollbackFn: func(id uint) (string, string, error) { return "current", "previous", nil }}
	svc.SetManagedByJmctl(true)
	if _, to, err := svc.RollbackNode(context.Background(), 1); err != nil || to != "previous" {
		t.Fatalf("回滚未到达节点: %s %v", to, err)
	}
}

func TestContainerSelfUpdateBlockedBeforeDependencies(t *testing.T) {
	t.Setenv("JIANMANAGER_CONTAINER_MODE", "1")
	svc := &SelfUpdateService{}
	if err := svc.guardManagedSelfUpdate(); err != ErrContainerSelfUpdateBlocked {
		t.Fatalf("container self-update should be blocked, got %v", err)
	}
	if _, _, err := svc.UpgradeControlPlane(context.Background(), ""); err != ErrContainerSelfUpdateBlocked {
		t.Fatalf("container control-plane upgrade should be blocked, got %v", err)
	}
}
