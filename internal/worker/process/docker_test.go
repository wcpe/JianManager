package process

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	containertypes "github.com/moby/moby/api/types/container"
	imagetypes "github.com/moby/moby/api/types/image"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDockerClient 是 dockerAPI 的测试替身：嵌入接口（未实现方法调用会 panic，
// 但测试只触发被覆盖的方法），仅实现 dockerStrategy 用到的容器/镜像 API。
type fakeDockerClient struct {
	dockerAPI

	mu sync.Mutex

	images []imagetypes.Summary

	onCreate     func()
	createName   string
	createConfig *containertypes.Config
	createHost   *containertypes.HostConfig
	started      bool
	stopped      bool
	killed       bool
	removed      bool
	pulled       []string

	// attachConn 是 ContainerAttach 返回连接的服务器端（容器侧），测试经此读 stdin / 写 stdout。
	attachConn net.Conn
	// waitCh 投递容器退出码；测试控制何时让容器“退出”。
	waitCh chan containertypes.WaitResponse
	// statsJSON 覆盖 ContainerStats 返回的 cgroup 统计原文（空则用默认）。
	statsJSON string
}

func newFakeDockerClient() *fakeDockerClient {
	return &fakeDockerClient{
		waitCh: make(chan containertypes.WaitResponse, 1),
	}
}

func (f *fakeDockerClient) DockerDaemon(context.Context) (string, error) { return "test-engine", nil }

func (f *fakeDockerClient) ImageList(_ context.Context, _ client.ImageListOptions) ([]imagetypes.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.images, nil
}

func (f *fakeDockerClient) ImagePull(_ context.Context, ref string, _ client.ImagePullOptions) error {
	f.mu.Lock()
	f.pulled = append(f.pulled, ref)
	// 拉取后视为本地已具备该镜像。
	tag := ref
	if !strings.Contains(ref, ":") {
		tag = ref + ":latest"
	}
	f.images = append(f.images, imagetypes.Summary{RepoTags: []string{tag}})
	f.mu.Unlock()
	return nil
}

func (f *fakeDockerClient) ContainerList(_ context.Context, _ client.ContainerListOptions) ([]containertypes.Summary, error) {
	return []containertypes.Summary{}, nil
}

func (f *fakeDockerClient) ContainerCreate(_ context.Context, opts client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	name, config, hostConfig := opts.Name, opts.Config, opts.HostConfig
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onCreate != nil {
		f.onCreate()
	}
	f.createName = name
	f.createConfig = config
	f.createHost = hostConfig
	return client.ContainerCreateResult{ID: "fakecontainerid0001"}, nil
}

func (f *fakeDockerClient) ContainerAttach(_ context.Context, _ string, _ client.ContainerAttachOptions) (client.HijackedResponse, error) {
	conn, server := net.Pipe()
	f.mu.Lock()
	f.attachConn = server
	f.mu.Unlock()
	return client.NewHijackedResponse(conn, "application/vnd.docker.multiplexed-stream"), nil
}

func (f *fakeDockerClient) ContainerStart(_ context.Context, _ string, _ client.ContainerStartOptions) error {
	f.mu.Lock()
	f.started = true
	f.mu.Unlock()
	return nil
}

func (f *fakeDockerClient) ContainerStop(_ context.Context, _ string, _ client.ContainerStopOptions) error {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
	f.signalExit(0)
	return nil
}

func (f *fakeDockerClient) ContainerKill(_ context.Context, _ string, _ string) error {
	f.mu.Lock()
	f.killed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeDockerClient) ContainerRemove(_ context.Context, _ string, _ client.ContainerRemoveOptions) error {
	f.mu.Lock()
	f.removed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeDockerClient) ContainerWait(_ context.Context, _ string, _ containertypes.WaitCondition) (<-chan containertypes.WaitResponse, <-chan error) {
	return f.waitCh, make(chan error)
}

func (f *fakeDockerClient) ContainerInspect(_ context.Context, _ string) (containertypes.InspectResponse, error) {
	return containertypes.InspectResponse{
		State: &containertypes.State{Pid: 4242},
	}, nil
}

