package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// MemoryBaseline 随 PID 记录落盘，字段可比较，以便两次读取复核同一代。
// 旧记录零值表示没有基线，绝不能将已有的累计 OOM 算到本次启动。
type MemoryBaseline struct {
	GroupID   uint64 `json:"group_id"`
	OOM       uint64 `json:"oom"`
	Kills     uint64 `json:"oom_kill"`
	ParentOOM uint64 `json:"parent_oom"`
}

// MemoryAtLaunch 由 Worker 在创建 wrapper 前采样，覆盖 wrapper 来不及写 PID 文件的窗口。
func MemoryAtLaunch(group *os.File) MemoryBaseline {
	if group == nil {
		return MemoryBaseline{}
	}
	return memoryBaseline(group.Name())
}

// OOMRecord 只存归因所需的内核读数，不落凭据、启动命令或终端内容。
type OOMRecord struct {
	InstanceID     string         `json:"instance_id"`
	Generation     string         `json:"generation"`
	ObservedAt     time.Time      `json:"observed_at"`
	Before         MemoryBaseline `json:"before"`
	After          MemoryBaseline `json:"after"`
	PeakBytes      int64          `json:"peak_bytes,omitempty"`
	LimitBytes     int64          `json:"limit_bytes,omitempty"`
	Empty          bool           `json:"empty"`
	PressureFullUS uint64         `json:"pressure_full_us,omitempty"`
}

// Detail 产生有界的快照证据行，沿用已有的内存耗尽分类规则。
func (r OOMRecord) Detail() string {
	scope := "上级或宿主"
	if r.After.OOM > r.Before.OOM {
		scope = "实例"
	} else if r.After.ParentOOM > r.Before.ParentOOM {
		scope = "上级"
	}
	detail := fmt.Sprintf("[JM] cgroup v2 Out of memory，范围=%s，oom_kill=%d→%d", scope, r.Before.Kills, r.After.Kills)
	if r.PeakBytes > 0 {
		detail += fmt.Sprintf("，组峰值=%d 字节", r.PeakBytes)
	}
	if r.LimitBytes > 0 {
		detail += fmt.Sprintf("，硬限=%d 字节", r.LimitBytes)
	}
	return detail
}

// SaveOOM 原子保存该实例最近一次已确认的 OOM。重复回收、恢复旧 PID 时不能重复上报。
func SaveOOM(pidDir string, r OOMRecord) (bool, error) {
	if r.InstanceID == "" || filepath.Base(r.InstanceID) != r.InstanceID {
		return false, fmt.Errorf("实例标识无效")
	}
	path := filepath.Join(pidDir, r.InstanceID+".oom.json")
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	var old OOMRecord
	if json.Unmarshal(raw, &old) == nil && old.Generation == r.Generation && old.After.GroupID == r.After.GroupID && (old.Before.Kills == r.Before.Kills || old.After.Kills >= r.After.Kills) {
		return false, nil
	}
	data, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	return true, writeFileAtomic(path, data, 0600, renamePIDFile)
}
