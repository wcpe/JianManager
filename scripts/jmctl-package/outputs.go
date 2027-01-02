package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func binaryNames() []string {
	var names []string
	for _, platform := range []string{"linux", "windows"} {
		for _, role := range []string{"control-plane", "worker"} {
			names = append(names, role+"-"+platform+"-amd64"+executableSuffix(platform))
		}
	}
	return names
}

// Keep unrelated files, portable releases and all service state out of clean.
func generatedPaths() []string {
	paths := []string{"apps/control-plane-web/dist", "apps/ui-museum/dist"}
	for _, name := range binaryNames() {
		paths = append(paths, filepath.Join("dist", name))
	}
	for _, role := range []string{"worker", "control-plane", "jmctl", "jm", "jmagent"} {
		paths = append(paths, filepath.Join("bin", role+".exe"))
	}
	return paths
}

func checkOutputPath(path string) error {
	for p := path; p != "." && p != filepath.Dir(p); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || p != path && !info.IsDir() {
			return errors.New("构建输出路径存在链接或非目录，已停止")
		}
	}
	return nil
}

func collectGenerated(paths []string) (string, error) {
	if err := checkOutputPath(".tmp"); err != nil {
		return "", err
	}
	var existing []string
	for _, path := range paths {
		if !filepath.IsLocal(path) {
			return "", errors.New("无效的构建路径")
		}
		if err := checkOutputPath(path); err != nil {
			return "", err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if filepath.Base(path) == "dist" && info.IsDir() {
			for _, name := range []string{"install.json", "data", ".git"} {
				if _, err := os.Lstat(filepath.Join(path, name)); !errors.Is(err, os.ErrNotExist) {
					return "", errors.New("输出目录可能包含部署数据，拒绝清理")
				}
			}
		} else if !info.Mode().IsRegular() {
			return "", errors.New("目标类型与构建产物不符")
		}
		existing = append(existing, path)
	}
	if len(existing) == 0 {
		return "", nil
	}
	if e := os.MkdirAll(".tmp", 0700); e != nil {
		return "", e
	}
	dst, e := os.MkdirTemp(".tmp", "clean-")
	if e != nil {
		return "", e
	}
	for _, path := range existing {
		target := filepath.Join(dst, path)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return dst, err
		}
		if err := os.Rename(path, target); err != nil {
			return dst, err
		}
	}
	return dst, nil
}
func cleanGenerated() error {
	path, err := collectGenerated(generatedPaths())
	if path != "" {
		fmt.Println("已回收构建产物至", path)
	} else if err == nil {
		fmt.Println("没有待清理的构建产物")
	}
	return err
}
func publishBinaries(root, bin string) error {
	names := binaryNames()
	var outputs []string
	for _, name := range names {
		outputs = append(outputs, filepath.Join("dist", name))
	}
	last, err := collectGenerated(outputs)
	if err != nil {
		return err
	}
	if last != "" {
		fmt.Println("上一次的独立程序保留在", last)
	}
	for _, name := range names {
		if err := os.Rename(filepath.Join(bin, name), filepath.Join(root, name)); err != nil {
			return err
		}
	}
	fmt.Println("4/4 已生成 dist 中的 Linux 和 Windows 控制面与 Worker")
	return nil
}
