package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSwitchUpgradeToolRejectsDriftAndResumes(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, installBinaryName("jmctl"))
	source := filepath.Join(t.TempDir(), "new")
	before := testJmctlSHA([]byte("before"))
	after := testJmctlSHA([]byte("after"))
	require.NoError(t, os.WriteFile(source, []byte("after"), 0o755))
	require.Error(t, switchUpgradeTool(root, source, before, after))
	require.NoFileExists(t, target)
	require.NoError(t, os.WriteFile(target, []byte("before"), 0o755))
	for _, bad := range [][2]string{{"", after}, {before, ""}, {after, after}, {before, testJmctlSHA([]byte("mismatch"))}} {
		require.Error(t, switchUpgradeTool(root, source, bad[0], bad[1]))
		checkRepairBytes(t, target, "before")
	}
	require.NoError(t, switchUpgradeTool(root, source, before, after))
	require.NoError(t, os.Remove(source))
	require.NoError(t, switchUpgradeTool(root, source, before, after))
	checkRepairBytes(t, target, "after")
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, files, 1)
}

func TestSwitchUpgradeToolWhileRunning(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	before, _, err := sha256File(exe)
	require.NoError(t, err)
	if os.Getenv("JMCTL_TEST_REPLACE_RUNNING") == exe && filepath.Base(exe) == installBinaryName("jmctl") {
		root := filepath.Dir(exe)
		require.NoError(t, switchUpgradeTool(root, filepath.Join(root, "next"), before, testJmctlSHA([]byte("next"))))
		return
	}
	root := t.TempDir()
	target := filepath.Join(root, installBinaryName("jmctl"))
	require.NoError(t, stageInstallBinary(exe, target, before))
	require.NoError(t, os.WriteFile(filepath.Join(root, "next"), []byte("next"), 0o755))
	cmd := exec.CommandContext(t.Context(), target, "-test.run=^TestSwitchUpgradeToolWhileRunning$")
	cmd.Env = append(os.Environ(), "JMCTL_TEST_REPLACE_RUNNING="+target)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	checkRepairBytes(t, target, "next")
}
