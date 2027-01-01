package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	containertypes "github.com/moby/moby/api/types/container"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// 受管停机只信任本代策略持有的输入通道。普通 Stop 在 Windows 或 Docker 超时后
// 可能强杀进程，不能用于已承诺先落盘、失败时保留现场的本机管理操作。
func inspectManagedProcess(ctx context.Context, strategy IProcessCommand, target *StopTargetEvidence) bool {
	target.ContainerStopped, target.ExitVerified = false, false
	if ctx.Err() != nil || target.ID == "" {
		return false
	}
	switch target.ProcessType {
	case ProcessTypeDirect:
		d, ok := strategy.(*directStrategy)
		if !ok || d == nil {
			return false
		}
		d.mu.Lock()
		state, cmd, started, stdin, closed := d.state, d.cmd, d.startedAt, d.stdin, d.closed
		tracked := d.group != 0
		exited := !target.Active && cmd == nil && !closed && d.groupDrainedLocked()
		d.mu.Unlock()
		if d.spec.UUID != target.ID {
			return false
		}
		if !target.Active {
			target.ExitVerified = exited && (state == StateStopped || state == StateCrashed)
			return target.ExitVerified
		}
		if state != StateRunning || closed || !tracked || cmd == nil || cmd.Process == nil || started.IsZero() || stdin == nil {
			return false
		}
		target.PID = cmd.Process.Pid
		target.Generation = started.UTC().Format(time.RFC3339Nano)
		children, ok := managedChildPIDs(ctx, target.PID)
		if !ok {
			return false
		}
		target.ChildPIDs = children
		for _, pid := range append([]int{target.PID}, children...) {
			alive, err := daemon.ProbePID(pid)
			if err != nil || !alive || ctx.Err() != nil {
				return false
			}
		}
		return d.GetPID() == target.PID && d.State() == StateRunning
	case ProcessTypeDocker:
		d, ok := strategy.(*dockerStrategy)
		if strategy == nil && !target.Active {
			d = newDockerStrategy(nil, CommandSpec{UUID: target.ID})
		} else if !ok || d == nil || d.spec.UUID != target.ID {
			return false
		}
		return inspectManagedDocker(ctx, d, target)
	default:
		return false
	}
}

func inspectManagedDocker(ctx context.Context, d *dockerStrategy, target *StopTargetEvidence) bool {
	d.mu.Lock()
	cli, id, state, proof := d.cli, d.containerID, d.state, d.engineProof
	attached := d.attach != nil && d.attach.Conn != nil && !d.closed
	d.mu.Unlock()
	if target.Active && (state != StateRunning || !attached || id == "" || cli == nil) {
		return false
	}
	if !target.Active && state != StateStopped && state != StateCrashed {
		return false
	}
	// Worker 重启后可能只重建了静态登记，不能从缺失的策略推断容器已退出。
	if cli == nil {
		var err error
		cli, err = dockerClientFromEnv()
		if err != nil {
			return false
		}
		defer cli.Close()
	}
	ref := id
	if ref == "" {
		ref = d.containerName()
	}
	if proof != "" && d.mgr.recheckDockerEngine(ctx, cli, proof) != nil {
		return false
	}
	info, err := cli.ContainerInspect(ctx, ref)
	if id == "" && errdefs.IsNotFound(err) && ctx.Err() == nil {
		target.ContainerStopped = true
		return true
	}
	if err != nil || info.ID == "" || (id != "" && info.ID != id) ||
		strings.TrimPrefix(info.Name, "/") != d.containerName() || info.Config == nil ||
		info.Config.Labels[containerManagedLabelKey] != containerManagedLabelValue ||
		info.Config.Labels[containerInstanceLabelKey] != target.ID ||
		info.HostConfig == nil || info.HostConfig.RestartPolicy.Name != containertypes.RestartPolicyDisabled {
		return false
	}
	s := info.State
	if s == nil || s.Paused || s.Dead || s.Restarting || ctx.Err() != nil {
		return false
	}
	target.ContainerID, target.PID, target.Generation = info.ID, s.Pid, s.StartedAt
	if target.Active {
		return info.Config.OpenStdin && info.Config.AttachStdin && s.Running && s.Status == "running" && s.Pid > 0 && s.StartedAt != ""
	}
	if target.GracefulStopRequested && (s.Status != "exited" || s.ExitCode != 0 || s.OOMKilled || s.Error != "") {
		return false
	}
	target.ContainerStopped = !s.Running && s.Pid == 0 && (s.Status == "exited" || s.Status == "created")
	return target.ContainerStopped
}

