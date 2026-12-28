//go:build !windows

package grpc

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 各自独立的进程组与真实 wrapper 和 Java 相同；管道保持打开，故不会自然超时退出。
func newReapWaiter() *exec.Cmd {
	cmd := exec.Command("cat")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// writeSocketPlaceholder 在 Unix 上建一个占位 socket 文件（真实 socket 由 wrapper 建，此处仅验清理）。
func writeSocketPlaceholder(t *testing.T, addr string) {
	t.Helper()
	require.NoError(t, os.WriteFile(addr, []byte{}, 0o600))
}

// assertSocketGone 断言 Unix socket 文件已清理。
func assertSocketGone(t *testing.T, addr string) {
	t.Helper()
	assert.NoFileExists(t, addr, "遗留 socket 必须清理")
}