// statsJSON 是 ContainerStats 返回的 cgroup 统计原文；为空则用一份合理默认。
func (f *fakeDockerClient) statsBody() string {
	f.mu.Lock()
	s := f.statsJSON
	f.mu.Unlock()
	if s != "" {
		return s
	}
	// cpu 增量 5e8 / 系统增量 1e10 ×100 = 5%；usage 200MiB 扣 inactive_file 50MiB = 150MiB。
	return `{
		"cpu_stats":    {"cpu_usage": {"total_usage": 1500000000}, "system_cpu_usage": 20000000000, "online_cpus": 2},
		"precpu_stats": {"cpu_usage": {"total_usage": 1000000000}, "system_cpu_usage": 10000000000, "online_cpus": 2},
		"memory_stats": {"usage": 209715200, "limit": 1073741824, "stats": {"inactive_file": 52428800}}
	}`
}

func (f *fakeDockerClient) ContainerStats(_ context.Context, _ string, _ bool) (client.ContainerStatsResult, error) {
	return client.ContainerStatsResult{
		Body: io.NopCloser(strings.NewReader(f.statsBody())),
	}, nil
}

func (f *fakeDockerClient) Close() error { return nil }

// signalExit 让 fake 容器“退出”，投递退出码到 waitCh（幂等，避免重复关闭）。
func (f *fakeDockerClient) signalExit(code int64) {
	select {
	case f.waitCh <- containertypes.WaitResponse{StatusCode: code}:
	default:
	}
}

// newDockerStrategyWithFake 构造一个注入了 fake 客户端的 docker 策略。
func newDockerStrategyWithFake(mgr *Manager, spec CommandSpec, fake *fakeDockerClient) *dockerStrategy {
	d := newDockerStrategy(mgr, spec)
	d.newClient = func() (dockerAPI, error) { return fake, nil }
	return d
}

// TestDockerStrategy_StartCreatesContainerWithBindAndPorts 验证启动路径：
// 缺镜像→拉取→按 workDir bind-mount + 端口映射创建容器→attach→start。
func TestDockerStrategy_StartCreatesContainerWithBindAndPorts(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	spec := CommandSpec{
		UUID:        "inst-docker-1",
		Name:        "Docker MC",
		Image:       "itzg/minecraft-server:latest",
		WorkDir:     "/host/servers/mc-abc123",
		ProcessType: ProcessTypeDocker,
		PortMappings: []PortMapping{
			{ContainerPort: 25565, HostPort: 25570, Protocol: "tcp"},
			{ContainerPort: 25565, HostPort: 25570, Protocol: "udp"},
		},
		EnvVars: map[string]string{"EULA": "TRUE"},
	}
	d := newDockerStrategyWithFake(mgr, spec, fake)
	// Manager 需登记实例，markStrategyState 等回调才有目标。
	mgr.instances[spec.UUID] = &Instance{UUID: spec.UUID, State: StateStopped, strategy: d, processType: ProcessTypeDocker}

	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	assert.Equal(t, StateRunning, d.State())
	assert.True(t, fake.started, "容器应被启动")
	assert.Equal(t, "jianmanager-inst-docker-1", fake.createName, "容器命名应为 jianmanager-<uuid>")

	// 镜像本地缺失→应触发拉取。
	assert.Equal(t, []string{"itzg/minecraft-server:latest"}, fake.pulled)

	// 工作目录应 bind-mount 到 /data。
	require.Len(t, fake.createHost.Mounts, 1)
	assert.Equal(t, spec.WorkDir, fake.createHost.Mounts[0].Source)
	assert.Equal(t, containerWorkDir, fake.createHost.Mounts[0].Target)

	// 端口映射应发布 tcp + udp 25565→25570。
	assert.Len(t, fake.createHost.PortBindings, 2)
	assert.Contains(t, fake.createConfig.Env, "EULA=TRUE")
}

