package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

// LocalSystem 会在重启后自行加载已登记的文件。先从卷根逐级核验，再核对所有实际启动输入。
func validateServicePathPolicy(plan ServiceRegistrationPlan, policy servicePathPolicy) error {
	if plan.Platform != "windows" {
		return nil
	}
	return checkSCMPathsWithPolicy(plan, policy, managedsvc.WindowsPathRejection())
}

func checkSCMPathsWithPolicy(plan ServiceRegistrationPlan, policy servicePathPolicy, rejection func(string, bool) string) error {
	root := plan.InstallRoot
	if !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 || len(plan.Arguments) != 1 {
		return ErrServiceNotManaged
	}
	checked := map[string]bool{}
	var inspect func(string, os.FileMode, bool) error
	inspect = func(path string, kind os.FileMode, optional bool) error {
		if checked[path] && kind == os.ModeDir {
			return nil
		}
		if parent := filepath.Dir(path); parent != path {
			if err := inspect(parent, os.ModeDir, optional); err != nil {
				return err
			}
		}
		info, err := os.Lstat(path)
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if isInstallLink(info) || info.Mode().Type() != kind {
			return fmt.Errorf("%w: 服务路径类型异常或包含链接: %s", ErrServicePermission, path)
		}
		if reason := rejection(path, !pathWithinJmctlRoot(root, path)); reason != "" {
			return fmt.Errorf("%w: [%s] Windows 系统服务路径的所有者或写权限不可信，请由管理员在受保护目录安装: %s", ErrServicePermission, reason, path)
		}
		if kind == os.ModeDir {
			checked[path] = true
		}
		return nil
	}
	if err := inspect(root, os.ModeDir, false); err != nil {
		return err
	}
	check := func(path string, kind os.FileMode, optional bool) error {
		if !filepath.IsAbs(path) || !pathWithinJmctlRoot(root, path) {
			return ErrServiceNotManaged
		}
		return inspect(path, kind, optional)
	}
	return policy.checkFiles(plan, check)
}
