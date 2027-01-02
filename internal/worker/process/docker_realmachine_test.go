//go:build docker_integration

// 本文件是 docker 模式的真机集成测试，需本机 Docker 守护进程可用。
// 默认不参与构建/CI（build tag docker_integration），手动跑：
//
//	go test -tags docker_integration -run TestDockerRealMachine ./internal/worker/process/ -v
//
// 用 alpine 轻量镜像驱动真实 dockerStrategy 走完整生命周期（拉镜像→创建→attach→
// stdin/stdout→停止→清理），验证容器化实例真机链路。
package process

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	ct "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

func mustPort(t *testing.T, p string) network.Port {
	t.Helper()
	port, err := network.ParsePort(p)
	require.NoError(t, err)
	return port
}

const realImage = "alpine:3.20"

// TestDockerRealMachine_Lifecycle 真机跑通：拉镜像→创建容器（卷挂载+端口映射）→attach→
// stdin 输入经容器 echo 回 stdout→Stop→容器清理。
func TestDockerRealMachine_Lifecycle(t *testing.T) {
	mgr := NewManager(t.TempDir())

	uuid := "realmachine-docker-1"
	// 只收目标实例的 stdout，按行交付，兼容 attach 把一次写入拆成多帧。
	lines := make(chan string, 1)
	var mu sync.Mutex
	var pending []byte
	mgr.SetOutputHandler(func(id, stream string, data []byte) {
		if id != uuid || stream != "stdout" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		pending = append(pending, data...)
		if i := bytes.IndexByte(pending, '\n'); i >= 0 {
			select {
			case lines <- string(pending[:i]):
			default:
			}
			pending = pending[i+1:]
		}
	})

	workDir := t.TempDir()
	spec := CommandSpec{
		UUID:        uuid,
		Name:        "RealMachine Docker",
		Image:       realImage,
		WorkDir:     workDir,
		ProcessType: ProcessTypeDocker,
		// 读 stdin 逐行 echo（验证 stdin→stdout 经 attach 解复用路由）。
		StartCommand: "while read line; do [ \"$line\" = bye ] && exit 0; echo \"GOT:$line\"; done",
		StopCommand:  "bye",
		PortMappings: []PortMapping{
			{ContainerPort: 25565, HostPort: 34567, Protocol: "tcp"},
		},
	}
	mgr.instances[uuid] = &Instance{UUID: uuid, State: StateStopped, strategy: newDockerStrategy(mgr, spec), processType: ProcessTypeDocker}
	d := mgr.instances[uuid].strategy.(*dockerStrategy)

	require.NoError(t, d.Start(context.Background()), "docker 真机启动应成功（拉 alpine + 创建 + attach + start）")
	t.Cleanup(func() { _ = d.Kill() })

	require.Equal(t, StateRunning, d.State())
	require.NotEmpty(t, d.containerID)
	proof, err := VerifyUpgradeEngine(t.Context(), mgr.pidDir, "")
	require.NoError(t, err)
	require.NotEmpty(t, proof)

	// 临时改名，模拟旧 Worker 已退出、业务容器仍在运行。整个过程只操作刚创建的容器 ID。
	engine := d.cli.(engineClient)
	_, err = engine.ContainerRename(t.Context(), d.containerID, client.ContainerRenameOptions{NewName: uuid + "-moved"})
	require.NoError(t, err)
	reloaded := NewManager(mgr.pidDir)
	require.Error(t, reloaded.VerifyDockerWorkDir(t.Context(), uuid, workDir))
	require.Error(t, VerifyOfflineDocker(t.Context(), mgr.pidDir))
	reloaded.instances[uuid] = &Instance{UUID: uuid, State: StateStopped, WorkDir: workDir, processType: ProcessTypeDocker}
	_, release, err := reloaded.BeginWorldBackup(t.Context(), uuid)
	if release != nil {
		release()
	}
	require.ErrorIs(t, err, ErrWorldBackupNotStopped)
	require.Error(t, reloaded.Remove(uuid))
	require.Error(t, reloaded.checkDockerTarget(t.Context(), engine, uuid, workDir, proof, true))
	_, err = engine.ContainerRename(t.Context(), d.containerID, client.ContainerRenameOptions{NewName: d.containerName()})
	require.NoError(t, err)

	// 容器主进程在宿主上应有真实 PID。
	require.Greater(t, d.GetPID(), 0, "应能取到容器主进程宿主 PID")

	// 经 stdin 发一行，容器 echo "GOT:hello" 回来（验证 stdin + stdout 解复用全链路）。
	require.NoError(t, d.SendCommand("hello"))
	select {
	case line := <-lines:
		require.Equal(t, "GOT:hello", line)
	case <-time.After(10 * time.Second):
		t.Fatal("未收到容器回显帧")
	}

	// 验证端口确实发布到宿主（容器 inspect 的 NetworkSettings.Ports）。
	requirePortPublished(t, d, "25565/tcp", "34567")

	// 停止：StopCommand 让 read 循环结束 → 容器退出；ContainerStop 兜底。
	require.NoError(t, d.Stop())
	require.Eventually(t, func() bool { return d.State() == StateStopped }, 40*time.Second, 100*time.Millisecond,
		"Stop 后容器退出，状态应收敛到 STOPPED")

	// Kill 清理容器，确认同名容器不再存在（停/删干净）。
	require.NoError(t, d.Kill())
	requireContainerGone(t, "jianmanager-"+uuid)
	require.NoError(t, mgr.WriteInstanceIndex(mgr.pidDir))
	stopped, err := VerifyUpgradeEngine(t.Context(), mgr.pidDir, "")
	require.NoError(t, err)
	require.Equal(t, proof, stopped, "容器退出后重新预检仍能确认原引擎")
	require.NoError(t, reloaded.VerifyDockerWorkDir(t.Context(), uuid, workDir))
	require.NoError(t, VerifyOfflineDocker(t.Context(), mgr.pidDir))
}

