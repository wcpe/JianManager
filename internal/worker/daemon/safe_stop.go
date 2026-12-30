package daemon

import (
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CtrlSafeStop 只能写入本次业务进程的标准输入。禁止旧路径的超时强杀和信号兜底。
const CtrlSafeStop = "safe_stop"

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
	if w.closed || w.javaStarting || w.state != StateRunning || w.javaStdin == nil ||
		w.javaCmd == nil || w.javaCmd.Process == nil || w.javaRunID != fields[1] ||
		resolveStopCommand(w.cfg.StopCommand) != "stop" || !ValidSafeStop(fields[1], fields[2], until) {
		w.mu.Unlock()
		return
	}
	stdin, child := w.javaStdin, w.javaCmd
	done := make(chan struct{})
	w.state, w.safeStopID, w.safeWriteDone = StateStopping, fields[2], done
	w.mu.Unlock()
	defer close(done)
	if n, writeErr := stdin.Write([]byte("stop\n")); writeErr != nil || n != 5 {
		w.mu.Lock()
		if w.javaRunID == fields[1] && w.safeStopID == fields[2] {
			w.safeStopID = ""
			if w.javaCmd == child && !w.closed && w.state == StateStopping {
				w.state = StateRunning
			}
		}
		w.mu.Unlock()
		slog.Warn("安全停服写入未确认，保留进程等待核对", "instanceId", w.cfg.InstanceUUID)
	}
}
