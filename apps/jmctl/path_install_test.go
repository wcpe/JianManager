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
	err := runJmctlInstall(args)
	require.ErrorIs(t, err, errPartial)
	require.ErrorContains(t, err, "未请求服务登记")
	require.ErrorContains(t, err, "PATH 未更新")
	manifest := jmctlManifestPath(req.Destination)
	before := readInstalledFile(t, manifest)
	require.FileExists(t, filepath.Join(req.Destination, installBinaryName("jmctl")))
	require.NoError(t, runJmctlInstall(args))
	require.Equal(t, 2, attempts)
	require.Equal(t, before, readInstalledFile(t, manifest))
}

func TestRunJmctlInstallApplyContinuesWhenPathFails(t *testing.T) {
	req := installTestRequest(t)
	oldPath := persistInstallRoot
	oldApply := applyInstalledInstallation
	t.Cleanup(func() {
		persistInstallRoot = oldPath
		applyInstalledInstallation = oldApply
	})
	persistInstallRoot = func(string) error { return errors.New("path write failed") }
	applied := 0
	applyInstalledInstallation = func(root string, mode InstallMode, worker string) (string, []string, error) {
		applied++
		require.Equal(t, req.Destination, root)
		require.Equal(t, InstallAll, mode)
		require.Equal(t, "default", worker)
		return "服务已登记", nil, nil
	}

	err := runJmctlInstall([]string{"all", "--apply", "--dir", req.Destination, "--source", req.Source})
	require.ErrorIs(t, err, errPartial)
	require.ErrorContains(t, err, "PATH 未更新")
	require.ErrorContains(t, err, "服务已完成")
	require.Equal(t, 1, applied)
	require.FileExists(t, filepath.Join(req.Destination, installBinaryName("jmctl")))
}
