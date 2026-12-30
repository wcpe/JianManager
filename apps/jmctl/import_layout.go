package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const legacyMarker = ".jmctl-imported"

// 只接受明确的工作目录与本机程序组合。不执行旧二进制、脚本或环境文件。
func findLegacyPart(root, role string, pending *pendingImport) (*legacyPart, error) {
	dirs := []string{root}
	names := []string{role, role + "-" + runtime.GOOS + "-" + runtime.GOARCH}
	if role == "worker" {
		names = append(names, "jianmanager-worker")
		dirs = append(dirs, filepath.Join(root, "worker"), filepath.Join(root, "jianmanager-worker"), filepath.Join(root, "jianmanager"))
		parent := filepath.Join(root, "workers")
		if err := rejectInstallLinks(parent); err != nil {
			return nil, err
		}
		children, err := os.ReadDir(parent)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, child := range children {
			if child.IsDir() {
				dirs = append(dirs, filepath.Join(parent, child.Name()))
			}
		}
	} else {
		names = append(names, "jianmanager-cp", "control-plane-lite-"+runtime.GOOS+"-"+runtime.GOARCH)
		dirs = append(dirs, filepath.Join(root, "cp"), filepath.Join(root, "control-plane"), filepath.Join(root, "jianmanager-cp"))
	}
	var found *legacyPart
	for _, work := range dirs {
		st, err := os.Lstat(work)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || isInstallLink(st) {
			return nil, errors.New("旧工作目录无法安全识别")
		}
		if !st.IsDir() {
			continue
		} // Linux 下 worker 也可能是根目录中的普通文件。
		var config string
		for _, sub := range []string{"", "configs", "etc"} {
			for _, ext := range []string{".yml", ".yaml"} {
				candidate := filepath.Join(work, sub, role+ext)
				if err := rejectInstallLinks(candidate); err != nil {
					return nil, err
				}
				if _, err := os.Lstat(candidate); err == nil {
					if config != "" {
						return nil, fmt.Errorf("%s 配置不唯一，请先核对工作目录", role)
					}
					config = candidate
				} else if !errors.Is(err, os.ErrNotExist) {
					return nil, err
				}
			}
		}
		if config == "" {
			if role == "worker" {
				continue
			}
			if !fileExists(filepath.Join(work, "data", "jianmanager.db")) {
				// 旧面板可以只用 service.env 指定 SQLite，无须存在 YAML 或默认主库。
				env, err := legacyEnvironment(filepath.Join(work, "service.env"))
				if err != nil {
					return nil, err
				}
				if env["JIANMANAGER_DATABASE_DSN"] == "" {
					continue
				}
			}
		}
		if found != nil {
			return nil, fmt.Errorf("识别到多个 %s，请逐个指定旧目录", role)
		}
		for _, name := range []string{jmctlManifestFile, legacyMarker} {
			if name == legacyMarker && pending != nil {
				if _, err := pending.checkMarker(work); err != nil {
					return nil, err
				}
				continue
			}
			if _, err := os.Lstat(filepath.Join(work, name)); !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%s 已登记或存在未结束的导入。请核对 %s 后在新目录按组件 apply 续办", work, name)
			}
		}
		c := &legacyPart{Role: role, Config: config, work: work, assets: map[string]string{}}
		paths := []string{work, filepath.Join(work, "bin")}
		current := filepath.Join(work, "current")
		if info, err := os.Lstat(current); err == nil {
			if isInstallLink(info) {
				target, err := os.Readlink(current)
				dir := filepath.Join(work, target)
				if err != nil || filepath.IsAbs(target) || !filepath.IsLocal(target) || !sameJmctlPath(filepath.Dir(dir), filepath.Join(work, "versions")) {
					return nil, errors.New("current 必须指向本目录 versions 下的单个版本")
				}
				c.current = dir
				paths = []string{dir}
			} else if info.IsDir() {
				paths = append(paths, current)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, dir := range paths {
			for _, name := range names {
				path := filepath.Join(dir, installBinaryName(name))
				if err := rejectInstallLinks(path); err != nil {
					return nil, err
				}
				info, err := os.Lstat(path)
				if errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
					continue
				}
				if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || c.Program != "" {
					return nil, fmt.Errorf("旧 %s 程序冲突或不可读", role)
				}
				c.Program = path
			}
		}
		if c.Program == "" {
			return nil, fmt.Errorf("缺少旧 %s 本机程序，无法确认工作目录", role)
		}
		c.SHA256, _, err = sha256File(c.Program)
		if err != nil {
			return nil, err
		}
		if c.current != "" {
			manifest, err := legacyEnvironment(filepath.Join(c.current, "manifest.env"))
			if err != nil || manifest["sha256"] != c.SHA256 || !validInstallVersion(manifest["version"]) {
				return nil, errors.New("旧 current 版本或程序摘要校验失败")
			}
			c.Version = manifest["version"]
		}
		found = c
	}
	return found, nil
}

func legacyRead(path string) ([]byte, error) {
	if err := rejectInstallLinks(path); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil, errors.New("旧配置或凭据不是普通文件或过大")
	}
	return os.ReadFile(path)
}

func legacyEnvironment(path string) (map[string]string, error) {
	out := map[string]string{}
	data, err := legacyRead(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if _, duplicate := out[key]; !ok || duplicate {
			return nil, errors.New("旧环境文件格式无效或包含重复项")
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		out[key] = value
	}
	return out, nil
}

// 旧路径按原工作目录解释，禁止把其他部署或任意外部文件带进新服务。
func (c *legacyPart) path(root, value string) (string, error) {
	if !filepath.IsAbs(value) {
		value = filepath.Join(c.work, value)
	}
	value = filepath.Clean(value)
	if !pathWithinJmctlRoot(root, value) || sameJmctlPath(value, root) || strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("旧数据或依赖位于指定目录之外，请核对工作目录")
	}
	if err := rejectInstallLinks(value); err != nil {
		return "", err
	}
	return value, nil
}
