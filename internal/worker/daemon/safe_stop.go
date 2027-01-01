package daemon

import (
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CtrlSafeStop 只能写入本次业务进程的标准输入。禁止旧路径的超时强杀和信号兜底。
const CtrlSafeStop = "safe_stop"

const gameRunKey = "JM_GAME_RUN_ID"

// withGameRunID 在进程启动前剥除所有用户或父进程同名项。仅注入子进程，不写用户配置。
func withGameRunID(env []string, id string) []string {
	out := env[:0]
	for _, kv := range env {
		if name, _, ok := splitEnvKey(kv); ok && strings.EqualFold(name, gameRunKey) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, gameRunKey+"="+id)
}

// ValidSafeStop 校验进程代次、操作号和有效期。请求最迟随业务回执在十秒后失效。
func ValidSafeStop(runID, operationID string, until int64) bool {
	now := time.Now().UnixMilli()
	return len(runID) == 36 && len(operationID) == 36 && uuid.Validate(runID) == nil &&
		uuid.Validate(operationID) == nil && runID != uuid.Nil.String() && operationID != uuid.Nil.String() &&
		until > now && until <= now+10_000
}

func (w *Wrapper) safeStop(payload string) {
	fields := strings.Fields(payload)
	if len(fields) != 4 || fields[0] != CtrlSafeStop {
		return
	}
	until, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil {
		return
	}

	// 仅持有 wrapper 状态锁完成内存比较和取句柄，标准输入写入在锁外。
	w.mu.Lock()
	// 仅认可启动时按角色派生的 MC 后端或代理命令，控制帧不能提供命令文本。
	command := resolveStopCommand(w.cfg.StopCommand)
	if w.closed || w.javaStarting || w.state != StateRunning || w.javaStdin == nil ||
		w.javaCmd == nil || w.javaCmd.Process == nil || w.javaRunID != fields[1] ||
		(command != "stop" && command != "end") || !ValidSafeStop(fields[1], fields[2], until) {
		w.mu.Unlock()
		return
	}
	stdin, child := w.javaStdin, w.javaCmd
	done := make(chan struct{})
	w.state, w.safeStopID, w.safeWriteDone = StateStopping, fields[2], done
	w.mu.Unlock()
	defer close(done)
	// 先标记在途，再核验期限。即便 Worker 在标准输入写入后重启，也不得把仍在运行的
	// 旧进程误判为从未收到过本单指令。写入结果不确定时保留在途标记。
	rec, err := w.pidFile.ReadRecord()
	if err != nil || rec.JavaRunID != fields[1] || rec.InstanceUUID != w.cfg.InstanceUUID || rec.Generation != w.cfg.Generation || rec.SafeStopID != "" {
		w.abortSafeStop(child, fields[1], fields[2])
		return
	}
	rec.SafeStopID = fields[2]
	if w.pidFile.WriteRecord(*rec) != nil {
		w.abortSafeStop(child, fields[1], fields[2])
		return
	}
	if !ValidSafeStop(fields[1], fields[2], until) {
		w.clearUnsentStop(*rec)
		w.abortSafeStop(child, fields[1], fields[2])
		return
	}
	line := []byte(command + "\n")
	if n, writeErr := stdin.Write(line); writeErr != nil || n != len(line) {
		if n == 0 {
			w.clearUnsentStop(*rec)
		}
		w.abortSafeStop(child, fields[1], fields[2])
		slog.Warn("安全停服写入未确认，保留进程等待核对", "instanceId", w.cfg.InstanceUUID)
	}
}

func (w *Wrapper) abortSafeStop(child *exec.Cmd, run, op string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.javaRunID == run && w.safeStopID == op {
		w.safeStopID = ""
		if w.javaCmd == child && !w.closed && w.state == StateStopping {
			w.state = StateRunning
		}
	}
}

func (w *Wrapper) clearUnsentStop(rec PIDRecord) {
	if now, err := w.pidFile.ReadRecord(); err == nil && *now == rec {
		rec.SafeStopID = ""
		if err = w.pidFile.WriteRecord(rec); err != nil {
			slog.Warn("安全停服未写入，清理在途标记失败", "instanceId", w.cfg.InstanceUUID)
		}
	}
}