// TestDockerStrategy_StartInjectsResourceLimits 验证 docker 资源限额注入 HostConfig：
// cpu_limit→NanoCPUs（×1e9）、mem_limit_mb→Memory（×1024×1024）；disk_limit 不注入 HostConfig。
func TestDockerStrategy_StartInjectsResourceLimits(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	spec := CommandSpec{
		UUID:        "inst-reslimit",
		Image:       "x:latest",
		ProcessType: ProcessTypeDocker,
		CPULimit:    1.5,
		MemLimitMB:  2048,
		DiskLimitMB: 10240,
	}
	d := newDockerStrategyWithFake(mgr, spec, fake)
	mgr.instances[spec.UUID] = &Instance{UUID: spec.UUID, State: StateStopped, strategy: d}

	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	// 1.5 核 → 1.5e9 NanoCPUs。
	assert.Equal(t, int64(1_500_000_000), fake.createHost.NanoCPUs, "cpu_limit 应注入 NanoCPUs")
	// 2048 MiB → 字节。
	assert.Equal(t, int64(2048)*1024*1024, fake.createHost.Memory, "mem_limit_mb 应注入 Memory")
}

// TestDockerStrategy_StartNoLimitsLeavesUnset 验证零值限额不注入（0=不限制，沿用 Docker 默认）。
func TestDockerStrategy_StartNoLimitsLeavesUnset(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-nolimit", Image: "x:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-nolimit"] = &Instance{UUID: "inst-nolimit", State: StateStopped, strategy: d}

	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	assert.Zero(t, fake.createHost.NanoCPUs, "未设限额时 NanoCPUs 应为 0")
	assert.Zero(t, fake.createHost.Memory, "未设限额时 Memory 应为 0")
}

// TestDockerStrategy_StartMissingImage 验证缺镜像名时启动失败并置 CRASHED。
func TestDockerStrategy_StartMissingImage(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-noimg", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-noimg"] = &Instance{UUID: "inst-noimg", State: StateStopped, strategy: d}

	err := d.Start(context.Background())
	require.Error(t, err)
	assert.Equal(t, StateCrashed, d.State())
	assert.False(t, fake.started)
}

// TestDockerStrategy_ImageAlreadyPresentSkipsPull 验证本地已有镜像时不拉取。
func TestDockerStrategy_ImageAlreadyPresentSkipsPull(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"itzg/minecraft-server:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-img", Image: "itzg/minecraft-server:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-img"] = &Instance{UUID: "inst-img", State: StateStopped, strategy: d}

	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })
	assert.Empty(t, fake.pulled, "本地已有镜像不应触发拉取")
}

// TestDockerStrategy_OutputDemuxToManager 验证容器多路复用 stdout 被解复用并路由到 Manager 回调。
func TestDockerStrategy_OutputDemuxToManager(t *testing.T) {
	mgr := NewManager(t.TempDir())
	var mu sync.Mutex
	var got string
	mgr.SetOutputHandler(func(_ string, stream string, data []byte) {
		if stream == "stdout" {
			mu.Lock()
			got += string(data)
			mu.Unlock()
		}
	})
	fake := newFakeDockerClient()
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-out", Image: "x:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-out"] = &Instance{UUID: "inst-out", State: StateStopped, strategy: d}
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}

	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	// 容器侧用 stdcopy 帧写一行 stdout。
	payload := []byte("[Server] Done!\n")
	frame := []byte{byte(stdcopy.Stdout), 0, 0, 0}
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(payload)))
	_, err := fake.attachConn.Write(append(frame, payload...))
	require.NoError(t, err)

	assert.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return got == "[Server] Done!\n"
	}, 2*time.Second, 10*time.Millisecond, "stdout 应解复用后路由到 Manager")
}

// TestDockerStrategy_SendCommandWritesStdin 验证 SendCommand 把命令写到容器 stdin（带换行）。
func TestDockerStrategy_SendCommandWritesStdin(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-cmd", Image: "x:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-cmd"] = &Instance{UUID: "inst-cmd", State: StateStopped, strategy: d}
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	readDone := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := fake.attachConn.Read(buf)
		readDone <- string(buf[:n])
	}()
	require.NoError(t, d.SendCommand("say hi"))
	select {
	case line := <-readDone:
		assert.Equal(t, "say hi\n", line)
	case <-time.After(2 * time.Second):
		t.Fatal("超时：stdin 未收到命令")
	}
}

