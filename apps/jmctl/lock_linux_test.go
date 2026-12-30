package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeploymentLockNetworkNamespaces(t *testing.T) {
	const rootKey = "JMCTL_TEST_LOCK_ROOT"
	const netKey = "JMCTL_TEST_LOCK_NET"
	if root := os.Getenv(rootKey); root != "" {
		if previous := os.Getenv(netKey); previous != "" {
			current, err := os.Readlink("/proc/self/ns/net")
			require.NoError(t, err)
			require.NotEqual(t, previous, current)
		}
		_, err := acquireDeploymentLease(root, "install")
		require.ErrorIs(t, err, errRefused)
		return
	}
	root := t.TempDir()
	lease, err := acquireDeploymentLease(root, "install")
	require.NoError(t, err)
	defer lease.release()
	exe, err := os.Executable()
	require.NoError(t, err)
	args := []string{exe, "-test.run=^TestDeploymentLockNetworkNamespaces$"}
	net := ""
	// 禁用非特权用户命名空间的环境仍验证独立进程与共享目录锁。
	if unshare, err := exec.LookPath("unshare"); err == nil && exec.Command(unshare, "--map-root-user", "--net", "true").Run() == nil {
		net, err = os.Readlink("/proc/self/ns/net")
		require.NoError(t, err)
		args = append([]string{unshare, "--map-root-user", "--net"}, args...)
		t.Log("独立网络命名空间可用，验证跨命名空间互斥")
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), rootKey+"="+root, netKey+"="+net)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
}

// 直接持有共享目录的 inode 锁，不借用任何本命名空间的抽象套接字。
func TestDeploymentLockChecksSharedDirectory(t *testing.T) {
	root := t.TempDir()
	dir, err := os.Open(root)
	require.NoError(t, err)
	defer dir.Close()
	require.NoError(t, lockFile(dir))
	if unlock, err := lockDeployment(root); err == nil {
		unlock()
		t.Fatal("独立命名空间下的目录锁没有生效")
	} else {
		require.ErrorIs(t, err, errRefused)
	}
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestDeploymentLockMaterializationAcrossIndependentNames(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "new")
	other := filepath.Join(parent, "other")
	info, err := os.Stat(parent)
	require.NoError(t, err)
	first, err := acquireDeploymentLease(root, "install")
	require.NoError(t, err)
	defer first.release()
	// 模拟两个隔离网络命名空间同时获得尚不存在的根的名称锁。
	second := &deploymentLease{root: root, unlockName: func() {}}
	defer second.release()
	require.NoDirExists(t, root)
	require.NoError(t, os.Mkdir(root, 0700))
	require.NoError(t, first.materialized(root))
	require.ErrorIs(t, second.materialized(root), errRefused)
	require.NoError(t, os.Mkdir(other, 0700))
	unlock, err := lockDeployment(other)
	require.NoError(t, err)
	unlock()
	after, err := os.Stat(parent)
	require.NoError(t, err)
	require.Equal(t, info.Mode(), after.Mode())
	for _, path := range []string{root, other} {
		entries, err := os.ReadDir(path)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

func TestDeploymentLockAfterDownloadEvenOnNoop(t *testing.T) {
	req := installTestRequest(t)
	lease := &deploymentLease{root: req.Destination, unlockName: func() {}}
	defer lease.release()
	// 第一条命令下载期间，另一命名空间恰好完成相同安装并继续注册服务。
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	other, err := acquireDeploymentLease(req.Destination, "install")
	require.NoError(t, err)
	defer other.release()
	req.lease = lease
	_, err = InstallFromSource(req)
	require.ErrorIs(t, err, errRefused)
}