// TestDockerRealMachine_ResourceLimits 真机验证：CPU / 内存限额真实写入 Docker HostConfig，
// 磁盘限额不伪装注入；Docker stats 能读到容器内存上限。
func TestDockerRealMachine_ResourceLimits(t *testing.T) {
	mgr := NewManager(t.TempDir())
	uuid := "realmachine-docker-limits"
	spec := CommandSpec{
		UUID:         uuid,
		Name:         "RealMachine Docker Limits",
		Image:        realImage,
		WorkDir:      t.TempDir(),
		ProcessType:  ProcessTypeDocker,
		StartCommand: "sleep 60",
		CPULimit:     1,
		MemLimitMB:   256,
		DiskLimitMB:  1024,
	}
	mgr.instances[uuid] = &Instance{UUID: uuid, State: StateStopped, strategy: newDockerStrategy(mgr, spec), processType: ProcessTypeDocker}
	d := mgr.instances[uuid].strategy.(*dockerStrategy)

	require.NoError(t, d.Start(context.Background()), "带资源限额的 docker 真机启动应成功")
	t.Cleanup(func() { _ = d.Kill(); requireContainerGone(t, "jianmanager-"+uuid) })

	info, err := d.cli.ContainerInspect(context.Background(), d.containerID)
	require.NoError(t, err)
	require.NotNil(t, info.HostConfig)
	require.Equal(t, int64(1_000_000_000), info.HostConfig.NanoCPUs, "1 核应写入 1e9 NanoCPUs")
	require.Equal(t, int64(256)*1024*1024, info.HostConfig.Memory, "256 MiB 应写入 Memory 字节数")
	// DiskLimitMB 在 bind-mount 工作目录下仅持久化展示，不能假装已通过 HostConfig 强制限制。
	require.Zero(t, info.HostConfig.StorageOpt["size"], "磁盘限额当前不注入 HostConfig.StorageOpt")

	require.Eventually(t, func() bool {
		_, _, limit, ok := d.Stats(context.Background())
		return ok && limit == int64(256)*1024*1024
	}, 10*time.Second, 200*time.Millisecond, "Docker stats 应能读到容器内存上限")
}

