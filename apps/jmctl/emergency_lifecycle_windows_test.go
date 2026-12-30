package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/internal/worker/process"
)

// 单独启动旧版目录中的测试程序，让命名管道提供真实的历史映像路径及 PID。
func TestEmergencyOldImageHelper(t *testing.T) {
	address := os.Getenv("JMCTL_TEST_OLD_PIPE")
	if address == "" {
		return
	}
	listener, err := daemon.Listen(address)
	require.NoError(t, err)
	defer listener.Close()
	fmt.Println("ready")
	conn, err := listener.Accept()
	require.NoError(t, err)
	defer conn.Close()
	frame, err := daemon.Decode(conn)
	require.NoError(t, err)
	require.Equal(t, daemon.ControlStop, string(frame.Payload))
}

func TestEmergencyRetainedWorkerAfterUpgrade(t *testing.T) {
	root, m := opsTestManifest(t, "lobby")
	dir := filepath.Join(root, "workers", "lobby", "data", "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	exe, err := os.Executable()
	require.NoError(t, err)
	old := filepath.Join(root, "workers", "lobby", "versions", "v1", "worker.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0700))
	src, err := os.Open(exe)
	require.NoError(t, err)
	defer src.Close()
	dst, err := os.Create(old)
	require.NoError(t, err)
	_, err = io.Copy(dst, src)
	require.NoError(t, dst.Close())
	require.NoError(t, err)
	hash, _, err := sha256File(old)
	require.NoError(t, err)
	c := &m.Components[1]
	c.Version = "v2"
	c.ProgramPath = "workers/lobby/versions/v2/worker.exe"
	c.PreviousVersion = &upgradeRevision{Version: "v1", SHA256: hash, EmergencySHA256: testJmctlSHA([]byte("tool"))}
	require.NoError(t, writeJmctlManifest(root, m))

	id := fmt.Sprintf("jmctl-old-%d", os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, old, "-test.run=^TestEmergencyOldImageHelper$")
	cmd.Env = append(os.Environ(), "JMCTL_TEST_OLD_PIPE="+daemon.SocketAddr(dir, id))
	pipe, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(pipe).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", line)
	writePID(t, dir, id, cmd.Process.Pid)
	// 第二套部署有同名节点、同一旧版本摘要和复制的实例记录。测试子进程
	// 只接受一次连接，任何来自错误部署的拨号都会使正确的 stop 失效。
	other, m2 := opsTestManifest(t, "lobby")
	m2.Components[1] = *c
	require.NoError(t, writeJmctlManifest(other, m2))
	otherDir := filepath.Join(other, "workers", "lobby", "data", "var", "servers")
	require.NoError(t, os.MkdirAll(otherDir, 0700))
	rec, err := daemon.NewPIDFile(daemon.PIDFileName(dir, id)).ReadRecord()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(rec.WorkDir, 0700))
	require.NoError(t, daemon.NewPIDFile(daemon.PIDFileName(otherDir, id)).WriteRecord(*rec))
	require.ErrorContains(t, runStop([]string{id, "--dir", other, "--worker=lobby"}), "不属于 Worker")
	manager := process.NewManager(otherDir)
	manager.SetRecoverRetryBackoff([]time.Duration{time.Millisecond})
	n, err := manager.RecoverDaemonInstances()
	require.NoError(t, err)
	require.Zero(t, n)
	require.True(t, manager.WaitStartupTakeover(3*time.Second))
	require.False(t, manager.DaemonTakeoverStatus(ctx).Complete())
	require.NoError(t, runStop([]string{id, "--dir", root, "--worker=lobby"}))
	require.NoError(t, cmd.Wait())
}

func TestLegacyStatusUsesInstalledWindowsServices(t *testing.T) {
	files := installRepairFixture(t)
	t.Chdir(files.root)
	t.Setenv("JIANMANAGER_DATA_DIR", "")
	original, read := lifecycleCommand, readSCMRegistration
	// 此处仅模拟服务状态，临时目录不是真实的 Windows 系统服务安装根。
	oldCheck := checkServicePaths
	checkServicePaths = func(plan ServiceRegistrationPlan) error {
		require.Equal(t, files.root, plan.InstallRoot)
		return nil
	}
	t.Cleanup(func() { checkServicePaths = oldCheck })
	t.Cleanup(func() { lifecycleCommand, readSCMRegistration = original, read })
	units := map[string]ServiceRegistrationPlan{}
	for _, c := range files.manifest.Components {
		if c.Role == "jmctl" {
			continue
		}
		plan, e := managedRegistrationPlan(files.root, c)
		require.NoError(t, e)
		units[c.ServiceName] = plan
	}
	readSCMRegistration = func(name string) (scmRegistration, error) {
		p, ok := units[name]
		if !ok {
			return scmRegistration{}, ErrServiceTargetUnknown
		}
		return scmRegistration{ImagePath: p.scmImagePath(), Environment: p.Environment}, nil
	}
	lifecycleCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		require.Equal(t, "queryex", args[0])
		if _, ok := units[args[1]]; !ok {
			return []byte("1060"), errors.New("missing")
		}
		return []byte("STATE : 4 RUNNING\r\nPID : 345\r\n"), nil
	}
	results := detectServices()
	require.Len(t, results, 2)
	for _, r := range results {
		require.True(t, r.Running, r.Note)
		require.Contains(t, units, r.Unit)
		require.Equal(t, 345, r.PID)
		require.Equal(t, "scm", r.Source)
	}
}

