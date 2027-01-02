package main

import (
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/logasset"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPortableArchivesArePlatformSpecific(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		pkg, ok := logasset.Approved(platform, "amd64")
		require.True(t, ok)
		dir := t.TempDir()
		bad := filepath.Join(dir, pkg.FileName)
		require.NoError(t, os.WriteFile(bad, []byte("incorrect archive"), 0600))
		if platform == "linux" {
			t.Setenv("JMCTL_LOG_PACKAGE_LINUX", bad)
		} else {
			t.Setenv("JMCTL_LOG_PACKAGE_WINDOWS", bad)
		}
		_, err := approvedArchive(pkg, true)
		require.ErrorContains(t, err, pkg.FileName)
	}
	require.Equal(t, ".exe", executableSuffix("windows"))
	require.Empty(t, executableSuffix("linux"))
	require.Error(t, newPortable("darwin"))
}
func TestCheckPortableTarget(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("x86-64 targets only")
	}
	file, e := os.Executable()
	require.NoError(t, e)
	require.Error(t, checkTarget(file, runtime.GOOS, "control-plane"))
}

func TestSnapshotExcludesUntrackedAssetsAndLocalMetadata(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, exec.Command("git", "init", "-q").Run())
	public := filepath.Join("apps", "control-plane-web", "public")
	require.NoError(t, os.MkdirAll(public, 0700))
	for _, f := range []string{"tracked", "local-copy", "debug.map", ".env.sample"} {
		require.NoError(t, os.WriteFile(filepath.Join(public, f), []byte("fixture"), 0600))
	}
	require.NoError(t, exec.Command("git", "add", "-f", "--", filepath.Join(public, "tracked"), filepath.Join(public, "debug.map"), filepath.Join(public, ".env.sample")).Run())
	require.NoError(t, os.WriteFile(filepath.Join(public, "tracked"), []byte("changed"), 0600))
	dst := t.TempDir()
	require.NoError(t, snapshotSources(dst))
	data, err := os.ReadFile(filepath.Join(dst, public, "tracked"))
	require.NoError(t, err)
	require.Equal(t, "changed", string(data))
	for _, f := range []string{"local-copy", "debug.map", ".env.sample"} {
		require.NoFileExists(t, filepath.Join(dst, public, f))
	}
}
