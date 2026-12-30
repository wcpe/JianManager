package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

// 独立内存限制生效后，wrapper 和业务进程可能被一起回收。必须能在
// 启动前取得本组的基线，不能拿父组的 OOM 或业务退出码代替。
func checkOOMAccounting(dir string, hardMB int64) error {
	if hardMB > 0 {
		if _, _, ok := memoryEvents(dir); !ok {
			return errors.New("无法读取实例组 oom_kill 计数，请检查 memory 控制器和读权限")
		}
	}
	return nil
}

// verifyLaunchLimits 检查实际叶组。用户 slice 可独立限流，不能把父组的
// CPU 配额、权重或累计限流次数当作本实例的 cpu.max。
func verifyLaunchLimits(dir string, cpu float64, hardMB int64) error {
	if err := verifyMemoryLimit(dir, hardMB); err != nil {
		return err
	}
	if err := checkOOMAccounting(dir, hardMB); err != nil {
		return err
	}
	want, err := cpuQuotaUS(cpu)
	if err != nil || want == 0 {
		return err
	}
	if dir == "" {
		return errors.New("缺少实例 cgroup，无法确认 cpu.max")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "cpu.max"))
	if err != nil {
		return fmt.Errorf("无法读取实例 cpu.max: %w", err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 2 || fields[0] == "max" {
		return fmt.Errorf("实例 cpu.max 未生效，要求上限 %d/%d", want, cgroupCPUPeriodUS)
	}
	quota, qerr := strconv.ParseUint(fields[0], 10, 64)
	period, perr := strconv.ParseUint(fields[1], 10, 64)
	if qerr != nil || perr != nil || quota < 1000 || period < 1000 || period > 1000000 {
		return errors.New("实例 cpu.max 读数无效")
	}
	// 管理员可能采用另一周期或更严格的限制。按配额与周期的比值比较，
	// 交叉相乘使用完整乘积，避免大数溢出。只读复核，不覆盖现有设置。
	hi, lo := bits.Mul64(quota, uint64(cgroupCPUPeriodUS))
	wantHi, wantLo := bits.Mul64(uint64(want), period)
	if hi > wantHi || (hi == wantHi && lo > wantLo) {
		return fmt.Errorf("实例 cpu.max 已放宽，要求上限 %d/%d，读到 %d/%d", want, cgroupCPUPeriodUS, quota, period)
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
	if err := verifyLaunchLimits(dir, cpu, hardMB); err != nil {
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

// checkExistingControls 复核实际叶组的目录、占用状态、限额文件和 OOM 基线。
// 只打开文件确认所需读写权限，不截断、不创建、不试写，不要求旧实例组已空。
func checkExistingControls(dir string, cpu float64, hardMB int64) error {
	group, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("无法打开当前实例 cgroup 目录，请检查委托权限: %w", err)
	}
	if err := group.Close(); err != nil {
		return err
	}
	if _, err := cgroupPopulated(dir); err != nil {
		return err
	}
	if err := checkOOMAccounting(dir, hardMB); err != nil {
		return err
	}
	for _, key := range []string{"cgroup.procs", "cpu.max", "memory.max", "memory.swap.max", "memory.oom.group"} {
		optional := (key == "cpu.max" && cpu == 0) || (strings.HasPrefix(key, "memory.") && hardMB == 0)
		flags := os.O_WRONLY
		if !optional && key != "cgroup.procs" {
			// 下一代先写入再读回。只核实可写会在原进程停止后才发现不可读。
			flags = os.O_RDWR
		}
		f, err := os.OpenFile(filepath.Join(dir, key), flags, 0)
		if errors.Is(err, os.ErrNotExist) && optional {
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
func verifyWrapperLimit(dir string, cpu float64, hardMB int64) error {
	if cpu == 0 && hardMB == 0 {
		return nil
	}
	own, err := ownCgroupReader()
	if err != nil {
		return err
	}
	if dir == "" || cgroupFSPath(own) != dir {
		return fmt.Errorf("wrapper 当前不在已核实的实例 cgroup")
	}
	return verifyLaunchLimits(dir, cpu, hardMB)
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
