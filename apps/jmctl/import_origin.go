package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 旧身份里的显示名可以包含大写、空格及中文，不能将其直接用于本地服务名。
func localImportedName(original string) string {
	name := strings.ToLower(original)
	if !validWorkerName(name) {
		return "default"
	}
	return name
}

// 导入并不销毁旧部署。在新服务启动或启用自启前重新核实旧服务是否被重新启用。
func checkImportedOrigin(root string, m *jmctlManifest) error {
	if m == nil || m.ImportedFrom == "" {
		return nil
	}
	old := m.ImportedFrom
	if !filepath.IsAbs(old) || pathWithinJmctlRoot(root, old) || pathWithinJmctlRoot(old, root) {
		return fmt.Errorf("%w: 旧部署路径归属异常", errRefused)
	}
	if err := rejectInstallLinks(old); err != nil {
		return err
	}
	info, err := os.Stat(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: 无法核实旧部署位置", errRefused)
	}
	if err := checkLegacyOffline(old); err != nil {
		return fmt.Errorf("%w: 请先停用原部署，避免重复启动同一身份: %v", errRefused, err)
	}
	return nil
}
