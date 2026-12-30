package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

type installReparseInfo struct{ os.FileInfo }

func (installReparseInfo) Sys() any {
	return &syscall.Win32FileAttributeData{FileAttributes: windows.FILE_ATTRIBUTE_REPARSE_POINT}
}

func TestInstallLinkRejectsReparsePoint(t *testing.T) {
	info, err := os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !isInstallLink(installReparseInfo{info}) {
		t.Fatal("未拒绝不带符号链接标志的重解析点")
	}
}

func TestInstallPrivateDirInheritedACL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "etc")
	if err := makeInstallPrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample")
	if err := os.WriteFile(path, []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{dir, path} {
		sd, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, err := sd.DACL()
		if err != nil || acl == nil {
			t.Fatalf("访问控制列表不可读: %v", err)
		}
		expected := map[string]bool{"S-1-5-18": true, "S-1-5-32-544": true, user.User.Sid.String(): true}
		for i := uint32(0); i < uint32(acl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, i, &ace); err != nil {
				t.Fatal(err)
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
			if _, ok := expected[sid]; !ok || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
				t.Fatal("私有目录或子文件包含额外授权")
			}
			expected[sid] = false
		}
		for _, missing := range expected {
			if missing {
				t.Fatal("私有目录或子文件缺少授权")
			}
		}
	}
}
