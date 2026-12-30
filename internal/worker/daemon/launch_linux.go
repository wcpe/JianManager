package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// launchDir 先核对实际挂载的层级。混合模式也可能有 0:: 行，但 memory 在 v1，
// 这时不能把缺少的 memory.max 当成“不限”，也不能在普通目录里创建伪控制文件。
func launchDir(id string) (string, error) {
	if !CgroupIsolationEnabled() {
		return "", fmt.Errorf("daemon cgroup 隔离已关闭，无法建立独立硬限")
	}
	controllers, err := os.ReadFile(filepath.Join(cgroupMountRoot, "cgroup.controllers"))
	if err != nil || !slices.Contains(strings.Fields(string(controllers)), "memory") {
		return "", fmt.Errorf("需要在 /sys/fs/cgroup 启用 cgroup v2 的 memory 控制器，请检查旧版或混合挂载")
	}
	own, err := ownCgroupReader()
	if err != nil {
		return "", err
	}
	target, ok := DaemonCgroupDirFor(own, id)
	if !ok || own == target {
		return "", fmt.Errorf("无法定位 systemd 服务的实例 cgroup，请检查 Worker 单元与委托权限")
	}
	return cgroupFSPath(target), nil
}

// verifyMemoryLimit 只接受与申请值一致的内核读回值。保护参数在启动和自动重启前均须生效。
func verifyMemoryLimit(dir string, hardMB int64) error {
	if hardMB == 0 {
		return nil
	}
	if dir == "" {
		return errors.New("缺少实例 cgroup")
	}
	for _, file := range []struct {
		name string
		want int64
	}{
		{"memory.max", hardMB * bytesPerMiB},
		{"memory.swap.max", 0},
		{"memory.oom.group", 1},
	} {
		actual, err := memoryNumber(dir, file.name)
		if err != nil {
			return fmt.Errorf("无法读取实例 %s: %w", file.name, err)
		}
		if actual == math.MaxInt64 {
			return fmt.Errorf("实例 %s 未生效，期望 %d，读到 max（不限）", file.name, file.want)
		}
		if actual != file.want {
			return fmt.Errorf("实例 %s 未生效，期望 %d，读到 %d", file.name, file.want, actual)
		}
	}
	return nil
}

// BindLaunchCgroup 在空叶组中设置并核实硬限。调用方保持 fd 到 Start 返回。
func BindLaunchCgroup(cmd *exec.Cmd, id string, cpu float64, hardMB int64) (*os.File, error) {
	if cpu == 0 && hardMB == 0 {
		return nil, nil
	}
	dir, err := launchDir(id)
	if err != nil {
		return nil, err
	}
	return bindCgroup(cmd, dir, cpu, hardMB)
}

func bindCgroup(cmd *exec.Cmd, dir string, cpu float64, hardMB int64) (*os.File, error) {
	if err := prepareCgroup(dir, cpu, hardMB); err != nil {
		return nil, err
	}
	if err := verifyMemoryLimit(dir, hardMB); err != nil {
		return nil, err
	}
	fd, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(fd.Fd())
	return fd, nil
}

// checkExistingControls 只打开既有文件核验写权限，禁止 O_TRUNC、O_CREATE 或试写。
// 同一父组下单独收紧了某个实例的权限时，仅验证临时组会误停旧进程。
func checkExistingControls(dir string, cpu float64, hardMB int64) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, key := range []string{"cgroup.procs", "cpu.max", "memory.max", "memory.swap.max", "memory.oom.group"} {
		f, err := os.OpenFile(filepath.Join(dir, key), os.O_WRONLY, 0)
		if errors.Is(err, os.ErrNotExist) && ((key == "cpu.max" && cpu == 0) || (strings.HasPrefix(key, "memory.") && hardMB == 0)) {
			continue
		}
		if err != nil {
			return fmt.Errorf("当前实例组的 %s 无法打开，请检查 cgroup 委托权限: %w", key, err)
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}

// verifyWrapperLimit 核对当前进程所属组，避免自动重启时已被迁走却沿用原目录的读数。
func verifyWrapperLimit(dir string, hardMB int64) error {
	if hardMB == 0 {
		return nil
	}
	own, err := ownCgroupReader()
	if err != nil {
		return err
	}
	if dir == "" || cgroupFSPath(own) != dir {
		return fmt.Errorf("wrapper 当前不在已核实的实例 cgroup")
	}
	return verifyMemoryLimit(dir, hardMB)
}

// ProbeLaunchCgroup 不能用版本号或权限位猜测 clone3 是否可用。预检和停旧服前
// 在同一父目录创建临时组，按实际限额执行固定的空命令，不触碰在用叶组的配置。
func ProbeLaunchCgroup(ctx context.Context, id string, cpu float64, hardMB int64) error {
	if cpu == 0 && hardMB == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := launchDir(id)
	if err != nil {
		return err
	}
	parent := filepath.Dir(target)
	if err := ensureCgroupDir(parent); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, ".jm-check-")
	if err != nil {
		return fmt.Errorf("无法创建试验组，请检查 cgroup 委托权限: %w", err)
	}
	defer func() {
		if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
			slog.Warn("临时 cgroup 清理失败", "error", err)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// wrapper 也依赖 sh。不要读取实例环境、脚本或启动命令。
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", ":")
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	fd, err := bindCgroup(cmd, dir, cpu, hardMB)
	if err != nil {
		return err
	}
	defer fd.Close()
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("无法在独立 cgroup 中创建进程，请检查内核是否支持 CLONE_INTO_CGROUP、clone3 策略及委托权限: %w", err)
	}
	return checkExistingControls(target, cpu, hardMB)
}
