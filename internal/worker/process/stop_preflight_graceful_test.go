package process

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	containertypes "github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/require"
)

// 辅助进程只响应自定义停服命令，落盘后才退出。强杀、信号和默认 stop 都无法通过。
func TestManagedStopHelper(t *testing.T) {
	if os.Getenv("JM_TEST_MANAGED_STOP") == "" {
		return
	}
	if os.Getenv("JM_TEST_MANAGED_STOP") == "late-child" {
		require.NoError(t, os.WriteFile("alive", nil, 0600))
		require.Eventually(t, func() bool {
			_, err := os.Stat("release")
			return err == nil
		}, 30*time.Second, 20*time.Millisecond)
		require.NoError(t, os.WriteFile("released", nil, 0600))
		return
	}
	if os.Getenv("JM_TEST_MANAGED_STOP") == "late-parent" {
		require.NoError(t, os.WriteFile("ready", nil, 0600))
	}
	if os.Getenv("JM_TEST_MANAGED_STOP") == "wrapper" {
		child := exec.Command(os.Args[0], "-test.run=^TestManagedStopHelper$")
		child.Env = append(os.Environ(), "JM_TEST_MANAGED_STOP=child")
		child.Stdin = os.Stdin
		require.NoError(t, child.Start())
		require.NoError(t, os.WriteFile("child", []byte(strconv.Itoa(child.Process.Pid)), 0600))
		require.NoError(t, child.Wait())
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		if scanner.Text() == "end" {
			if os.Getenv("JM_TEST_MANAGED_STOP") == "late-parent" {
				// 关服后才创建子进程，且不继承标准流。外层命令 Wait 可先于子进程完成。
				child := exec.Command(os.Args[0], "-test.run=^TestManagedStopHelper$")
				child.Env = append(os.Environ(), "JM_TEST_MANAGED_STOP=late-child")
				require.NoError(t, child.Start())
				require.NoError(t, child.Process.Release())
			}
			require.NoError(t, os.WriteFile("saved", []byte("ok"), 0600))
			return
		}
	}
}

func TestManagedStopDirectTracksLateChild(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("此平台不提供受管进程树核验")
	}
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	t.Setenv("JM_TEST_MANAGED_STOP", "late-parent")
	dir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	spec := CommandSpec{UUID: "direct-late", WorkDir: dir, StopCommand: "end",
		StartCommand: `"` + exe + `" -test.run=TestManagedStopHelper$`}
	if runtime.GOOS == "windows" {
		t.Setenv("JM_TEST_STOP_HELPER_EXE", `"`+exe+`"`)
		spec.StartCommand = `%JM_TEST_STOP_HELPER_EXE% -test.run=TestManagedStopHelper$`
	}
	d := newDirectStrategy(NewManager(dir), spec)
	require.NoError(t, d.Start(t.Context()))
	exists := func(file string) bool {
		_, err := os.Stat(filepath.Join(dir, file))
		return err == nil
	}
	t.Cleanup(func() {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0600))
		if exists("saved") {
			require.Eventually(t, func() bool { return exists("released") }, 10*time.Second, 20*time.Millisecond)
		}
		_ = d.Kill()
		_ = d.Close()
		d.wg.Wait()
	})
	require.Eventually(t, func() bool { return exists("ready") }, 10*time.Second, 20*time.Millisecond)
	target := StopTargetEvidence{ID: spec.UUID, Active: true, ProcessType: ProcessTypeDirect}
	require.True(t, inspectManagedProcess(t.Context(), d, &target))
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	err = stopManagedProcess(ctx, d, &target)
	require.Eventually(t, func() bool { return exists("alive") && exists("saved") }, 10*time.Second, 20*time.Millisecond)
	require.Equal(t, StateStopped, d.State())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, target.GracefulStopRequested)
	require.False(t, target.ExitVerified)
	target.Active = false
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	require.ErrorContains(t, d.Start(t.Context()), "上一代进程组")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0600))
	require.Eventually(t, func() bool {
		return exists("released") && inspectManagedProcess(t.Context(), d, &target)
	}, 10*time.Second, 50*time.Millisecond)
}

// 非受管进程沿用普通启动和标准输入，不依赖 Windows Job 支持。
func TestDirectUnmanagedCommand(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagedStopHelper$")
	cmd.Env = append(os.Environ(), "JM_TEST_MANAGED_STOP=child")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("end\n")
	group, err := startDirectProcess(cmd, false)
	require.NoError(t, err)
	require.NoError(t, cmd.Wait())
	require.Zero(t, group)
	require.FileExists(t, filepath.Join(cmd.Dir, "saved"))
}

