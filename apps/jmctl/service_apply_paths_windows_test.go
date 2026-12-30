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
		require.Equal(t, tc.allowed, trust.allows(sd, tc.ancestor), tc.sddl)
	}
}

func TestSCMPathTrustRejectsUntrustedOperator(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;FA;;;" + user.User.Sid.String() + ")")
	require.NoError(t, err)
	if !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		require.False(t, scmPathTrust{}.allows(sd, false))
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
	allow := func(string, bool) bool { return true }
	require.NoError(t, checkSCMPaths(p, false, allow))
	for _, deny := range []string{filepath.Dir(p.InstallRoot), p.InstallRoot, p.WorkingDirectory,
		filepath.Dir(p.ProgramPath), p.ProgramPath, p.Arguments[0], jmctlManifestPath(p.InstallRoot), etc} {
		block := func(path string, ancestor bool) bool {
			require.Equal(t, !pathWithinJmctlRoot(p.InstallRoot, path), ancestor)
			return path != deny
		}
		require.ErrorIs(t, checkSCMPaths(p, false, block), ErrServicePermission, deny)
		require.ErrorIs(t, checkSCMPaths(p, true, block), ErrServicePermission, deny)
	}
	require.NoError(t, os.Remove(p.ProgramPath))
	require.ErrorIs(t, checkSCMPaths(p, false, allow), os.ErrNotExist)
	require.NoError(t, checkSCMPaths(p, true, allow))
	require.NoError(t, os.Remove(p.Arguments[0]))
	require.ErrorIs(t, checkSCMPaths(p, true, allow), os.ErrNotExist)
}
