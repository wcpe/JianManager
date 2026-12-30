package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLegacySystemdInstallOwnerLinks(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	require.NoError(t, checkLegacyUserLinks(root, home))
	userDir := filepath.Join(home, ".config", "systemd", "user")
	wants := filepath.Join(userDir, "default.target.wants")
	require.NoError(t, os.MkdirAll(wants, 0700))
	unit := filepath.Join(userDir, "custom.service")
	writeUnit := func(work string) {
		t.Helper()
		require.NoError(t, os.WriteFile(unit, []byte("[Service]\nWorkingDirectory="+work+"\nEnvironment=TOKEN=secret\n"), 0600))
	}
	writeUnit(root)
	require.NoError(t, checkLegacyUserLinks(root, home))
	require.NoError(t, os.Symlink("../custom.service", filepath.Join(wants, "custom.service")))
	err := checkLegacyUserLinks(root, home)
	require.ErrorContains(t, err, "custom.service")
	require.NotContains(t, err.Error(), "secret")
	writeUnit(root + "-other")
	require.NoError(t, checkLegacyUserLinks(root, home))
}