func TestManagedStopDirect(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("此平台不提供受管进程树核验")
	}
	dir := t.TempDir()
	spec := CommandSpec{UUID: "direct-a", WorkDir: dir, StopCommand: "end"}
	d := newDirectStrategy(NewManager(dir), spec)
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagedStopHelper$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "JM_TEST_MANAGED_STOP=wrapper")
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	d.group, err = startDirectProcess(cmd, true)
	require.NoError(t, err)
	d.cmd, d.stdin, d.state, d.startedAt = cmd, stdin, StateRunning, time.Now()
	d.exited = make(chan struct{})
	d.wg.Add(1)
	go d.waitLoop(cmd, d.exited)
	t.Cleanup(func() {
		_ = stdin.Close()
		d.wg.Wait()
	})

	target := StopTargetEvidence{ID: spec.UUID, Active: true, ProcessType: ProcessTypeDirect}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	var childPID int
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(dir + "/child")
		if err != nil {
			return false
		}
		childPID, err = strconv.Atoi(string(raw))
		return err == nil && childPID > 0
	}, 30*time.Second, 25*time.Millisecond)
	require.True(t, inspectManagedProcess(ctx, d, &target))
	require.Contains(t, target.ChildPIDs, childPID)
	require.Equal(t, cmd.Process.Pid, target.PID)
	changed := target
	changed.Generation = "old"
	require.ErrorIs(t, stopManagedProcess(ctx, d, &changed), errManagedTargetChanged)
	changed = target
	changed.ChildPIDs = []int{os.Getpid()}
	require.Error(t, stopManagedProcess(ctx, d, &changed))
	require.Equal(t, StateRunning, d.State())
	require.NoError(t, stopManagedProcess(ctx, d, &target))
	require.True(t, target.GracefulStopRequested && target.ExitVerified)
	require.FileExists(t, dir+"/saved")
	require.Equal(t, StateStopped, d.State())
	target.Active = false
	require.True(t, inspectManagedProcess(ctx, d, &target))
}

type managedTestDocker struct {
	*fakeDockerClient
	restart       containertypes.RestartPolicyMode
	wrongOwner    bool
	refuseInspect bool
	missing       bool
	failed        bool
	inspected     []string
}

func (f *managedTestDocker) ContainerInspect(_ context.Context, id string) (containertypes.InspectResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inspected = append(f.inspected, id)
	if f.missing {
		return containertypes.InspectResponse{}, errdefs.ErrNotFound
	}
	if f.refuseInspect {
		return containertypes.InspectResponse{}, fmt.Errorf("unavailable")
	}
	uuid := "docker-a"
	if f.wrongOwner {
		uuid = "other"
	}
	state := &containertypes.State{Running: true, Status: "running", Pid: 1234, StartedAt: "2026-01-01T01:02:03Z"}
	if !f.started {
		state.Running, state.Status, state.Pid = false, "exited", 0
		if f.failed {
			state.ExitCode = 1
		}
	}
	return containertypes.InspectResponse{
		ID: "fakecontainerid0001", Name: "/" + containerNamePrefix + "docker-a",
		State:      state,
		HostConfig: &containertypes.HostConfig{RestartPolicy: containertypes.RestartPolicy{Name: f.restart}},
		Config:     &containertypes.Config{OpenStdin: true, AttachStdin: true, Labels: map[string]string{containerManagedLabelKey: containerManagedLabelValue, containerInstanceLabelKey: uuid}},
	}, nil
}

func TestManagedStopRejectsUnverifiedTarget(t *testing.T) {
	target := StopTargetEvidence{ID: "direct-a", Active: true, ProcessType: ProcessTypeDirect}
	d := newDirectStrategy(NewManager(t.TempDir()), CommandSpec{UUID: target.ID})
	require.False(t, inspectManagedProcess(t.Context(), nil, &target))
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	target.ID = "different"
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	target.ProcessType = ProcessTypeDocker
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	target.ProcessType = ProcessTypeDaemon
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, inspectManagedProcess(cancelled, d, &target))
}

