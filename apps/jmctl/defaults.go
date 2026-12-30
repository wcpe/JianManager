package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// 默认路径不依赖下载器所在目录、当前工作目录或服务管理器的工作目录。
func defaultInstallRoot() (string, error) {
	home, _ := os.UserHomeDir()
	return userInstallRoot(runtime.GOOS, home, os.Getenv("LOCALAPPDATA"), os.Getenv("XDG_DATA_HOME"))
}

func userInstallRoot(platform, home, local, data string) (string, error) {
	if platform == "windows" {
		if filepath.IsAbs(local) {
			return filepath.Join(local, "JianManager"), nil
		}
		if filepath.IsAbs(home) {
			return filepath.Join(home, "AppData", "Local", "JianManager"), nil
		}
	} else {
		if filepath.IsAbs(data) {
			return filepath.Join(data, "jianmanager"), nil
		}
		if filepath.IsAbs(home) {
			return filepath.Join(home, ".local", "share", "jianmanager"), nil
		}
	}
	return "", fmt.Errorf("%w: 未能取得当前用户数据目录，请用 --dir 指定安装位置", errUsage)
}

func defaultServiceScope() string {
	if runtime.GOOS == "linux" && os.Geteuid() != 0 {
		return "user"
	}
	return "system"
}

// 相对目录保持以调用者为基准，支持常见的用户目录缩写。禁止空值误用当前目录。
func expandInstallRoot(dir string) (string, error) {
	if dir == "" {
		return defaultInstallRoot()
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || runtime.GOOS == "windows" && strings.HasPrefix(dir, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return "", fmt.Errorf("%w: 用户目录不可用", errUsage)
		}
		dir = filepath.Join(home, strings.TrimLeft(dir[1:], "/\\"))
	}
	return filepath.Abs(dir)
}

// 为受管组件添加或恢复文件时，以该目标的版本与来源为准。
func installReference(m *jmctlManifest, o installCLIArgs) (jmctlManifestComponent, bool) {
	if m == nil {
		return jmctlManifestComponent{}, false
	}
	if m.PendingInstall != nil {
		if op := m.LastOperation; op != nil && op.Kind == "install" {
			return jmctlManifestComponent{Version: op.Version, SourceType: op.SourceType}, true
		}
		return jmctlManifestComponent{}, false
	}
	if o.mode == InstallWorker {
		if c, ok := findManifestServiceComponent(m, "worker", o.worker); ok {
			return c, true
		}
	}
	if c, ok := findManifestServiceComponent(m, "control-plane", ""); ok {
		return c, true
	}
	return findManifestServiceComponent(m, "jmctl", "")
}

// 先核对上一次操作再决定是否能下载。既有面板的来源不能替代本次新增节点的来源。
func pendingInstallVersion(m *jmctlManifest, source string, mode InstallMode, worker, version string) (string, error) {
	if m == nil || m.PendingInstall == nil {
		return version, nil
	}
	check := *m
	if err := resetPendingPlan(&check); err != nil {
		return "", err
	}
	op := m.LastOperation
	if !validInstallVersion(op.Version) || op.SourceType != source {
		return "", fmt.Errorf("%w: 安装待办锁定了原制品来源和版本，请使用相同版本的原安装器或 --source 目录", errContinue)
	}
	if mode == "" {
		mode = InstallAll
	}
	if worker == "" && mode == InstallAll {
		worker = "default"
	}
	if in := m.PendingInstall.Input; in != nil && (mode != in.Mode || mode != InstallCP && worker != in.Worker) {
		return "", fmt.Errorf("%w: 安装模式或节点与待办不符，请从菜单续办原安装", errRefused)
	}
	if version != "" && strings.TrimPrefix(version, "v") != strings.TrimPrefix(op.Version, "v") {
		return "", fmt.Errorf("%w: 待办安装版本不匹配", errRefused)
	}
	return op.Version, nil
}
