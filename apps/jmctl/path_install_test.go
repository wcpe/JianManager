package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConfigureInstalledPathUsesCurrentInstallRoot(t *testing.T) {
	old := persistInstallRoot
	t.Cleanup(func() { persistInstallRoot = old })
	var got string
	persistInstallRoot = func(root string) error { got = root; return nil }
	root := filepath.Join(t.TempDir(), "JianManager")
	require.NoError(t, configureInstalledPath(root))
	require.Equal(t, root, got)
}

func TestConfigureInstalledPathPropagatesFailure(t *testing.T) {
	old := persistInstallRoot
	t.Cleanup(func() { persistInstallRoot = old })
	want := errors.New("path write failed")
	persistInstallRoot = func(string) error { return want }
	require.ErrorIs(t, configureInstalledPath(t.TempDir()), want)
}

func TestRunJmctlInstallConfiguresUserPath(t *testing.T) {
	req := installTestRequest(t)
	old := persistInstallRoot
	t.Cleanup(func() { persistInstallRoot = old })
	var got string
	persistInstallRoot = func(root string) error { got = root; return nil }
	require.NoError(t, runJmctlInstall([]string{"all", "--dir", req.Destination, "--source", req.Source}))
	require.Equal(t, req.Destination, got)
}

func TestRunJmctlInstallRetriesPathWithoutReplacingFiles(t *testing.T) {
	req := installTestRequest(t)
	args := []string{"cp", "--dir", req.Destination, "--source", req.Source}
	old := persistInstallRoot
	t.Cleanup(func() { persistInstallRoot = old })
	var attempts int
	persistInstallRoot = func(root string) error {
		require.Equal(t, req.Destination, root)
		attempts++
		if attempts == 1 {
			return errors.New("test write failure")
		}
		return nil
	}
	require.ErrorIs(t, runJmctlInstall(args), errPartial)
	manifest := jmctlManifestPath(req.Destination)
	before := readInstalledFile(t, manifest)
	require.FileExists(t, filepath.Join(req.Destination, installBinaryName("jmctl")))
	require.NoError(t, runJmctlInstall(args))
	require.Equal(t, 2, attempts)
	require.Equal(t, before, readInstalledFile(t, manifest))
}
