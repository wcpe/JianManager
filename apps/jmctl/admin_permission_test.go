package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func panelPermissionFixture(t *testing.T) componentTarget {
	t.Helper()
	root := filepath.Join(t.TempDir(), "面板")
	require.NoError(t, makeInstallPrivateDir(root))
	target := componentTarget{Root: root, Manifest: &jmctlManifest{ServiceScope: "system"},
		Component: jmctlManifestComponent{ProgramPath: "cp/versions/v1/panel", ConfigPath: "cp/control-plane.yml", DataPath: "cp/data"}}
	require.NoError(t, os.MkdirAll(componentDataRoot(target), 0o700))
	for _, rel := range []string{jmctlManifestFile, target.Component.ProgramPath, target.Component.ConfigPath} {
		path := filepath.Join(root, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("test"), 0o600))
	}
	return target
}

func TestPanelPermissionPaths(t *testing.T) {
	target := panelPermissionFixture(t)
	require.NoError(t, checkPanelPaths(target))
	target.Component.ServiceScope = "user"
	require.ErrorIs(t, verifyPanelPermission(target), ErrServiceNotManaged)
	target.Component.ServiceScope = ""
	target.Component.ConfigPath = "../external.yml"
	require.ErrorIs(t, checkPanelPaths(target), ErrServiceNotManaged)
	target.Component.ConfigPath = "cp/missing.yml"
	require.ErrorIs(t, checkPanelPaths(target), ErrServicePermission)
}
