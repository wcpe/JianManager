package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// 清单和校验值可能一起被替换。执行面板程序前按系统身份检查从安装根到各文件的整条路径。
func verifyPanelPermission(t componentTarget) error {
	if t.Manifest == nil || (t.Component.ServiceScope != "" && t.Component.ServiceScope != t.Manifest.ServiceScope) ||
		(t.Component.ServiceScope == "" && t.Manifest.ServiceScope != "system") {
		return ErrServiceNotManaged
	}
	if err := checkPanelOperator(t.Manifest.ServiceScope); err != nil {
		return err
	}
	return checkPanelPaths(t)
}

func checkPanelPaths(t componentTarget) error {
	checked := make(map[string]bool)
	for _, rel := range []string{jmctlManifestFile, t.Component.ProgramPath, t.Component.ConfigPath, t.Component.DataPath} {
		leaf, err := jmctlSafePath(t.Root, rel)
		if err != nil {
			return ErrServiceNotManaged
		}
		for path := leaf; !checked[path]; path = filepath.Dir(path) {
			info, err := os.Lstat(path)
			data := path == leaf && rel == t.Component.DataPath
			if err != nil || isInstallLink(info) || (data || path != leaf) != info.IsDir() ||
				(!info.IsDir() && !info.Mode().IsRegular()) || !panelPathAllowed(path, info, data) {
				return fmt.Errorf("%w: 请核对面板文件所有者、写入权限与数据目录访问权限 %s", ErrServicePermission, path)
			}
			checked[path] = true
			if sameJmctlPath(path, t.Root) {
				break
			}
		}
	}
	return nil
}