var errManagedTargetChanged = errors.New("实例运行状态或身份已变化，请重新预检")

// 调用者持有实例生命周期锁。只操作刚复核过的句柄，不在策略锁内等待进程或网络。
func stopManagedProcess(ctx context.Context, strategy IProcessCommand, target *StopTargetEvidence) error {
	target.GracefulStopRequested, target.ExitVerified, target.ContainerStopped = false, false, false
	current := StopTargetEvidence{ID: target.ID, Active: true, ProcessType: target.ProcessType}
	if !target.Active || !inspectManagedProcess(ctx, strategy, &current) ||
		current.PID != target.PID || current.Generation != target.Generation ||
		current.ContainerID != target.ContainerID || !slices.Equal(current.ChildPIDs, target.ChildPIDs) {
		return errManagedTargetChanged
	}
	if ctx.Err() != nil {
		return errManagedTargetChanged
	}
	var input io.WriteCloser
	var cmd *exec.Cmd
	var direct *directStrategy
	var spec CommandSpec
	switch d := strategy.(type) {
	case *directStrategy:
		direct = d
		d.mu.Lock()
		if d.closed || d.state != StateRunning || d.cmd == nil || d.cmd.Process == nil || d.cmd.Process.Pid != target.PID || d.stdin == nil {
			d.mu.Unlock()
			return errManagedTargetChanged
		}
		d.state = StateStopping
		input, spec, cmd = d.stdin, d.spec, d.cmd
		d.mu.Unlock()
	case *dockerStrategy:
		d.mu.Lock()
		if d.closed || d.state != StateRunning || d.containerID != target.ContainerID || d.attach == nil || d.attach.Conn == nil {
			d.mu.Unlock()
			return errManagedTargetChanged
		}
		d.state = StateStopping
		input, spec = d.attach.Conn, d.spec
		d.mu.Unlock()
	default:
		return errManagedTargetChanged
	}
	timeout := 2 * time.Minute
	if n := spec.GracefulStopTimeoutSeconds; n > 0 && n < 120 {
		timeout = time.Duration(n) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := strings.TrimSpace(spec.StopCommand)
	if command == "" {
		command = "stop"
	}
	// 管道写入也可能阻塞。仅在写入期间绑定取消，防止超时后再向实例补发命令。
	abort := context.AfterFunc(ctx, func() { _ = input.Close() })
	_, err := fmt.Fprintln(input, command)
	abort()
	if err != nil {
		return fmt.Errorf("发送实例优雅停止命令失败: %w", err)
	}
	target.GracefulStopRequested = true
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("实例退出未核实: %w", ctx.Err())
		case <-ticker.C:
			if strategy.State() != StateStopped {
				continue
			}
			if target.ProcessType == ProcessTypeDocker {
				result := StopTargetEvidence{ID: target.ID, ProcessType: target.ProcessType, GracefulStopRequested: true}
				if !inspectManagedProcess(ctx, strategy, &result) || result.ContainerID != target.ContainerID || result.Generation != target.Generation {
					return errors.New("Docker 容器停止结果未核实")
				}
				target.ContainerStopped = true
				return nil
			}
			// cmd.Wait 只证明最外层命令结束。子进程可能已被重新挂靠，逐一复查原 PID。
			if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
				return errors.New("实例退出状态异常，请先通过面板核实")
			}
			gone := true
			for _, pid := range append([]int{target.PID}, target.ChildPIDs...) {
				alive, err := daemon.ProbePID(pid)
				if err != nil {
					return fmt.Errorf("核实进程 %d 退出失败: %w", pid, err)
				}
				if alive {
					gone = false
					break
				}
			}
			if gone && ctx.Err() == nil {
				// 停止命令本身也可能派生新进程，原有 PID 集合不能证明整代退出。
				direct.mu.Lock()
				empty := !direct.closed && direct.cmd == nil && direct.groupDrainedLocked()
				direct.mu.Unlock()
				if !empty {
					continue
				}
				target.ExitVerified = true
				return nil
			}
		}
	}
}