// TestDockerStrategy_GetPID 验证从容器 inspect 取宿主侧 PID。
func TestDockerStrategy_GetPID(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-pid", Image: "x:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-pid"] = &Instance{UUID: "inst-pid", State: StateStopped, strategy: d}
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })
	assert.Equal(t, 4242, d.GetPID())
}

// TestDockerStrategy_StopGraceful 验证 Stop 经 stdin 下发停止命令后 ContainerStop。
func TestDockerStrategy_StopGraceful(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-stop", Image: "x:latest", StopCommand: "stop", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-stop"] = &Instance{UUID: "inst-stop", State: StateStopped, strategy: d}
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	// 排空容器侧 stdin（Stop 会写停止命令）以免 SendCommand 在 net.Pipe 上阻塞。
	go func() {
		buf := make([]byte, 64)
		_, _ = fake.attachConn.Read(buf)
	}()

	require.NoError(t, d.Stop())
	assert.True(t, fake.stopped, "应调用 ContainerStop")
	// Stop 返回后策略为 STOPPING（与 direct 策略一致，最终 STOPPED 由 waitLoop 在容器退出后落定）。
	// fake 的 ContainerStop 触发退出码，waitLoop 据此把状态收敛到 STOPPED。
	assert.Eventually(t, func() bool { return d.State() == StateStopped }, 2*time.Second, 10*time.Millisecond,
		"容器退出后状态应收敛到 STOPPED")
}

// TestDockerStrategy_KillNoSpuriousCrash 复现并守护 #5：强杀（含 STARTING/RUNNING 中强停）时，
// Kill 须先把策略状态置为 Stopping，使并发的 waitLoop 把容器退出视为正常停止而非崩溃。
// 修复前 Kill 不改状态，waitLoop 见 state==Running 会误标 CRASHED，前端「点停止反而变成崩溃」。
func TestDockerStrategy_KillNoSpuriousCrash(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-kill", Image: "x:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-kill"] = &Instance{UUID: "inst-kill", State: StateRunning, strategy: d}
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	require.NoError(t, d.Kill())
	// 模拟容器被杀后退出（ContainerWait 返回退出码）。
	fake.signalExit(137)

	assert.Eventually(t, func() bool { return d.State() == StateStopped }, 2*time.Second, 10*time.Millisecond,
		"强杀后容器退出应收敛到 STOPPED 而非 CRASHED")
	assert.NotEqual(t, StateCrashed, d.State(), "强杀不得被误标为崩溃")
}

// TestDockerStrategy_Stats 验证经 Engine API 采集容器 CPU%/内存（#6）：
// 用一份已知 cgroup 统计，校验 CPU% 与扣缓存后的内存换算。
func TestDockerStrategy_Stats(t *testing.T) {
	mgr := NewManager(t.TempDir())
	fake := newFakeDockerClient()
	fake.images = []imagetypes.Summary{{RepoTags: []string{"x:latest"}}}
	d := newDockerStrategyWithFake(mgr, CommandSpec{UUID: "inst-stats", Image: "x:latest", ProcessType: ProcessTypeDocker}, fake)
	mgr.instances["inst-stats"] = &Instance{UUID: "inst-stats", State: StateRunning, strategy: d}
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() { _ = d.Close() })

	cpu, mem, limit, ok := d.Stats(context.Background())
	require.True(t, ok, "运行中的 docker 实例应能采到指标")
	// cpuDelta=5e8, sysDelta=1e10, 占整机容量 5%，不再乘以核数。
	assert.InDelta(t, 5.0, cpu, 0.01)
	// usage 200MiB 扣 inactive_file 50MiB = 150MiB。
	assert.Equal(t, int64(150*1024*1024), mem)
	assert.Equal(t, int64(1024*1024*1024), limit)

	// 非运行态应返回 ok=false（回退 OS 进程内存路径）。Kill 不写 stdin，置 Stopping 即可。
	require.NoError(t, d.Kill())
	_, _, _, ok = d.Stats(context.Background())
	assert.False(t, ok, "非运行态应返回 ok=false")
}