func verifyEmergencyWorkerImage(m *jmctlManifest, c jmctlManifestComponent, image string) error {
	return emergencyPipeOwner(m, c).VerifyImage(image)
}

func TestEmergencyMultipleWorkerVersions(t *testing.T) {
	f, source := offlineUpgradeFixture(t)
	require.NoError(t, runUpgrade("worker", "upgrade", []string{"--dir", f.root, "--source", source, "--worker=lobby"}))
	m, e := loadJmctlManifest(f.root)
	require.NoError(t, e)
	c, ok := findManifestServiceComponent(m, "worker", "lobby")
	require.True(t, ok)
	v2 := filepath.Join(f.root, c.ProgramPath)
	require.NoError(t, verifyEmergencyWorkerImage(m, c, f.worker))
	require.NoError(t, verifyEmergencyWorkerImage(m, c, v2))
	require.NoError(t, runUpgrade("worker", "rollback", []string{"--dir", f.root, "--worker=lobby"}))
	m, e = loadJmctlManifest(f.root)
	require.NoError(t, e)
	c, ok = findManifestServiceComponent(m, "worker", "lobby")
	require.True(t, ok)
	require.Nil(t, c.PreviousVersion)
	require.NoError(t, verifyEmergencyWorkerImage(m, c, v2))

	// 再次升级后，v1 和 v2 都可能仍有存活实例，校验必须限定在本节点。
	c.Version = "v3"
	c.ProgramPath = "workers/lobby/versions/v3/worker.exe"
	require.NoError(t, verifyEmergencyWorkerImage(m, c, f.worker))
	require.NoError(t, verifyEmergencyWorkerImage(m, c, v2))
	other := filepath.Join(f.root, "workers", "arena", "versions", "v2", "worker.exe")
	m.RetainedWorkerImages["workers/arena/versions/v2/worker.exe"] = testJmctlSHA([]byte("worker-v2"))
	require.ErrorContains(t, verifyEmergencyWorkerImage(m, c, other), "不属于 Worker")
	require.ErrorContains(t, verifyEmergencyWorkerImage(m, c, filepath.Join(f.root, "workers", "lobby", "versions", "v4", "worker.exe")), "不属于 Worker")
	require.NoError(t, os.WriteFile(v2, []byte("mismatch"), 0600))
	require.ErrorContains(t, verifyEmergencyWorkerImage(m, c, v2), "摘要不符")
	c.ProgramPath = "workers/arena/versions/v3/worker.exe"
	require.Error(t, m.retainWorkerImage(c))
}

func TestLegacySCMManualProcessFallbackAndErrors(t *testing.T) {
	original := lifecycleCommand
	t.Cleanup(func() { lifecycleCommand = original })
	lifecycleCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		require.Equal(t, "queryex", args[0])
		return []byte("1060"), errors.New("missing")
	}
	calls := 0
	got := probeScopedComponents("", nil, func(string) (map[string]int, error) {
		calls++
		return map[string]int{"worker": 101, "control-plane": 102}, nil
	})
	require.Equal(t, 1, calls)
	require.Equal(t, 102, got[0].PID)
	require.Equal(t, 101, got[1].PID)
	require.Equal(t, "process", got[1].Source)
	require.True(t, got[1].Running)
	got = probeScopedComponents("", nil, func(string) (map[string]int, error) { return nil, errors.New("scan failed") })
	require.Equal(t, "unknown", got[1].Source)
	lifecycleCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if args[1] == "jianmanager-cp" {
			return []byte("STATE : 1 STOPPED"), nil
		}
		return nil, errors.New("access denied")
	}
	got = probeScopedComponents("", nil, func(string) (map[string]int, error) {
		t.Fatal("已停止或查询失败时禁止依据同名进程覆盖服务状态")
		return nil, nil
	})
	require.Equal(t, "scm", got[0].Source)
	require.False(t, got[0].Running)
	require.NotEmpty(t, got[0].Note)
	require.Equal(t, "unknown", got[1].Source)
	require.Contains(t, got[1].Note, "access denied")
}
