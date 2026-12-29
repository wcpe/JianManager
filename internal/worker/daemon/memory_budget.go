package daemon

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const bytesPerMiB = 1 << 20

// MemoryCeiling 是目标层级中一条实际存在的限制。可用量按字节相减后向下取整。
type MemoryCeiling struct {
	Group, File          string
	LimitMB, AvailableMB int64
}

// MemoryBudget 只在启动前读取，避免跨启动缓存可漂移的 systemd 层级。
type MemoryBudget struct {
	Isolated  bool
	Ceilings  []MemoryCeiling
	ChargedMB map[string]int64
}

func memoryNumber(dir, file string) (int64, error) {
	path := filepath.Join(dir, file)
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(raw))
	if s == "max" && (file == "memory.max" || file == "memory.high") {
		return math.MaxInt64, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s 的 %s 数值无效", filepath.Base(dir), file)
	}
	return n, nil
}

// ReadMemoryBudget 沿实际启动目标向上查到 cgroup v2 挂载点。迁出的 daemon 不在
// Worker 服务单元内；反之，前台运行和关闭隔离时必须计入 Worker 自己的上限。
func ReadMemoryBudget(isDaemon bool, instances []string) (MemoryBudget, error) {
	var view MemoryBudget
	if runtime.GOOS != "linux" {
		return view, nil
	}
	own, err := ownCgroupReader()
	if err != nil {
		if _, statErr := os.Stat(filepath.Join(cgroupMountRoot, "cgroup.controllers")); errors.Is(statErr, os.ErrNotExist) {
			return view, nil
		}
		return view, err
	}
	if !filepath.IsAbs(own) || filepath.Clean(own) != own {
		return view, fmt.Errorf("无法确认启动目标 cgroup")
	}
	target := own
	if root, ok := DaemonCgroupRoot(own); ok && isDaemon && CgroupIsolationEnabled() {
		target = root
		view.Isolated = true
		// 先读取已计费量，再读父级余额。对新启动中尚未建组的实例保留完整额度。
		view.ChargedMB = make(map[string]int64, len(instances))
		for _, id := range instances {
			rel, valid := DaemonCgroupDirFor(own, id)
			if !valid {
				continue
			}
			n, err := memoryNumber(cgroupFSPath(rel), "memory.current")
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return view, err
			}
			view.ChargedMB[id] = n / bytesPerMiB
		}
	}
	// cgroup 命名空间根目录也可能有上限（例如容器自己的挂载点）。
	for rel := target; ; rel = filepath.Dir(rel) {
		if err := view.readCeiling(cgroupFSPath(rel)); err != nil {
			return view, err
		}
		if rel == "/" {
			break
		}
	}
	return view, nil
}

func (view *MemoryBudget) readCeiling(dir string) error {
	limit := int64(math.MaxInt64)
	var name string
	for _, file := range []string{"memory.max", "memory.high"} {
		n, err := memoryNumber(dir, file)
		if errors.Is(err, os.ErrNotExist) {
			// 未启用该层控制器，或者尚未创建实例根。
			continue
		}
		if err != nil {
			return err
		}
		if n < limit {
			limit, name = n, file
		}
	}
	if name == "" {
		return nil
	}
	used, err := memoryNumber(dir, "memory.current")
	if err != nil {
		return err
	}
	view.Ceilings = append(view.Ceilings, MemoryCeiling{
		Group: filepath.Base(dir), File: name, LimitMB: limit / bytesPerMiB, AvailableMB: max(0, limit-used) / bytesPerMiB,
	})
	return nil
}
