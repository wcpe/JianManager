package main

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestPanelPermissionWindows(t *testing.T) {
	target := panelPermissionFixture(t)
	if windows.GetCurrentProcessToken().IsElevated() {
		require.NoError(t, verifyPanelPermission(target))
	} else {
		require.ErrorIs(t, verifyPanelPermission(target), ErrServicePermission)
	}
	require.ErrorIs(t, checkPanelOperator("user"), ErrServicePermission)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	for _, tc := range []struct {
		sddl string
		ok   bool
	}{
		{"O:BAD:P(A;;FA;;;SY)(A;;FR;;;BU)", true},
		{"O:SYD:P(A;;FA;;;BA)(A;;FR;;;WD)", true},
		{"O:BUD:P(A;;FA;;;BA)", false},
		{"O:BAD:P(A;;FA;;;BU)", false},
		{"O:BAD:P(A;;FW;;;WD)", false},
		{"O:BAD:P(A;;0x40;;;AU)", false},
		{"O:BAD:P(A;;WD;;;BU)", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		require.NoError(t, err)
		require.Equal(t, tc.ok, panelACLAllowed(sd, user.User.Sid), tc.sddl)
	}
}
