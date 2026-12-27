package worldbackup

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorldBackupActiveStageSurvivesCleanup(t *testing.T) {
	f := setup(t)
	f.change = func(op string) {
		if op == "backup" {
			n, err := CleanupOrphans(f.scratch)
			require.NoError(t, err)
			require.Zero(t, n)
		}
	}
	require.True(t, f.backup().Success)
}

// 子进程在暂存完成后直接退出，绕开正常返回时的清理，验证跨进程锁会随退出释放。
func TestWorldBackupStageCrashHelper(t *testing.T) {
	scratch := os.Getenv("JM_TEST_WORLD_STAGE")
	if scratch == "" {
		t.Skip("仅由崩溃用例调用")
	}
	f := setup(t)
	f.scratch = scratch
	f.change = func(op string) {
		if op == "backup" {
			os.Exit(42)
		}
	}
	f.backup()
	t.Fatal("未触发崩溃")
}

func crashedStage(t *testing.T, scratch string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorldBackupStageCrashHelper$")
	tmp := t.TempDir()
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp, "JM_TEST_WORLD_STAGE="+scratch)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", out)
	require.Equal(t, 42, exit.ExitCode(), "%s", out)
	entries, err := os.ReadDir(scratch)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	job := filepath.Join(scratch, entries[0].Name())
	require.FileExists(t, filepath.Join(job, "data/自定义/level.dat"))
	return job
}

func TestWorldBackupOnlyReapsOwnedOrphans(t *testing.T) {
	scratch := t.TempDir()
	job := crashedStage(t, scratch)
	marker, err := os.ReadFile(filepath.Join(job, stageMarker))
	require.NoError(t, err)
	for _, name := range []string{".world-backup-12345", ".world-backup-" + uuid.NewString(), "other"} {
		foreign := filepath.Join(scratch, name)
		require.NoError(t, os.Mkdir(foreign, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(foreign, "keep"), []byte("keep"), 0600))
		if name != ".world-backup-12345" {
			require.NoError(t, os.WriteFile(filepath.Join(foreign, stageMarker), marker, 0600))
		}
	}
	for _, want := range []int{1, 0, 0} {
		n, err := CleanupOrphans(scratch)
		require.NoError(t, err)
		require.Equal(t, want, n)
		require.NoDirExists(t, job)
		entries, err := os.ReadDir(scratch)
		require.NoError(t, err)
		require.Len(t, entries, 3)
		for _, item := range entries {
			require.FileExists(t, filepath.Join(scratch, item.Name(), "keep"))
		}
	}
}

func TestWorldBackupCleanupSkipsLinks(t *testing.T) {
	for _, name := range []string{".", stageMarker, "data"} {
		t.Run(name, func(t *testing.T) {
			scratch := t.TempDir()
			job := crashedStage(t, scratch)
			orig, outside := filepath.Join(job, name), filepath.Join(t.TempDir(), "outside")
			require.NoError(t, os.Rename(orig, outside))
			if err := os.Symlink(outside, orig); err != nil {
				t.Skip("当前环境无链接权限")
			}
			n, err := CleanupOrphans(scratch)
			require.NoError(t, err)
			require.Zero(t, n)
			require.FileExists(t, filepath.Join(job, "data/自定义/level.dat"))
			require.FileExists(t, filepath.Join(job, stageMarker))
		})
	}
}

func TestWorldBackupStageToolHelper(t *testing.T) {
	if os.Getenv("JM_TEST_WORLD_TOOL") == "" {
		t.Skip("仅由工具持锁用例调用")
	}
	_, err := io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
}

func TestWorldBackupToolKeepsStageAfterWorkerExit(t *testing.T) {
	scratch := t.TempDir()
	job, err := stageOutside(t.TempDir(), scratch)
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorldBackupStageToolHelper$")
	cmd.Env = append(os.Environ(), "JM_TEST_WORLD_TOOL=1")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer stdin.Close()
	release, err := job.holdForCommand(cmd)
	require.NoError(t, err)
	err = cmd.Start()
	release()
	job.close()
	require.NoError(t, job.parent.Close())
	require.NoError(t, err)
	n, err := CleanupOrphans(scratch)
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait())
	require.NoError(t, err)
	require.Zero(t, n)
	n, err = CleanupOrphans(scratch)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

func TestWorldBackupCleanupDoesNotRemoveReplacement(t *testing.T) {
	f := setup(t)
	var keep string
	run := func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
		if args[0] == "backup" {
			job := filepath.Dir(dir)
			if err := os.Rename(job, job+"-moved"); err != nil {
				t.Skip("当前环境不允许移动打开的暂存目录")
			}
			require.NoError(t, os.Mkdir(job, 0700))
			keep = filepath.Join(job, "keep")
			require.NoError(t, os.WriteFile(keep, []byte("keep"), 0600))
			return nil, context.Canceled
		}
		return f.run(ctx, dir, env, args...)
	}
	got := create(t.Context(), f.req, f.dir, f.scratch, func() error { return nil }, run)
	require.False(t, got.Success)
	require.FileExists(t, keep)
}
