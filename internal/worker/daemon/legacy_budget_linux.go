package daemon

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// LegacyMemoryMaxMB 只读已接管旧进程所在的独立叶组。零表示缺少可信硬限，不能按零预算放行。
func LegacyMemoryMaxMB(rec PIDRecord) int64 {
	var fs unix.Statfs_t
	if unix.Statfs(cgroupMountRoot, &fs) != nil || fs.Type != unix.CGROUP2_SUPER_MAGIC {
		return 0
	}
	return legacyLeafMemoryMB(rec, pidCgroupPath, readPPID)
}

func legacyLeafMemoryMB(rec PIDRecord, group func(int) (string, error), parent func(int) (int, bool)) int64 {
	own, err := ownCgroupReader()
	if err != nil || !CgroupIsolationEnabled() || filepath.Clean(own) != own ||
		rec.WrapperPID <= 0 || rec.JavaPID <= 0 || rec.WrapperPID == rec.JavaPID {
		return 0
	}
	root, ok := DaemonCgroupRoot(own)
	rel, valid := DaemonCgroupDirFor(own, rec.InstanceUUID)
	if !ok || !valid || filepath.Dir(rel) != root {
		return 0
	}
	dir := cgroupFSPath(rel)
	if resolved, e := filepath.EvalSymlinks(dir); e != nil || resolved != dir {
		return 0
	}
	maxPath := filepath.Join(dir, "memory.max")
	stat, err := os.Lstat(maxPath)
	if err != nil || !stat.Mode().IsRegular() {
		return 0
	}
	limit, err := memoryNumber(dir, "memory.max")
	if err != nil || limit <= 0 || limit > (math.MaxInt64/bytesPerMiB)*bytesPerMiB {
		return 0
	}
	// 核对叶组中两个必需进程，允许启动脚本的后代，不接受其他进程树。
	data, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return 0
	}
	members := make(map[int]bool)
	for _, line := range strings.Fields(string(data)) {
		pid, e := strconv.Atoi(line)
		if e != nil || pid <= 0 || members[pid] || len(members) >= maxCgroupDescendantScan {
			return 0
		}
		members[pid] = true
	}
	for _, pid := range []int{rec.WrapperPID, rec.JavaPID} {
		if path, e := group(pid); !members[pid] || e != nil || path != rel {
			return 0
		}
	}
	for pid := range members {
		if pid != rec.WrapperPID {
			ppid, ok := parent(pid)
			if !ok || !members[ppid] || ppid == pid || (pid == rec.JavaPID && ppid != rec.WrapperPID) {
				return 0
			}
		}
	}
	// 组被重建、额度被改动或无法再次读取时，不沿用旧读数。
	after, err := os.Lstat(maxPath)
	if err != nil || !os.SameFile(stat, after) {
		return 0
	}
	if current, e := memoryNumber(dir, "memory.max"); e != nil || current != limit {
		return 0
	}
	return 1 + (limit-1)/bytesPerMiB
}
