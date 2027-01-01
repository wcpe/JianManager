package grpc

import "testing"

func TestGuardManagedUpdate(t *testing.T) {
	s := &Server{}
	s.SetManagedByJmctl(true)
	if err := s.guardManagedUpdate(); err != ErrManagedUpdateBlocked {
		t.Fatalf("managed worker should be blocked, got %v", err)
	}
	s.SetManagedByJmctl(false)
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "0")
	if err := s.guardManagedUpdate(); err != nil {
		t.Fatalf("unmanaged worker should keep legacy behavior, got %v", err)
	}
}

func TestContainerUpdateBlockedBeforeDependencies(t *testing.T) {
	t.Setenv("JIANMANAGER_CONTAINER_MODE", "true")
	s := &Server{}
	if err := s.guardManagedUpdate(); err != ErrContainerUpdateBlocked {
		t.Fatalf("container worker update should be blocked, got %v", err)
	}
}