func TestManagedStopDockerStatic(t *testing.T) {
	fake := &managedTestDocker{fakeDockerClient: newFakeDockerClient(), restart: containertypes.RestartPolicyDisabled}
	d := newDockerStrategy(NewManager(t.TempDir()), CommandSpec{UUID: "docker-a"})
	d.cli = fake
	target := StopTargetEvidence{ID: "docker-a", ProcessType: ProcessTypeDocker}
	fake.started = true
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	fake.started = false
	require.True(t, inspectManagedProcess(t.Context(), d, &target))
	fake.missing = true
	require.True(t, inspectManagedProcess(t.Context(), d, &target))
	require.Equal(t, containerNamePrefix+target.ID, fake.inspected[2])
	d.containerID = "fakecontainerid0001"
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	d.state = StateStopping
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
	target.Active = true
	require.False(t, inspectManagedProcess(t.Context(), d, &target))
}

func TestManagedStopDocker(t *testing.T) {
	for _, outcome := range []string{"verified", "timeout", "unknown", "failed", "blocked"} {
		t.Run(outcome, func(t *testing.T) {
			fake := &managedTestDocker{fakeDockerClient: newFakeDockerClient(), restart: containertypes.RestartPolicyDisabled}
			d := newDockerStrategy(NewManager(t.TempDir()), CommandSpec{UUID: "docker-a", Image: "example", StopCommand: "end"})
			d.cli = fake
			require.NoError(t, d.Start(t.Context()))
			t.Cleanup(func() {
				fake.signalExit(0)
				_ = fake.attachConn.Close()
				d.wg.Wait()
				_ = d.Close()
			})
			target := StopTargetEvidence{ID: "docker-a", Active: true, ProcessType: ProcessTypeDocker}
			fake.wrongOwner = true
			require.False(t, inspectManagedProcess(t.Context(), d, &target))
			fake.wrongOwner = false
			fake.restart = containertypes.RestartPolicyAlways
			require.False(t, inspectManagedProcess(t.Context(), d, &target))
			fake.restart = containertypes.RestartPolicyDisabled
			require.True(t, inspectManagedProcess(t.Context(), d, &target))
			require.Equal(t, d.containerID, target.ContainerID)
			changed := target
			changed.Generation = "old"
			require.ErrorIs(t, stopManagedProcess(t.Context(), d, &changed), errManagedTargetChanged)
			changed = target
			changed.ContainerID = "stale-id"
			require.Error(t, stopManagedProcess(t.Context(), d, &changed))
			require.Equal(t, StateRunning, d.State())

			if outcome == "blocked" {
				// 没有读端消费命令，确认 IPC 超时也能取消卡住的写操作。
				ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
				defer cancel()
				require.Error(t, stopManagedProcess(ctx, d, &target))
				require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
				require.False(t, target.GracefulStopRequested || target.ContainerStopped)
				return
			}
			received := make(chan string, 1)
			go func() {
				line, _ := bufio.NewReader(fake.attachConn).ReadString('\n')
				received <- line
				if outcome != "timeout" {
					fake.mu.Lock()
					fake.started = false
					fake.refuseInspect = outcome == "unknown"
					fake.failed = outcome == "failed"
					fake.mu.Unlock()
					fake.signalExit(0)
				}
			}()
			budget := 3 * time.Second
			if outcome == "timeout" {
				budget = 250 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			inst := &Instance{UUID: target.ID, State: StateRunning, processType: ProcessTypeDocker, strategy: d}
			d.mgr.instances[target.ID] = inst
			d.mgr.SetManagedStopping(true)
			target, err := d.mgr.StopManagedTarget(ctx, target)
			select {
			case line := <-received:
				require.Equal(t, "end\n", line)
			case <-time.After(time.Second):
				t.Fatal("未发送配置的停止命令")
			}
			require.True(t, target.GracefulStopRequested)
			if outcome == "verified" {
				require.NoError(t, err)
				require.True(t, target.ContainerStopped)
				require.Equal(t, StateStopped, inst.State)
				d.mgr.indexMu.Lock()
				pending := d.mgr.indexDone != nil
				d.mgr.indexMu.Unlock()
				require.False(t, pending, "确认停机返回前应已完成清单写入")
			} else {
				require.Error(t, err)
				require.False(t, target.ContainerStopped)
				require.Equal(t, StateStopping, inst.State)
				require.NotEmpty(t, inst.stopFailure)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			for _, id := range fake.inspected {
				require.Equal(t, d.containerID, id)
			}
			require.False(t, fake.stopped || fake.killed || fake.removed)
		})
	}
}
