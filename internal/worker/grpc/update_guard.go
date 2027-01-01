package grpc

import (
	"errors"
	"os"
	"strings"
)

// ErrManagedUpdateBlocked marks the V1 jmctl policy boundary for Worker self-update.
var ErrManagedUpdateBlocked = errors.New("jmctl 受管部署第一版暂不支持在线升级或回滚")

var ErrContainerUpdateBlocked = errors.New("容器内不能直接替换二进制，请通过 Compose 拉取或重建镜像")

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
	if isContainerRuntime() {
		return ErrContainerUpdateBlocked
	}
	if s != nil && (s.managedByJmctl || isJmctlManagedDeployment()) {
		return ErrManagedUpdateBlocked
	}
	return nil
}

func isContainerRuntime() bool {
	for _, key := range []string{"JIANMANAGER_CONTAINER_MODE", "JIANMANAGER_CLI_SOURCE"} {
		value := strings.TrimSpace(os.Getenv(key))
		if strings.EqualFold(value, "1") || strings.EqualFold(value, "true") ||
			strings.EqualFold(value, "yes") || strings.EqualFold(value, "container") {
			return true
		}
	}
	return false
}
