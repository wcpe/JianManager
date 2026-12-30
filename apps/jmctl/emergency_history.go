package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"strings"
)

// Windows 的 wrapper 可能跨越多次 Worker 升级或回退。保留切换时核验过的
// 版本与摘要，不能仅凭同一版本目录里存在 worker.exe 就认定其归属。
func (m *jmctlManifest) retainWorkerImage(c jmctlManifestComponent) error {
	if runtime.GOOS != "windows" || c.Role != "worker" {
		return nil
	}
	key := workerImageKey(c.NodeName, c.Version)
	if key == "" || !strings.EqualFold(filepath.ToSlash(c.ProgramPath), key) || len(c.SHA256) != 64 || !isLowerHex(c.SHA256) {
		return fmt.Errorf("节点 %s 的历史程序记录无效", c.NodeName)
	}
	if prev, ok := m.RetainedWorkerImages[key]; ok {
		if prev != c.SHA256 {
			return fmt.Errorf("节点 %s 的同版程序摘要冲突", c.NodeName)
		}
		return nil
	}
	images := maps.Clone(m.RetainedWorkerImages)
	if images == nil {
		images = make(map[string]string)
	}
	images[key] = c.SHA256
	m.RetainedWorkerImages = images
	return nil
}

func workerImageKey(worker, version string) string {
	if !validWorkerName(worker) || !validInstallVersion(version) {
		return ""
	}
	return "workers/" + worker + "/versions/" + strings.ToLower(version) + "/worker.exe"
}
