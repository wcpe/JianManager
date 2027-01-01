//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	jmctlPathProfileStart = "# >>> JianManager jmctl PATH >>>"
	jmctlPathProfileEnd   = "# <<< JianManager jmctl PATH <<<"
	userPathErrorPrefix   = "更新当前用户 PATH 失败"
)

// persistInstallRootOnUserPath 将安装根加入后续登录 shell 的 PATH，仅管理标记区块。
func persistInstallRootOnUserPath(root string) error {
	absRoot, err := normalizeUserPathEntry(root)
	if err != nil {
		return fmt.Errorf("%s: %w", userPathErrorPrefix, err)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("%s: 取得当前用户目录失败: %w", userPathErrorPrefix, err)
	}
	if home == "" || !filepath.IsAbs(home) {
		return fmt.Errorf("%s: 当前用户目录必须为绝对路径", userPathErrorPrefix)
	}
	home = filepath.Clean(home)
	pathLock := filepath.Join(home, ".jianmanager.path.lock")
	if err := os.Mkdir(pathLock, 0o700); err != nil {
		return fmt.Errorf("%s: 用户 PATH 正在被其他 JianManager 操作修改，请稍后重试: %w", userPathErrorPrefix, err)
	}
	defer os.Remove(pathLock)
	profile := filepath.Join(home, ".profile")

	mode := os.FileMode(0o600)
	content, err := []byte(nil), error(nil)
	profileInfo, statErr := os.Lstat(profile)
	if statErr == nil {
		if profileInfo.Mode()&os.ModeSymlink != 0 || !profileInfo.Mode().IsRegular() {
			return fmt.Errorf("%s: 用户 profile 必须为普通文件", userPathErrorPrefix)
		}
		mode = profileInfo.Mode().Perm()
		content, err = os.ReadFile(profile)
		if err != nil {
			return fmt.Errorf("%s: 读取用户 profile 失败: %w", userPathErrorPrefix, err)
		}
	} else if errors.Is(statErr, os.ErrNotExist) {
		if info, statErr := os.Stat(home); statErr != nil {
			return fmt.Errorf("%s: 读取用户目录失败: %w", userPathErrorPrefix, statErr)
		} else if !info.IsDir() {
			return fmt.Errorf("%s: 用户目录不是目录", userPathErrorPrefix)
		}
	} else {
		return fmt.Errorf("%s: 检查用户 profile 失败: %w", userPathErrorPrefix, statErr)
	}

	eol := "\n"
	if strings.Contains(string(content), "\r\n") {
		eol = "\r\n"
	}
	entry := "export PATH=" + shellSingleQuote(absRoot) + ":$PATH"
	updated, err := rewriteJmctlProfile(string(content), entry, eol)
	if err != nil {
		return fmt.Errorf("%s: 更新用户 profile 失败: %w", userPathErrorPrefix, err)
	}
	if updated == string(content) {
		return nil
	}

	if err := writeProfileAtomically(profile, []byte(updated), mode); err != nil {
		return fmt.Errorf("%s: 写入用户 profile 失败: %w", userPathErrorPrefix, err)
	}
	return nil
}

func normalizeUserPathEntry(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, ":\x00\r\n") {
		return "", errors.New("安装根为空或包含控制字符")
	}
	absolute, err := filepath.Abs(filepath.Clean(value))
	if err != nil {
		return "", fmt.Errorf("规范化安装根: %w", err)
	}
	absolute = filepath.Clean(absolute)
	if absolute == "." || !filepath.IsAbs(absolute) {
		return "", errors.New("安装根不是绝对路径")
	}
	return absolute, nil
}

func shellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func rewriteJmctlProfile(content, entry, eol string) (string, error) {
	lines := strings.SplitAfter(content, "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	var out strings.Builder
	inBlock := false
	replaced := false
	for _, raw := range lines {
		line := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		switch line {
		case jmctlPathProfileStart:
			if inBlock {
				return "", errors.New("profile 管理区块嵌套")
			}
			if replaced {
				inBlock = true
				continue
			}
			replaced = true
			inBlock = true
			out.WriteString(jmctlPathProfileStart)
			out.WriteString(eol)
			out.WriteString(entry)
			out.WriteString(eol)
			out.WriteString(jmctlPathProfileEnd)
			out.WriteString(eol)
		case jmctlPathProfileEnd:
			if !inBlock {
				return "", errors.New("profile 管理区块结束标记缺失开始标记")
			}
			inBlock = false
		default:
			if !inBlock {
				out.WriteString(raw)
			}
		}
	}
	if inBlock {
		return "", errors.New("profile 管理区块缺少结束标记")
	}
	if !replaced {
		if out.Len() > 0 {
			current := out.String()
			if !strings.HasSuffix(current, "\n") {
				out.WriteString(eol)
			}
		}
		out.WriteString(jmctlPathProfileStart)
		out.WriteString(eol)
		out.WriteString(entry)
		out.WriteString(eol)
		out.WriteString(jmctlPathProfileEnd)
		out.WriteString(eol)
	}
	return out.String(), nil
}

func writeProfileAtomically(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".jmctl-profile-")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncRestoreDir(filepath.Dir(path))
}
