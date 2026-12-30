package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// 系统管理器以 root 运行程序，即使调用者仅持有服务操作授权。root 的用户管理器同样如此。
func validateServicePathPolicy(plan ServiceRegistrationPlan, repair bool) error {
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
	for _, file := range []string{jmctlManifestPath(root), plan.Arguments[0]} {
		if err := checkRootServicePath(root, file, 0, false); err != nil {
			return err
		}
	}
	if err := checkRootServicePath(root, plan.ProgramPath, 0, false); err != nil {
		if !repair || !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := checkRootServicePath(root, filepath.Dir(plan.ProgramPath), os.ModeDir, false); err != nil {
			return err
		}
	}
	for _, file := range []string{plan.unitPath(), filepath.Join(root, "services", plan.ServiceName+".json")} {
		if err := checkRootServicePath(root, file, 0, true); err != nil {
			return err
		}
	}
	if plan.Role == "worker" {
		for _, file := range []string{
			filepath.Join(filepath.Dir(plan.ProgramPath), "bin", "jmctl"),
			filepath.Join(plan.WorkingDirectory, "bin", "mcbot"),
		} {
			if err := checkRootServicePath(root, file, 0, true); err != nil {
				return err
			}
		}
	}
	for _, env := range plan.Environment {
		if dir, ok := strings.CutPrefix(env, "JIANMANAGER_DATA_DIR="); ok {
			return checkRootServicePath(root, filepath.Join(dir, "etc"), os.ModeDir, false)
		}
	}
	return ErrServiceNotManaged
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
		st, ok := info.Sys().(*syscall.Stat_t)
		// 安装根的上级允许 /tmp 这类 sticky 目录，下一层必须已经存在且由 root 所有。
		sticky := path == root && current != root && info.Mode()&os.ModeSticky != 0
		want := os.ModeDir
		if current == path {
			want = kind
		}
		if !ok || st.Uid != 0 || (info.Mode().Perm()&0o022 != 0 && !sticky) || info.Mode().Type() != want {
			return fmt.Errorf("%w: 高权限服务路径须由 root 所有，禁止链接及组或其他用户写入: %s", ErrServicePermission, current)
		}
		return nil
	}
	return inspect(path)
}