func TestDockerCPUPercentUsesTotalCapacity(t *testing.T) {
	var s containertypes.StatsResponse
	s.CPUStats.OnlineCPUs = 8
	s.CPUStats.SystemUsage = 1600
	s.CPUStats.CPUUsage.TotalUsage = 200
	require.Equal(t, -1.0, dockerCPUPercent(&s), "未预热不能冒充空闲")
	s.PreCPUStats.SystemUsage = 800
	s.PreCPUStats.CPUUsage.TotalUsage = 100
	require.Equal(t, 12.5, dockerCPUPercent(&s), "八核中占满一核")
	s.PreCPUStats.CPUUsage.TotalUsage = 200
	require.Zero(t, dockerCPUPercent(&s), "真实空闲必须保留")
	s.PreCPUStats.CPUUsage.TotalUsage = 201
	require.Equal(t, -1.0, dockerCPUPercent(&s), "计数器回退")
}

// TestPortConfig 验证端口映射转 Docker ExposedPorts/PortBindings。
func TestPortConfig(t *testing.T) {
	exposed, bindings := portConfig([]PortMapping{
		{ContainerPort: 25565, HostPort: 25570, Protocol: "tcp"},
		{ContainerPort: 25565, HostPort: 25570, Protocol: "udp"},
		{ContainerPort: 0, HostPort: 1}, // 非法，跳过
		{ContainerPort: 19132, HostPort: 19140},
	})
	assert.Len(t, exposed, 3)
	assert.Len(t, bindings, 3)
	for port, binds := range bindings {
		require.Len(t, binds, 1)
		assert.NotEmpty(t, binds[0].HostPort)
		assert.NotEmpty(t, port.Port())
	}
}

// TestApplyResourceLimits 验证 CPU/内存限额到 HostConfig 的换算。
func TestApplyResourceLimits(t *testing.T) {
	tests := []struct {
		name         string
		cpu          float64
		memMB        int64
		wantNanoCPUs int64
		wantMemory   int64
	}{
		{"both set", 2, 1024, 2_000_000_000, 1024 * 1024 * 1024},
		{"fractional cpu", 0.5, 512, 500_000_000, 512 * 1024 * 1024},
		{"only cpu", 1, 0, 1_000_000_000, 0},
		{"only mem", 0, 256, 0, 256 * 1024 * 1024},
		{"none", 0, 0, 0, 0},
		{"negative ignored", -1, -1, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hostCfg := &containertypes.HostConfig{}
			applyResourceLimits(hostCfg, tt.cpu, tt.memMB)
			assert.Equal(t, tt.wantNanoCPUs, hostCfg.NanoCPUs)
			assert.Equal(t, tt.wantMemory, hostCfg.Memory)
		})
	}
}

// TestImagePresent 验证本地镜像命中判断（含自动补 :latest）。
func TestImagePresent(t *testing.T) {
	images := []imagetypes.Summary{
		{RepoTags: []string{"itzg/minecraft-server:latest"}},
		{RepoTags: []string{"alpine:3.20"}},
	}
	assert.True(t, imagePresent(images, "itzg/minecraft-server:latest"))
	assert.True(t, imagePresent(images, "itzg/minecraft-server")) // 自动补 :latest
	assert.True(t, imagePresent(images, "alpine:3.20"))
	assert.False(t, imagePresent(images, "alpine:3.19"))
	assert.False(t, imagePresent(images, "nginx"))
}

// TestDockerEnv 验证环境变量转 KEY=VALUE 列表。
func TestDockerEnv(t *testing.T) {
	out := dockerEnv(map[string]string{"A": "1", "B": "2"})
	assert.ElementsMatch(t, []string{"A=1", "B=2"}, out)
	assert.Empty(t, dockerEnv(nil))
}

