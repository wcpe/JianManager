package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSwitchUpgradeToolFailedPublishRestoresRunningImage(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, installBinaryName("jmctl"))
	before := testJmctlSHA([]byte("before"))
	require.NoError(t, os.WriteFile(target, []byte("before"), 0o755))
	old := retiredToolPath(target, before)
	// 模拟暂存文件在移走旧工具后不可用。
	require.Error(t, replaceRunningTool(filepath.Join(root, "missing"), target, before))
	checkRepairBytes(t, target, "before")
	require.NoFileExists(t, old)
	// 保留已有的不明文件，不得以恢复名义覆盖。
	require.NoError(t, os.WriteFile(old, []byte("foreign"), 0o755))
	require.Error(t, replaceRunningTool(filepath.Join(root, "missing"), target, before))
	checkRepairBytes(t, target, "before")
	checkRepairBytes(t, old, "foreign")
}

func TestSwitchUpgradeToolRecoversInterruptedMove(t *testing.T) {
	for _, scenario := range []string{"resume", "rollback", "tampered"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, installBinaryName("jmctl"))
			source := filepath.Join(t.TempDir(), "new")
			before := testJmctlSHA([]byte("before"))
			after := testJmctlSHA([]byte("after"))
			old := retiredToolPath(target, before)
			require.NoError(t, os.WriteFile(old, []byte("before"), 0o755))
			require.NoError(t, os.WriteFile(source, []byte("after"), 0o755))
			switch scenario {
			case "resume":
				require.NoError(t, switchUpgradeTool(root, source, before, after))
				checkRepairBytes(t, target, "after")
			case "rollback":
				require.NoError(t, switchUpgradeTool(root, old, after, before))
				checkRepairBytes(t, target, "before")
			case "tampered":
				require.NoError(t, os.WriteFile(old, []byte("changed"), 0o755))
				require.ErrorContains(t, switchUpgradeTool(root, source, before, after), "摘要")
				require.NoFileExists(t, target)
				checkRepairBytes(t, old, "changed")
			}
		})
	}
}
