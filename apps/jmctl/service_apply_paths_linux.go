package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

// 系统管理器以 root 运行程序，即使调用者仅持有服务操作授权。root 的用户管理器同样如此。
func validateServicePathPolicy(plan ServiceRegistrationPlan, policy servicePathPolicy) error {
	if plan.Platform != "linux" || (plan.ServiceScope == "user" && os.Geteuid() != 0) {
		return nil
	}
	if !filepath.IsAbs(plan.InstallRoot) || len(plan.Arguments) != 1 {
		return ErrServiceNotManaged
	}
	// 先从 / 检查到安装根，再核对配置、程序、数据根与服务定义。首次注册可能尚未写出 unit。
	root := plan.InstallRoot
	if err := checkRootServicePath(root, root, os.ModeDir, false); err != nil {
		return err
	}
	if err := checkRootServicePath(root, plan.unitPath(), 0, true); err != nil {
		return err
	}
	return policy.checkFiles(plan, func(path string, mode os.FileMode, optional bool) error {
		return checkRootServicePath(root, path, mode, optional)
	})
}

func checkRootServicePath(root, path string, kind os.FileMode, optional bool) error {
	if !filepath.IsAbs(path) || !pathWithinJmctlRoot(root, path) {
		return ErrServiceNotManaged
	}
	var inspect func(string) error
	inspect = func(current string) error {
		if parent := filepath.Dir(current); parent != current && (path == root || current != root) {
			if err := inspect(parent); err != nil {
				return err
			}
		}
		info, err := os.Lstat(current)
		if optional && current != root && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		want := os.ModeDir
		if current == path {
			want = kind
		}
		if info.Mode().Type() != want || !managedsvc.TrustedRootPath(info, path == root && current != root) {
			return fmt.Errorf("%w: 高权限服务路径须由 root 所有，禁止链接及组或其他用户写入: %s", ErrServicePermission, current)
		}
		return nil
	}
	return inspect(path)
}