type dockerReceiptClient struct {
	*fakeDockerClient
	onStart     func()
	items       []containertypes.Summary
	uncertain   bool
	failedReads int
	removeErr   error
	force       bool
	created     int
}

func (f *dockerReceiptClient) ContainerStart(context.Context, string, client.ContainerStartOptions) error {
	f.created++
	if f.onStart != nil {
		f.onStart()
		return context.DeadlineExceeded
	}
	return nil
}

func (f *dockerReceiptClient) ContainerInspect(ctx context.Context, id string) (containertypes.InspectResponse, error) {
	if err := ctx.Err(); err != nil {
		return containertypes.InspectResponse{}, err
	}
	if f.failedReads > 0 {
		f.failedReads--
		return containertypes.InspectResponse{}, errors.New("first check unavailable")
	}
	if id == "old-container" && len(f.items) > 0 {
		c := f.items[0]
		return containertypes.InspectResponse{ID: c.ID, Name: c.Names[0],
			Config:     &containertypes.Config{Labels: c.Labels},
			State:      &containertypes.State{Status: c.State},
			HostConfig: &containertypes.HostConfig{RestartPolicy: containertypes.RestartPolicy{Name: containertypes.RestartPolicyDisabled}},
		}, nil
	}
	if f.uncertain || id != "fakecontainerid0001" {
		return containertypes.InspectResponse{}, errors.New("no reply")
	}
	return containertypes.InspectResponse{State: &containertypes.State{Running: true, Pid: 4242}}, nil
}

func (f *dockerReceiptClient) ContainerList(context.Context, client.ContainerListOptions) ([]containertypes.Summary, error) {
	return append([]containertypes.Summary{}, f.items...), nil
}

func (f *dockerReceiptClient) ContainerRemove(ctx context.Context, id string, opts client.ContainerRemoveOptions) error {
	f.force = opts.Force
	if f.removeErr != nil {
		return f.removeErr
	}
	return f.fakeDockerClient.ContainerRemove(ctx, id, opts)
}

func prepareReceiptDocker(t *testing.T) (*Manager, *dockerStrategy, *dockerReceiptClient) {
	t.Helper()
	m := NewManager(t.TempDir())
	// 回执丢失测试只模拟容器，不依赖当前宿主的空闲内存。
	m.SetMemReader(func() (int64, int64, error) { return 8192, 16384, nil })
	f := &dockerReceiptClient{fakeDockerClient: newFakeDockerClient()}
	d := newDockerStrategy(m, CommandSpec{UUID: "container-test", Image: "example:latest", ProcessType: ProcessTypeDocker})
	d.newClient = func() (dockerAPI, error) { return f, nil }
	m.instances[d.spec.UUID] = &Instance{UUID: d.spec.UUID, Name: "test", State: StateStopped, processType: ProcessTypeDocker, strategy: d}
	t.Cleanup(func() {
		_ = d.Close()
		f.signalExit(0)
		if f.attachConn != nil {
			_ = f.attachConn.Close()
		}
		d.wg.Wait()
		// 心跳复核触发的清单写入由 Manager 管理，策略退出后仍可能在使用临时目录。
		require.True(t, m.waitInstanceIndexIdle(3*time.Second), "等待实例清单写入结束超时")
	})
	return m, d, f
}

