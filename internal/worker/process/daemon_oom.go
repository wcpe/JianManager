package process

import (
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// captureDaemonOOM 在原 PID 文件被清理、下一代覆盖目录之前取证。正常回收、
// 接管后连接断开和 Worker 启动恢复共用这一入口。未观察到同一叶的增量时不猜测。
func (m *Manager) captureDaemonOOM(id, generation string, pid int, duration int64) bool {
	if generation == "" || pid <= 0 {
		return false
	}
	pf := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, id))
	rec, err := pf.ReadRecord()
	if errors.Is(err, os.ErrNotExist) {
		rec, err = pf.ExitReceipt().ReadRecord()
	}
	if err != nil || rec.InstanceUUID != id || rec.Generation != generation || rec.WrapperPID != pid {
		return false
	}
	record, ok := daemon.InspectOOM(*rec)
	if !ok {
		return false
	}
	return m.reportDaemonOOM(record, duration)
}

func (m *Manager) reportDaemonOOM(record daemon.OOMRecord, duration int64) bool {
	fresh, err := daemon.SaveOOM(m.pidDir, record)
	if err != nil {
		slog.Error("保存实例 OOM 记录失败", "instanceId", record.InstanceID, "error", err)
	} else if !fresh {
		return true
	}
	detail := record.Detail()
	slog.Error("实例发生内存耗尽", "instanceId", record.InstanceID, "generation", record.Generation, "evidence", detail, "pressureFullUS", record.PressureFullUS)
	m.emitCrash(record.InstanceID, CrashInfo{ExitCode: -1, Signal: "killed", OOMKilled: true, OOMDetail: detail,
		DurationMs: duration, OccurredAt: record.ObservedAt})
	return true
}

// reportExitEvent 接收业务子进程退出通知。wrapper 自身还活着时可以取得真实运行时长。
func (d *daemonStrategy) reportExitEvent(ev daemon.ExitEvent) {
	if ev.Signal == "killed" {
		d.mu.Lock()
		generation, pid := d.generation, d.wrapperPID
		d.mu.Unlock()
		if d.mgr.captureDaemonOOM(d.spec.UUID, generation, pid, ev.DurationMs) {
			return
		}
	}
	d.mgr.emitCrash(d.spec.UUID, CrashInfo{ExitCode: ev.ExitCode, Signal: ev.Signal,
		DurationMs: ev.DurationMs, OccurredAt: time.Now()})
}
