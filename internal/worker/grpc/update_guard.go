package grpc

import (
	"errors"
	"os"
	"strings"
)

// ErrManagedUpdateBlocked marks the V1 jmctl policy boundary for Worker self-update.
var ErrManagedUpdateBlocked = errors.New("jmctl 受管部署第一版暂不支持在线升级或回滚")

func isJmctlManagedDeployment() bool {
	value := strings.TrimSpace(os.Getenv("JIANMANAGER_JMCTL_MANAGED"))
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "yes")
}

// SetManagedByJmctl marks this Worker as owned by jmctl. The caller should derive
// the value from a protected service definition or install manifest.
func (s *Server) SetManagedByJmctl(managed bool) {
	if s != nil {
		s.managedByJmctl = managed
	}
}

func (s *Server) guardManagedUpdate() error {
	if s != nil && (s.managedByJmctl || isJmctlManagedDeployment()) {
		return ErrManagedUpdateBlocked
	}
	return nil
}