func TestDockerReceiptLostAfterLaunch(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "next-heartbeat"}[delayed], func(t *testing.T) {
			m, d, f := prepareReceiptDocker(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.onStart = cancel
			f.uncertain = delayed
			err := m.StartContext(ctx, d.spec.UUID)
			if delayed {
				require.Error(t, err)
				state, _, inspectErr := m.InspectLifecycle(d.spec.UUID)
				require.NoError(t, inspectErr)
				require.Equal(t, StateStarting, state)
				require.Error(t, m.Start(d.spec.UUID), "未确认时不能重复启动")
				f.uncertain = false
			} else {
				require.NoError(t, err)
			}
			got := m.GetAllInstanceStates()
			require.Len(t, got, 1)
			require.Equal(t, "RUNNING", got[0].State)
			require.Equal(t, 4242, got[0].PID)
			require.Equal(t, 1, f.created)
			require.False(t, f.removed)
			if delayed {
				require.True(t, m.waitInstanceIndexIdle(3*time.Second), "心跳复核后未完成清单刷新")
				raw, err := os.ReadFile(filepath.Join(m.serversDir, InstanceIndexFilename))
				require.NoError(t, err)
				var index InstanceIndex
				require.NoError(t, json.Unmarshal(raw, &index))
				require.Len(t, index.Instances, 1)
				require.Equal(t, d.spec.UUID, index.Instances[0].UUID)
				require.Equal(t, got[0].State, index.Instances[0].State)
			}
			require.NoError(t, f.attachConn.SetDeadline(time.Now().Add(2*time.Second)))
			sent := make(chan error, 1)
			go func() { sent <- d.SendCommand("status") }()
			buf := make([]byte, 32)
			n, err := f.attachConn.Read(buf)
			require.NoError(t, err)
			require.NoError(t, <-sent)
			require.Equal(t, "status\n", string(buf[:n]))
		})
	}
}

func TestDockerStartKeepsActiveOrUnrelatedContainer(t *testing.T) {
	for _, tc := range []struct {
		name, state, owner string
		restart            bool
	}{
		{"active", "running", "container-test", false},
		{"unknown", "exited", "", false},
		{"other", "exited", "other-instance", false},
		{"retired", "exited", "container-test", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d, f := prepareReceiptDocker(t)
			labels := map[string]string{}
			if tc.owner != "" {
				labels[containerManagedLabelKey] = containerManagedLabelValue
				labels[containerInstanceLabelKey] = tc.owner
			}
			f.items = []containertypes.Summary{{ID: "old-container", Names: []string{"/" + d.containerName()}, State: containertypes.ContainerState(tc.state), Labels: labels}}
			err := m.Start(d.spec.UUID)
			if tc.restart {
				require.NoError(t, err)
				require.True(t, f.removed)
			} else {
				require.Error(t, err)
				require.False(t, f.removed)
				require.Empty(t, f.createName)
			}
			require.False(t, f.force)
		})
	}
}

func TestDockerKillFailureKeepsHandle(t *testing.T) {
	m, d, f := prepareReceiptDocker(t)
	require.NoError(t, m.Start(d.spec.UUID))
	f.removeErr = errors.New("no removal receipt")
	require.ErrorIs(t, m.Kill(d.spec.UUID), f.removeErr)
	require.Same(t, d, m.instances[d.spec.UUID].strategy)
	require.Equal(t, StateRunning, m.instances[d.spec.UUID].State)
	f.removeErr = nil
	require.NoError(t, m.Kill(d.spec.UUID))
	require.Equal(t, StateStopped, m.instances[d.spec.UUID].State)
}

func TestDockerReceiptRecheckedBeforeReportingFailure(t *testing.T) {
	m, d, f := prepareReceiptDocker(t)
	f.onStart = func() {}
	f.failedReads = 1
	require.NoError(t, m.Start(d.spec.UUID))
	require.Equal(t, StateRunning, d.State())
	require.Equal(t, 1, f.created)
}

func TestDockerRemovalWithoutHandleRequiresEngineEvidence(t *testing.T) {
	// 指向未监听的回环端口，不能访问主机上的 Docker。
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:0")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	m := NewManager(t.TempDir())
	inst := &Instance{UUID: "unconfirmed", Name: "unconfirmed", State: StateStopped, processType: ProcessTypeDocker}
	m.instances[inst.UUID] = inst
	require.Error(t, m.Kill(inst.UUID))
	require.Error(t, m.Remove(inst.UUID))
	require.Same(t, inst, m.instances[inst.UUID])
}

func TestDockerDelayedExitCannotCloseReplacement(t *testing.T) {
	_, d, _ := prepareReceiptDocker(t)
	old := newFakeDockerClient()
	old.signalExit(137)
	d.state = StateRunning
	d.containerID = "new-generation"
	d.wg.Add(1)
	d.waitLoop(old, "old-generation")
	require.Equal(t, StateRunning, d.State())
}

