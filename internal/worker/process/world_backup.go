package process

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/docker/docker/errdefs"
	psproc "github.com/shirou/gopsutil/v4/process"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// ErrWorldBackupInProgress 表示实例已为一次停写备份保留。
var ErrWorldBackupInProgress = errors.New("实例正在备份世界数据，请稍后重试")

// ErrWorldBackupNotStopped 包括无法核实停止事实的情形。
var ErrWorldBackupNotStopped = errors.New("无法确认实例已停止")

// BeginWorldBackup 在生命周期闸内登记停写要求，成功后由调用方负责释放。
func (m *Manager) BeginWorldBackup(ctx context.Context, uuid string) (string, func(), error) {
	if state, err := m.GetState(uuid); err != nil || state != StateStopped {
		return "", nil, ErrWorldBackupNotStopped
	}
	// 锁序为实例生命周期闸 → 管理器锁，最坏只做一次实例查询及常数次字段读写。
	inst, err := m.lockInstanceOperationContext(ctx, uuid)
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, ErrWorldBackupNotStopped
	}
	m.mu.Lock()
	dir := inst.WorkDir
	switch {
	case m.instances[uuid] != inst || inst.State != StateStopped:
		err = ErrWorldBackupNotStopped
	case inst.worldBackup:
		err = ErrWorldBackupInProgress
	default:
		inst.worldBackup = true
	}
	m.mu.Unlock()
	inst.operationMu.Unlock()
	if err != nil {
		return "", nil, err
	}
	release := sync.OnceFunc(func() {
		// 只持管理器锁，单次字段写入。重复释放不得清掉后继任务的占用。
		m.mu.Lock()
		inst.worldBackup = false
		m.mu.Unlock()
	})
	if err := m.CheckWorldBackupStopped(ctx, uuid); err != nil {
		release()
		return "", nil, err
	}
	return dir, release, nil
}

// CheckWorldBackupStopped 在采集与远端操作边界复核，避免把停止命令已送达误作进程已退出。
func (m *Manager) CheckWorldBackupStopped(ctx context.Context, uuid string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 仅持管理器读锁，最多两次表查询和定长字段快照。所有进程及磁盘探测均在锁外。
	m.mu.RLock()
	inst := m.instances[uuid]
	if inst == nil || !inst.worldBackup || inst.State != StateStopped || inst.AdoptedPID != 0 || inst.strategyResetting || inst.launchSpecPending || m.foreignRuntimes[uuid].PID > 0 {
		m.mu.RUnlock()
		return ErrWorldBackupNotStopped
	}
	strategy, kind, dir, pidDir := inst.strategy, inst.processType, inst.WorkDir, m.pidDir
	m.mu.RUnlock()
	if m.takeoverPendingHas(uuid) || (strategy != nil && strategy.State() != StateStopped) {
		return ErrWorldBackupNotStopped
	}
	if kind == ProcessTypeDocker {
		cli, err := dockerClientFromEnv()
		if err != nil {
			return ErrWorldBackupNotStopped
		}
		defer cli.Close()
		info, err := cli.ContainerInspect(ctx, containerNamePrefix+uuid)
		if errdefs.IsNotFound(err) {
			return nil
		}
		if err != nil || info.State == nil || (info.State.Status != "exited" && info.State.Status != "created") {
			return ErrWorldBackupNotStopped
		}
		return nil
	}
	if kind != ProcessTypeDirect && kind != ProcessTypeDaemon {
		return ErrWorldBackupNotStopped
	}
	if strategy != nil {
		if pid := strategy.GetPID(); pid > 0 && m.pidAlive(pid) {
			return ErrWorldBackupNotStopped
		}
	}
	if kind == ProcessTypeDaemon {
		// 重新登记可能只恢复了静态规格。直接检查父子进程，避免探测套接字抢占控制连接。
		rec, err := daemon.NewPIDFile(filepath.Join(pidDir, uuid+".pid")).ReadRecord()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return ErrWorldBackupNotStopped
		}
		if err == nil && (rec.WrapperPID <= 0 || m.pidAlive(rec.WrapperPID) || rec.JavaPID > 0 && m.pidAlive(rec.JavaPID)) {
			return ErrWorldBackupNotStopped
		}
	}
	// 现场复查仅取进程目录和运行时名称，不读取参数和环境，也不依赖上轮漂移扫描。
	procs, err := psproc.ProcessesWithContext(ctx)
	if err != nil {
		return ErrWorldBackupNotStopped
	}
	for _, proc := range procs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if proc == nil || int(proc.Pid) == os.Getpid() {
			continue
		}
		cwd, err := proc.CwdWithContext(ctx)
		if err != nil || cwd == "" || !pathUnder(cwd, dir) {
			continue
		}
		name, err := proc.NameWithContext(ctx)
		if err != nil || looksLikeRuntimeExecutable(name) {
			return ErrWorldBackupNotStopped
		}
	}
	return nil
}
