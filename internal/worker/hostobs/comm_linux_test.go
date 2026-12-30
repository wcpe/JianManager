//go:build linux

package hostobs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/stretchr/testify/require"
)

func TestProcessNameKeepsOnlyKernelComm(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOST_PROC", root)
	dir := filepath.Join(root, "123")
	require.NoError(t, os.Mkdir(dir, 0o700))
	// 满 15 字节时，进程库会尝试用可由应用重写的 argv[0] 补全名称。
	const comm = "example-service"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "comm"), []byte(comm+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "status"), []byte("Name:\t"+comm+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cmdline"), []byte(comm+" --option=example\x00"), 0o600))
	p := &process.Process{Pid: 123}
	name, err := processName(t.Context(), p)
	require.NoError(t, err)
	require.Equal(t, comm, name)
	require.NoError(t, os.Remove(filepath.Join(dir, "comm")))
	name, err = processName(t.Context(), p)
	require.Error(t, err)
	require.Empty(t, name)
}
