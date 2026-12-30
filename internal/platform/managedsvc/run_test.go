package managedsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const managedEnv = "JIANMANAGER_JMCTL_MANAGED"

func TestRunUnmanagedKeepsWorkingDirectory(t *testing.T) {
	original := t.TempDir()
	t.Chdir(original)
	t.Setenv(managedEnv, "")
	t.Setenv(serviceEnv, "")
	t.Setenv(WorkDirEnv, t.TempDir())
	t.Setenv("JIANMANAGER_DATA_DIR", "relative")

	require.False(t, Enabled())
	code := Run(func(ctx context.Context, shutdown context.CancelFunc) error {
		dir, err := os.Getwd()
		require.NoError(t, err)
		require.Equal(t, original, dir)
		require.NoError(t, ctx.Err())
		shutdown()
		return fmt.Errorf("关闭: %w", ctx.Err())
	}, nil)
	require.Zero(t, code)
	require.Equal(t, 1, Run(func(context.Context, context.CancelFunc) error {
		return errors.New("配置错误")
	}, nil))
}

func TestRunManagedRejectsInvalidEnvironment(t *testing.T) {
	t.Setenv(managedEnv, "1")
	dir := t.TempDir()
	t.Chdir(dir)
	data := filepath.Join(dir, "data")
	for _, tc := range []struct{ name, service, workdir, root string }{
		{"missing-service", "  ", dir, data},
		{"relative-workdir", "node-a", "relative", data},
		{"relative-data", "node-a", dir, "relative"},
		{"missing-workdir", "node-a", filepath.Join(dir, "missing"), data},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(serviceEnv, tc.service)
			t.Setenv(WorkDirEnv, tc.workdir)
			t.Setenv("JIANMANAGER_DATA_DIR", tc.root)
			code := Run(func(context.Context, context.CancelFunc) error {
				t.Fatal("服务环境无效时不应运行组件")
				return nil
			}, nil)
			require.Equal(t, 78, code)
		})
	}
}

func TestRunManagedUsesStableDirectoryAndClassifiesExits(t *testing.T) {
	t.Setenv(managedEnv, "1")
	t.Setenv(serviceEnv, "node-a")
	dir := t.TempDir()
	t.Setenv(WorkDirEnv, dir)
	t.Setenv("JIANMANAGER_DATA_DIR", filepath.Join(dir, "data"))
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, 0},
		{"configuration", errors.New("配置错误"), 78},
		{"runtime", fmt.Errorf("服务异常: %w", ErrRuntime), 1},
		{"unrelated-cancellation", context.Canceled, 78},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			called, closed := false, false
			code := Run(func(ctx context.Context, shutdown context.CancelFunc) error {
				called = true
				cwd, err := os.Getwd()
				require.NoError(t, err)
				require.Equal(t, dir, cwd)
				require.NoError(t, ctx.Err())
				return tc.err
			}, func() { closed = true })
			require.True(t, called)
			require.True(t, closed)
			require.Equal(t, tc.want, code)
		})
	}
}
