package bot

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ManagedBotReport 只公开状态和分片计数。路径摘要供本机命令核对配置漂移，
// 不回传环境变量、分片错误原文或会话信息。
type ManagedBotReport struct {
	State       string `json:"state"`
	Shards      int    `json:"shards"`
	ReadyShards int    `json:"readyShards"`
	BinaryID    string `json:"binaryId,omitempty"`
}

// ManagedBotStatus 只读现有分片的进程和心跳，避免容量查询触发惰性启动。
func (s *ShardedManager) ManagedBotStatus() ManagedBotReport {
	report := ManagedBotReport{State: "unknown", Shards: len(s.shards)}
	if len(s.shards) == 0 || !s.runtimeGate.TryRLock() {
		return report
	}
	defer s.runtimeGate.RUnlock()
	binary := s.shards[0].binaryPath
	if binary == "" {
		report.State = "unconfigured"
		return report
	}
	path, err := filepath.Abs(binary)
	if err != nil {
		return report
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	report.BinaryID = fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
	s.mu.RLock()
	attempted := false
	for _, state := range s.shardStates {
		attempted = attempted || state.launchAttempts != 0 || state.retrying
	}
	paused := s.managedStopping
	s.mu.RUnlock()
	for _, sh := range s.shards {
		sh.mu.Lock()
		c := sh.capacity
		age := time.Since(c.ObservedAt)
		attempted = attempted || sh.running || sh.starting || sh.autoRestarting
		if sh.running && !sh.starting && !sh.stopping && !sh.autoRestarting &&
			sh.cmd != nil && sh.cmd.Process != nil && sh.cmd.Process.Pid > 0 &&
			c.Ready && !c.Legacy && c.WorkerEpoch != "" && c.WorkerEpochGeneration > 0 &&
			c.WorkerEpochGeneration == sh.activeReaderGeneration && age >= 0 && age <= 30*time.Second {
			report.ReadyShards++
		}
		sh.mu.Unlock()
	}
	switch {
	case paused:
		report.State = "unavailable"
	case !attempted:
		report.State = "not_started"
	case report.ReadyShards == report.Shards:
		report.State = "ready"
	default:
		report.State = "unavailable"
	}
	return report
}
