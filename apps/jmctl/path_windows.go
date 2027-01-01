//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	userEnvironmentRegistryPath = `Environment`
	userPathValueName           = "Path"
	userPathErrorPrefix         = "更新当前用户 PATH 失败"

	hwndBroadcast    = 0xffff
	wmSettingChange  = 0x001a
	smtoAbortIfHung  = 0x0002
	smtoBlock        = 0x0001
	broadcastTimeout = 1000
)

var (
	openUserEnvironmentKey = func(access uint32) (registry.Key, error) {
		return registry.OpenKey(registry.CURRENT_USER, userEnvironmentRegistryPath, access)
	}
	createUserEnvironmentKey = func(access uint32) (registry.Key, error) {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, userEnvironmentRegistryPath, access)
		return key, err
	}
	notifyUserEnvironmentChange = broadcastUserEnvironmentChange
	sendEnvironmentChange       = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
)

// persistInstallRootOnUserPath 将安装根追加到当前用户的 PATH。
// 这里只写 HKCU，不请求管理员权限，也不修改系统级 PATH。
func persistInstallRootOnUserPath(root string) error {
	normalized, err := normalizeUserPathEntry(root)
	if err != nil {
		return fmt.Errorf("%s: %w", userPathErrorPrefix, err)
	}

	// 与独立 PowerShell 安装器共享本机用户锁。APPDATA 是漫游目录。
	local := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(local) {
		return fmt.Errorf("%s: LOCALAPPDATA 必须是绝对路径", userPathErrorPrefix)
	}
	lockDir := filepath.Join(local, "JianManager")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return fmt.Errorf("%s: 创建用户 PATH 锁目录: %w", userPathErrorPrefix, err)
	}
	pathLock := filepath.Join(lockDir, ".jianmanager.path.lock")
	if err := os.Mkdir(pathLock, 0o700); err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s: 用户 PATH 正在被其他 JianManager 操作修改，请稍后重试: %w", userPathErrorPrefix, err)
		}
		return fmt.Errorf("%s: 无法取得用户 PATH 锁: %w", userPathErrorPrefix, err)
	}
	defer os.Remove(pathLock)

	const access = registry.QUERY_VALUE | registry.SET_VALUE
	key, err := openUserEnvironmentKey(access)
	if errors.Is(err, registry.ErrNotExist) {
		key, err = createUserEnvironmentKey(access)
	}
	if err != nil {
		return fmt.Errorf("%s: 打开 HKCU\\Environment: %w", userPathErrorPrefix, err)
	}
	defer key.Close()

	current, valueType, err := key.GetStringValue(userPathValueName)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("%s: 读取 HKCU\\Environment\\Path: %w", userPathErrorPrefix, err)
	}
	next, changed := appendUserPath(current, normalized)
	if !changed {
		return nil
	}

	if valueType == registry.EXPAND_SZ {
		err = key.SetExpandStringValue(userPathValueName, next)
	} else {
		err = key.SetStringValue(userPathValueName, next)
	}
	if err != nil {
		return fmt.Errorf("%s: 写入 HKCU\\Environment\\Path: %w", userPathErrorPrefix, err)
	}

	// 广播失败不应让已经成功写入的 PATH 变成失败。新进程会在下次登录时读取该值。
	notifyUserEnvironmentChange()
	return nil
}

func normalizeUserPathEntry(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "\x00\r\n") ||
		(len(value) > 2 && strings.ContainsAny(value[2:], ";:")) {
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

func appendUserPath(current, root string) (string, bool) {
	if strings.TrimSpace(current) == "" {
		return root, true
	}
	for _, entry := range strings.Split(current, ";") {
		if equalUserPathEntry(entry, root) {
			return current, false
		}
	}
	return root + ";" + current, true
}

func equalUserPathEntry(entry, root string) bool {
	entry = strings.TrimSpace(entry)
	if len(entry) >= 2 && entry[0] == '"' && entry[len(entry)-1] == '"' {
		entry = strings.TrimSpace(entry[1 : len(entry)-1])
	}
	if expanded, err := registry.ExpandString(entry); err == nil {
		entry = expanded
	}
	entry, err := normalizeUserPathEntry(entry)
	if err != nil {
		return false
	}
	return strings.EqualFold(entry, root)
}

func broadcastUserEnvironmentChange() {
	environment, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	_, _, _ = sendEnvironmentChange.Call(
		uintptr(hwndBroadcast),
		uintptr(wmSettingChange),
		0,
		uintptr(unsafe.Pointer(environment)),
		uintptr(smtoAbortIfHung|smtoBlock),
		uintptr(broadcastTimeout),
		0,
	)
}
