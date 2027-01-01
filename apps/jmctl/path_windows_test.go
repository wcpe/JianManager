//go:build windows

package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestAppendUserPathIsIdempotentAfterNormalization(t *testing.T) {
	root := filepath.Join(t.TempDir(), "JianManager")
	normalized, err := normalizeUserPathEntry(root)
	if err != nil {
		t.Fatal(err)
	}
	current := `C:\Windows\System32;` + strings.ToUpper(normalized) + `\.\;C:\Tools`

	got, changed := appendUserPath(current, normalized)
	if changed {
		t.Fatal("已有等价路径时不应再次写入")
	}
	if got != current {
		t.Fatalf("已有 PATH 被改写: got %q, want %q", got, current)
	}
}

func TestNormalizeUserPathEntryRejectsPathSeparators(t *testing.T) {
	for _, root := range []string{"C:\\JianManager;evil", "C:\\JianManager:evil"} {
		if _, err := normalizeUserPathEntry(root); err == nil {
			t.Fatalf("PATH separator path unexpectedly accepted: %q", root)
		}
	}
}

func TestWindowsPathLockRejectsConcurrentWriterAndAllowsRetry(t *testing.T) {
	local := filepath.Join(t.TempDir(), "Local AppData")
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", t.TempDir())
	original := filepath.Join(local, "standalone")
	key, restore := newTestUserEnvironmentKey(t, original)
	defer restore()
	lock := filepath.Join(local, "JianManager", ".jianmanager.path.lock")
	if err := os.MkdirAll(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(t.TempDir(), "managed")
	if err := persistInstallRootOnUserPath(managed); !errors.Is(err, os.ErrExist) {
		t.Fatalf("独立安装器持锁时应拒绝写入，实际为 %v", err)
	}
	if value, _, err := key.GetStringValue(userPathValueName); err != nil || value != original {
		t.Fatalf("冲突后原 PATH 发生变化: %q %v", value, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatalf("竞争者删除了持有方的锁: %v", err)
	}
	if err := persistInstallRootOnUserPath(managed); err != nil {
		t.Fatal(err)
	}
	if value, _, err := key.GetStringValue(userPathValueName); err != nil || value != managed+";"+original {
		t.Fatalf("重试后应保留两个入口: %q %v", value, err)
	}
	if _, err := os.Lstat(lock); !os.IsNotExist(err) {
		t.Fatalf("重试成功后锁未释放: %v", err)
	}
}

func TestWindowsPathLockCoversRegistryAccessAndError(t *testing.T) {
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("APPDATA", t.TempDir())
	_, restore := newTestUserEnvironmentKey(t, "")
	defer restore()
	lock := filepath.Join(local, "JianManager", ".jianmanager.path.lock")
	open := openUserEnvironmentKey
	failure := errors.New("injected registry failure")
	openUserEnvironmentKey = func(uint32) (registry.Key, error) {
		// 在写入进程打开注册表时让第二个写入者竞争同一目录，避免依赖调度时间。
		if err := os.Mkdir(lock, 0o700); !os.IsExist(err) {
			t.Fatalf("打开注册表时锁未被占用: %v", err)
		}
		return 0, failure
	}
	root := filepath.Join(local, "managed")
	if err := persistInstallRootOnUserPath(root); !errors.Is(err, failure) {
		t.Fatalf("未保留注册表错误: %v", err)
	}
	openUserEnvironmentKey = open
	if err := persistInstallRootOnUserPath(root); err != nil {
		t.Fatalf("出错后未能重新获得锁: %v", err)
	}
}

func TestWindowsPathLockRequiresLocalAppData(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	key, restore := newTestUserEnvironmentKey(t, "")
	defer restore()
	for _, value := range []string{"", "relative"} {
		t.Setenv("LOCALAPPDATA", value)
		if err := persistInstallRootOnUserPath(t.TempDir()); err == nil || !strings.Contains(err.Error(), "LOCALAPPDATA") {
			t.Fatalf("LOCALAPPDATA=%q: %v", value, err)
		}
		if _, _, err := key.GetStringValue(userPathValueName); !errors.Is(err, registry.ErrNotExist) {
			t.Fatalf("用户目录无效时不应写入 PATH: %v", err)
		}
	}
}

func TestPersistInstallRootOnUserPathAppendsAndBroadcasts(t *testing.T) {
	key, restore := newTestUserEnvironmentKey(t, `C:\Windows\System32`)
	defer restore()

	root := filepath.Join(t.TempDir(), "JianManager")
	normalized, err := normalizeUserPathEntry(root)
	if err != nil {
		t.Fatal(err)
	}
	broadcasts := 0
	oldNotify := notifyUserEnvironmentChange
	notifyUserEnvironmentChange = func() { broadcasts++ }
	defer func() { notifyUserEnvironmentChange = oldNotify }()

	if err := persistInstallRootOnUserPath(root); err != nil {
		t.Fatal(err)
	}
	got, _, err := key.GetStringValue(userPathValueName)
	if err != nil {
		t.Fatal(err)
	}
	if got != normalized+`;C:\Windows\System32` {
		t.Fatalf("PATH = %q, want %q", got, normalized+`;C:\Windows\System32`)
	}
	if broadcasts != 1 {
		t.Fatalf("广播次数 = %d, want 1", broadcasts)
	}

	if err := persistInstallRootOnUserPath(root); err != nil {
		t.Fatal(err)
	}
	got, _, err = key.GetStringValue(userPathValueName)
	if err != nil {
		t.Fatal(err)
	}
	if got != normalized+`;C:\Windows\System32` || broadcasts != 1 {
		t.Fatalf("幂等写入失败: PATH=%q broadcasts=%d", got, broadcasts)
	}
}

func TestPersistInstallRootOnUserPathCreatesMissingPathValue(t *testing.T) {
	key, restore := newTestUserEnvironmentKey(t, "")
	defer restore()

	root := filepath.Join(t.TempDir(), "JianManager")
	if err := persistInstallRootOnUserPath(root); err != nil {
		t.Fatal(err)
	}
	got, typ, err := key.GetStringValue(userPathValueName)
	if err != nil {
		t.Fatal(err)
	}
	if got == "" || typ != registry.SZ {
		t.Fatalf("新 PATH 值 = %q, 类型 = %d", got, typ)
	}
}

func TestPersistInstallRootOnUserPathReturnsStableError(t *testing.T) {
	oldOpen, oldCreate := openUserEnvironmentKey, createUserEnvironmentKey
	openUserEnvironmentKey = func(uint32) (registry.Key, error) {
		return 0, errors.New("injected registry failure")
	}
	createUserEnvironmentKey = func(uint32) (registry.Key, error) {
		return 0, errors.New("injected registry failure")
	}
	defer func() {
		openUserEnvironmentKey, createUserEnvironmentKey = oldOpen, oldCreate
	}()

	err := persistInstallRootOnUserPath(filepath.Join(t.TempDir(), "JianManager"))
	if err == nil || !strings.HasPrefix(err.Error(), userPathErrorPrefix+": ") {
		t.Fatalf("错误不稳定: %v", err)
	}
}

func newTestUserEnvironmentKey(t *testing.T, initial string) (registry.Key, func()) {
	t.Helper()
	path := `Software\JianManager\Tests\` + rand.Text()
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Skipf("当前用户注册表不可写: %v", err)
	}
	if initial != "" {
		if err := key.SetStringValue(userPathValueName, initial); err != nil {
			_ = key.Close()
			_ = registry.DeleteKey(registry.CURRENT_USER, path)
			t.Fatal(err)
		}
	}
	oldNotify := notifyUserEnvironmentChange
	notifyUserEnvironmentChange = func() {}
	oldOpen, oldCreate := openUserEnvironmentKey, createUserEnvironmentKey
	openUserEnvironmentKey = func(access uint32) (registry.Key, error) {
		return registry.OpenKey(registry.CURRENT_USER, path, access)
	}
	createUserEnvironmentKey = func(access uint32) (registry.Key, error) {
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, access)
		return key, err
	}
	restore := func() {
		notifyUserEnvironmentChange = oldNotify
		openUserEnvironmentKey, createUserEnvironmentKey = oldOpen, oldCreate
		_ = key.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, path)
	}
	return key, restore
}
