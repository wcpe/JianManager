package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInstallPrivateDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "etc")
	if err := makeInstallPrivateDir(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() || isInstallLink(info) || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("私有目录属性错误: %s", info.Mode())
	}
	if err := makeInstallPrivateDir(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("未拒绝已有目录: %v", err)
	}
}
