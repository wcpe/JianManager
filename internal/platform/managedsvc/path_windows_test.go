package managedsvc

import (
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

func TestSCMSystemRechecksAdministratorMembership(t *testing.T) {
	admins, err := localAdministrators()
	if err == windows.ERROR_ACCESS_DENIED && !windows.GetCurrentProcessToken().IsElevated() {
		require.Empty(t, admins)
		return
	}
	require.NoError(t, err)
	require.NotEmpty(t, admins)
	trust := scmPathTrust{systemAdmins: admins}
	for _, admin := range admins {
		require.True(t, trust.trusted(admin))
	}
	ordinary, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	require.NoError(t, err)
	require.False(t, trust.trusted(ordinary))
	// 未取得完整的本机成员列表时，不以 SID 的格式、尾号或目录名判断管理员。
	account, err := windows.CreateWellKnownSid(windows.WinNetworkServiceSid)
	require.NoError(t, err)
	require.True(t, scmPathTrust{systemAdmins: []*windows.SID{account}}.trusted(account))
	require.False(t, scmPathTrust{}.trusted(account))
}
