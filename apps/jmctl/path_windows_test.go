//go:build windows

package main

import (
	"crypto/rand"
	"errors"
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
