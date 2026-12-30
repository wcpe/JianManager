package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestSCMPathTrust(t *testing.T) {
	// 模拟安装者、提权操作者及另一普通用户，测试只在内存中解析权限。
	admin, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	require.NoError(t, err)
	other, err := windows.CreateWellKnownSid(windows.WinNetworkServiceSid)
	require.NoError(t, err)
	trust := scmPathTrust{admin: admin}
	for _, tc := range []struct {
		sddl     string
		ancestor bool
		allowed  bool
	}{
		{"O:BAD:P(A;;FA;;;SY)(A;;FR;;;BU)", false, true},
		{"O:SYD:P(A;;FA;;;BA)(A;OICIIO;GA;;;CO)", false, true},
		{"O:" + admin.String() + "D:P(A;;FA;;;" + admin.String() + ")", false, true},
		{"O:" + other.String() + "D:P(A;;FA;;;SY)", false, false},
		{"O:BAD:P(A;;FW;;;" + other.String() + ")", false, false},
		{"O:SYD:P(A;;FA;;;WD)", false, false},
		{"O:BAD:P(A;;WD;;;BU)", false, false},
		{"O:BAD:P(A;OICIIO;GW;;;BU)", false, false},
		{"O:BAD:P(A;;0x4;;;BU)", false, false},
		{"O:BAD:P(A;;0x4;;;BU)", true, true},
		{"O:BAD:P(A;;0x40;;;BU)", true, false},
		{"O:BAD:P(A;;SD;;;BU)", true, false},
		{"O:BAD:P(A;;WO;;;BU)", true, false},
		{"O:BAD:NO_ACCESS_CONTROL", false, false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		require.NoError(t, err, tc.sddl)
		require.Equal(t, tc.allowed, trust.rejection(sd, tc.ancestor) == "", tc.sddl)
	}
}

func TestSCMPathRejectionCodes(t *testing.T) {
	installer, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	require.NoError(t, err)
	trust := scmPathTrust{installer: installer}
	require.Equal(t, "acl-descriptor", trust.rejection(nil, true))
	for sddl, code := range map[string]string{
		"O:BUD:P(A;;FA;;;SY)":     "acl-owner",
		"O:BAD:NO_ACCESS_CONTROL": "acl-dacl",
		"O:BAD:P(A;;0x40;;;BU)":   "acl-writer-0x00000040",
		"O:BAD:P(A;;FW;;;WD)":     "acl-writer-0x00120116",
	} {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		require.NoError(t, err)
		require.Equal(t, code, trust.rejection(sd, false))
	}
}

func TestSCMPathTrustRejectsUntrustedOperator(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;FA;;;" + user.User.Sid.String() + ")")
	require.NoError(t, err)
	if !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		require.NotEmpty(t, scmPathTrust{}.rejection(sd, false))
	}
}

func TestSCMPathTrustChecksRealObjects(t *testing.T) {
	f := mockService(t, "windows")
	p := f.plan
	etc := filepath.Join(p.WorkingDirectory, "data", "etc")
	require.NoError(t, os.MkdirAll(etc, 0700))
	// 真实临时目录可能带有共享写权限。用独立的权限判定函数逐项模拟可信目录和漂移。
	if err := validateServicePaths(p); err != nil {
		require.ErrorIs(t, err, ErrServicePermission)
	}
	allow := func(string, bool) string { return "" }
	require.NoError(t, checkSCMPaths(p, false, allow))
	for _, deny := range []string{filepath.Dir(p.InstallRoot), p.InstallRoot, p.WorkingDirectory,
		filepath.Dir(p.ProgramPath), p.ProgramPath, p.Arguments[0], jmctlManifestPath(p.InstallRoot), etc} {
		block := func(path string, ancestor bool) string {
			require.Equal(t, !pathWithinJmctlRoot(p.InstallRoot, path), ancestor)
			if path == deny {
				return "acl-owner"
			}
			return ""
		}
		err := checkSCMPaths(p, false, block)
		require.ErrorIs(t, err, ErrServicePermission, deny)
		require.ErrorContains(t, err, "[acl-owner] Windows 系统服务路径的所有者或写权限不可信，请由管理员在受保护目录安装: "+deny)
		require.ErrorIs(t, checkSCMPaths(p, true, block), ErrServicePermission, deny)
	}
	require.NoError(t, os.Remove(p.ProgramPath))
	require.ErrorIs(t, checkSCMPaths(p, false, allow), os.ErrNotExist)
	require.NoError(t, checkSCMPaths(p, true, allow))
	require.NoError(t, os.Remove(p.Arguments[0]))
	require.ErrorIs(t, checkSCMPaths(p, true, allow), os.ErrNotExist)
}
