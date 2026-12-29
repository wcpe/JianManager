package daemon

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func memoryEvents(dir string) (uint64, uint64, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "memory.events.local"))
	if os.IsNotExist(err) {
		raw, err = os.ReadFile(filepath.Join(dir, "memory.events"))
	}
	if err != nil {
		return 0, 0, false
	}
	var oom, kills uint64
	var haveKills bool
	for line := range strings.SplitSeq(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		switch f[0] {
		case "oom":
			oom, err = strconv.ParseUint(f[1], 10, 64)
		case "oom_kill":
			kills, err = strconv.ParseUint(f[1], 10, 64)
			haveKills = true
		}
		if err != nil {
			return 0, 0, false
		}
	}
	return oom, kills, haveKills
}

func memoryBaseline(dir string) MemoryBaseline {
	if dir == "" {
		return MemoryBaseline{}
	}
	var st syscall.Stat_t
	if syscall.Stat(dir, &st) != nil {
		return MemoryBaseline{}
	}
	oom, kills, ok := memoryEvents(dir)
	if !ok {
		return MemoryBaseline{}
	}
	b := MemoryBaseline{GroupID: st.Ino, OOM: oom, Kills: kills}
	// 父组只帮助判断压力来源。即使上级发生 OOM，也必须在本叶看到被杀计数增长。
	for p := filepath.Dir(dir); p != cgroupMountRoot && p != filepath.Dir(p); p = filepath.Dir(p) {
		parent, _, ok := memoryEvents(p)
		if ok {
			b.ParentOOM += parent
		}
	}
	return b
}

func pressureFullUS(dir string) uint64 {
	raw, err := os.ReadFile(filepath.Join(dir, "memory.pressure"))
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if !strings.HasPrefix(line, "full ") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(field, "total="); ok {
				total, err := strconv.ParseUint(v, 10, 64)
				if err != nil {
					return 0
				}
				return total
			}
		}
	}
	return 0
}

// 诊断附加值不可读时省略该字段，不能用解析溢出的返回值污染已确认的事件。
func optionalMemoryBytes(dir, file string) int64 {
	n, err := memoryNumber(dir, file)
	if err != nil || n == math.MaxInt64 {
		return 0
	}
	return n
}

// InspectOOM 要求同一代实例组的本地 oom_kill 明确增加。组目录消失、重建、
// 计数回退或只有 SIGKILL 时都不能据此声称 OOM。
func InspectOOM(rec PIDRecord) (OOMRecord, bool) {
	if rec.Memory.GroupID == 0 || rec.Generation == "" {
		return OOMRecord{}, false
	}
	own, err := ownCgroupReader()
	if err != nil {
		return OOMRecord{}, false
	}
	rel, ok := DaemonCgroupDirFor(own, rec.InstanceUUID)
	if !ok {
		return OOMRecord{}, false
	}
	dir := cgroupFSPath(rel)
	after := memoryBaseline(dir)
	if after.GroupID != rec.Memory.GroupID || after.Kills <= rec.Memory.Kills {
		return OOMRecord{}, false
	}
	return OOMRecord{
		InstanceID: rec.InstanceUUID, Generation: rec.Generation, ObservedAt: time.Now(),
		Before: rec.Memory, After: after, Empty: checkEmptyCgroup(dir) == nil,
		PeakBytes:      optionalMemoryBytes(dir, "memory.peak"),
		LimitBytes:     optionalMemoryBytes(dir, "memory.max"),
		PressureFullUS: pressureFullUS(dir),
	}, true
}
