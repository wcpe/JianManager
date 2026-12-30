package service

import (
	"errors"
	"os"
	"strings"
)

// ErrManagedSelfUpdateBlocked marks the V1 jmctl policy boundary.
var ErrManagedSelfUpdateBlocked = errors.New("jmctl 受管部署第一版暂不支持在线升级或回滚")

// IsJmctlManagedDeployment reports the explicit protected service marker.
func IsJmctlManagedDeployment() bool {
	value := strings.TrimSpace(os.Getenv("JIANMANAGER_JMCTL_MANAGED"))
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "yes")
}

// SetManagedByJmctl marks this service as owned by jmctl. The caller should
// derive the value from a protected service definition or install manifest.
func (s *SelfUpdateService) SetManagedByJmctl(managed bool) {
	if s != nil {
		s.managedByJmctl = managed
	}
}

func (s *SelfUpdateService) guardManagedSelfUpdate() error {
	if s != nil && (s.managedByJmctl || IsJmctlManagedDeployment()) {
		return ErrManagedSelfUpdateBlocked
	}
	return nil
}
