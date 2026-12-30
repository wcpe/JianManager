//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPanelPermissionLinux(t *testing.T) {
	target := panelPermissionFixture(t)
	if os.Geteuid() == 0 {
		require.NoError(t, verifyPanelPermission(target))
	} else {
		require.ErrorIs(t, verifyPanelPermission(target), ErrServicePermission)
	}
	target.Manifest.ServiceScope, target.Component.ServiceScope = "user", "user"
	require.NoError(t, verifyPanelPermission(target))
	for _, rel := range []string{".", jmctlManifestFile, "cp/versions", target.Component.ProgramPath, target.Component.ConfigPath, target.Component.DataPath} {
		path := filepath.Join(target.Root, rel)
		require.NoError(t, os.Chmod(path, 0o770))
		require.ErrorIs(t, verifyPanelPermission(target), ErrServicePermission)
		require.NoError(t, os.Chmod(path, 0o700))
	}
	require.NoError(t, os.Chmod(componentDataRoot(target), 0o500))
	require.ErrorIs(t, verifyPanelPermission(target), ErrServicePermission)
	require.NoError(t, os.Chmod(componentDataRoot(target), 0o700))
	require.NoError(t, os.Symlink("control-plane.yml", filepath.Join(target.Root, "cp", "link")))
	target.Component.ConfigPath = "cp/link"
	require.ErrorIs(t, verifyPanelPermission(target), ErrServiceNotManaged)
}