type initialEngine struct {
	*fakeDockerClient
	id   string
	fail string
}

func (f *initialEngine) DockerDaemon(context.Context) (string, error) { return f.id, nil }

func (f *initialEngine) ImageList(ctx context.Context, opts client.ImageListOptions) ([]imagetypes.Summary, error) {
	if f.fail == "list" {
		return nil, errors.New("image list failed")
	}
	return f.fakeDockerClient.ImageList(ctx, opts)
}

func (f *initialEngine) ContainerStart(ctx context.Context, id string, opts client.ContainerStartOptions) error {
	if f.fail == "start" {
		return errors.New("start failed")
	}
	return f.fakeDockerClient.ContainerStart(ctx, id, opts)
}

func (f *initialEngine) ContainerInspect(ctx context.Context, id string) (containertypes.InspectResponse, error) {
	if f.fail == "start" {
		return containertypes.InspectResponse{ID: id, State: &containertypes.State{Status: "created"}}, nil
	}
	return f.fakeDockerClient.ContainerInspect(ctx, id)
}

func TestDockerFirstBindingRetry(t *testing.T) {
	for _, fail := range []string{"list", "start"} {
		t.Run(fail, func(t *testing.T) {
			dir := t.TempDir()
			m := NewManager(dir)
			m.instances["sample"] = &Instance{UUID: "sample", State: StateStopped, processType: ProcessTypeDocker}
			require.NoError(t, m.WriteInstanceIndex(dir))
			d := newDockerStrategy(m, CommandSpec{UUID: "sample", Image: "example:1"})
			wrong := &initialEngine{newFakeDockerClient(), "unintended", fail}
			d.cli = wrong
			require.ErrorContains(t, d.Start(t.Context()), fail+" failed")
			require.NoFileExists(t, filepath.Join(dir, DockerBindingFile))
			require.NoFileExists(t, filepath.Join(dir, dockerRunName("fakecontainerid0001")))
			if wrong.attachConn != nil {
				require.NoError(t, wrong.attachConn.Close())
			}
			correct := &initialEngine{newFakeDockerClient(), "original", ""}
			d.cli = correct
			t.Cleanup(func() {
				_ = d.Close()
				correct.signalExit(0)
				if correct.attachConn != nil {
					_ = correct.attachConn.Close()
				}
				d.wg.Wait()
			})
			require.NoError(t, d.Start(t.Context()))
			expected, err := m.dockerBinding(t.Context(), correct, "")
			require.NoError(t, err)
			actual, err := m.readDockerBinding()
			require.NoError(t, err)
			require.Equal(t, expected, actual)
			_, err = m.dockerStartProof(t.Context(), wrong)
			require.ErrorIs(t, err, errDockerBinding)
		})
	}
}

func TestDockerFirstBindingKeepsUnconfirmedHistory(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	path := filepath.Join(dir, InstanceIndexFilename)
	data := []byte(`{"instances":[{"uuid":"sample","state":"STOPPED","processType":"docker"}]}`)
	require.NoError(t, os.WriteFile(path, data, 0600))
	require.ErrorIs(t, m.WriteInstanceIndex(dir), errDockerUnbound)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, raw)
	cli := newFakeDockerClient()
	d := newDockerStrategyWithFake(m, CommandSpec{UUID: "sample", Image: "example"}, cli)
	require.ErrorIs(t, d.Start(t.Context()), errDockerUnbound)
	require.Empty(t, cli.pulled)
	require.NoFileExists(t, filepath.Join(dir, DockerBindingFile))
	require.NoError(t, os.Remove(path))
	require.NoError(t, m.saveDockerRun("prior", "running", dockerDigest("other")))
	require.ErrorIs(t, d.Start(t.Context()), errDockerBinding)
	require.NoFileExists(t, filepath.Join(dir, DockerBindingFile))
	require.NoError(t, d.Close())
}
