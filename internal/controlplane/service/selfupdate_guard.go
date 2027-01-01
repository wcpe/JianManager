package service

import (
	"errors"
	"os"
	"strings"
)

// ErrManagedSelfUpdateBlocked marks the V1 jmctl policy boundary.
var ErrManagedSelfUpdateBlocked = errors.New("jmctl 受管部署第一版暂不支持在线升级或回滚")

// ErrContainerSelfUpdateBlocked prevents replacing files inside an immutable image.
var ErrContainerSelfUpdateBlocked = errors.New("容器内不能直接替换二进制，请通过 Compose 拉取或重建镜像")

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
	if IsContainerRuntime() {
		return ErrContainerSelfUpdateBlocked
	}
	if s != nil && (s.managedByJmctl || IsJmctlManagedDeployment()) {
		return ErrManagedSelfUpdateBlocked
	}
	return nil
}

// IsContainerRuntime reports the explicit runtime marker used by image entrypoints.
// It deliberately ignores generic container detection so a host service keeps its
// existing upgrade semantics.
func IsContainerRuntime() bool {
	for _, key := range []string{"JIANMANAGER_CONTAINER_MODE", "JIANMANAGER_CLI_SOURCE"} {
		value := strings.TrimSpace(os.Getenv(key))
		if strings.EqualFold(value, "1") || strings.EqualFold(value, "true") ||
			strings.EqualFold(value, "yes") || strings.EqualFold(value, "container") {
			return true
		}
	}
	return false
}