// TestDockerRealMachine_ImageManagement 真机跑通镜像管理：列出→拉取→列出含拉取项。
// 不删除（避免误删本机其它用途镜像）；删除路径由 fake 单测覆盖。
func TestDockerRealMachine_ImageManagement(t *testing.T) {
	ctx := context.Background()

	// 列出本机镜像应成功（Docker 可用）。
	before, err := ListDockerImages(ctx)
	require.NoError(t, err, "真机 ListDockerImages 应成功")
	t.Logf("本机镜像数: %d", len(before))

	// 拉取 alpine:3.20（可能已存在，幂等）。
	require.NoError(t, PullDockerImage(ctx, realImage), "真机 PullDockerImage 应成功")

	// 拉取后列表应包含该镜像。
	after, err := ListDockerImages(ctx)
	require.NoError(t, err)
	found := false
	for _, img := range after {
		for _, tag := range img.Tags {
			if tag == realImage {
				found = true
			}
		}
	}
	require.True(t, found, "拉取后镜像列表应含 %s", realImage)
}

// TestDockerRealMachine_CheckAvailable 真机验 CheckDockerAvailable：本机 Docker 可用应返回版本。
func TestDockerRealMachine_CheckAvailable(t *testing.T) {
	version, err := CheckDockerAvailable(context.Background())
	require.NoError(t, err, "本机 Docker 可用，CheckDockerAvailable 应成功")
	require.NotEmpty(t, version, "应返回 Docker Engine 版本")
	t.Logf("Docker Engine 版本: %s", version)
}

func requirePortPublished(t *testing.T, d *dockerStrategy, containerPort, hostPort string) {
	t.Helper()
	info, err := d.cli.ContainerInspect(context.Background(), d.containerID)
	require.NoError(t, err)
	require.NotNil(t, info.NetworkSettings)
	binds, ok := info.NetworkSettings.Ports[mustPort(t, containerPort)]
	require.True(t, ok, "容器端口 %s 应已发布", containerPort)
	require.NotEmpty(t, binds)
	found := false
	for _, b := range binds {
		if b.HostPort == hostPort {
			found = true
		}
	}
	require.True(t, found, "宿主端口 %s 应绑定到容器端口 %s", hostPort, containerPort)
}

func requireContainerGone(t *testing.T, name string) {
	t.Helper()
	cli, err := dockerClientFromEnv()
	require.NoError(t, err)
	defer cli.Close()
	containers, err := cli.ContainerList(context.Background(), client.ContainerListOptions{All: true})
	require.NoError(t, err)
	for _, c := range containers {
		for _, n := range c.Names {
			require.NotEqual(t, name, strings.TrimPrefix(n, "/"), "容器 %s 应已删除", name)
		}
	}
}

// 手工运行的容器没有受管名称或标签。只按新建容器的完整 ID 清理测试资源。
func TestDockerRealMachine_MountedImport(t *testing.T) {
	ctx := t.Context()
	cli, err := dockerClientFromEnv()
	require.NoError(t, err)
	defer cli.Close()
	base := t.TempDir()
	m := NewManager(base)
	target := t.TempDir()
	seedDockerBinding(t, m, cli)
	require.NoError(t, ensureImage(ctx, cli, realImage))
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     &ct.Config{Image: realImage, Cmd: []string{"sleep", "90"}},
		HostConfig: &ct.HostConfig{Mounts: []mount.Mount{{Type: mount.TypeBind, Source: base, Target: "/world"}}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, created.ID)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, cli.ContainerRemove(cleanup, created.ID, client.ContainerRemoveOptions{Force: true}))
	}()
	require.NoError(t, cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}))
	require.Error(t, VerifyOfflineDocker(ctx, base))
	require.False(t, EvaluateStopPreflight(m.SnapshotStop(ctx)).Allowed)
	_, err = VerifyDockerImport(ctx, base, target, "")
	require.Error(t, err)
	require.Error(t, m.VerifyDockerWorkDir(ctx, "example", base))
}
