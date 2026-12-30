package process

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
)

// DaemonTakeoverReport 只列出本机守护实例标识，不暴露进程命令行和数据路径。
type DaemonTakeoverReport struct {
	Pending   []string `json:"pending"`
	Failed    []string `json:"failed"`
	Recovered []string `json:"recovered"`
	Unknown   bool     `json:"unknown"`
}

// Complete 在所有保活实例的本代控制连接均已核实后才允许确认重启完成。
func (r DaemonTakeoverReport) Complete() bool {
	return !r.Unknown && len(r.Pending) == 0 && len(r.Failed) == 0
}

// DaemonTakeoverStatus 同时核对在途重试、磁盘记录和已登记的控制连接。
// 重试耗尽会移出在途集合，未被接管的记录仍须阻止误报就绪。这里只读，不拨号或执行清理。
func (m *Manager) DaemonTakeoverStatus(ctx context.Context) DaemonTakeoverReport {
	var report DaemonTakeoverReport
	if m == nil || ctx.Err() != nil {
		report.Unknown = true
		return report
	}
	m.mu.RLock()
	pending := maps.Clone(m.takeoverPending)
	instances := make(map[string]*Instance)
	for id, inst := range m.instances {
		if inst.processType == ProcessTypeDaemon && mayOwnLiveProcess(inst.State) {
			instances[id] = inst
		}
	}
	report.Unknown = m.instances == nil
	m.mu.RUnlock()

	entries, err := os.ReadDir(m.pidDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		report.Unknown = true
	}
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".pid"); ok && instances[id] == nil {
			instances[id] = nil
		}
	}
	report.Pending = slices.Sorted(maps.Keys(pending))
	for _, id := range slices.Sorted(maps.Keys(instances)) {
		if ctx.Err() != nil {
			report.Unknown = true
			break
		}
		if _, ok := pending[id]; ok {
			continue
		}
		if inst := instances[id]; inst != nil {
			// 复用停机前的代次、连接和进程归属核验，不扫描 direct 或 Docker。
			target, task := m.inspectStopTarget(ctx, inst)
			if task.Active {
				report.Pending = append(report.Pending, id)
				continue
			}
			if target.DaemonPreserved && target.BlockReason == "" {
				report.Recovered = append(report.Recovered, id)
				continue
			}
		}
		report.Failed = append(report.Failed, id)
	}
	m.mu.RLock()
	if len(m.takeoverPending) != 0 && len(report.Pending) == 0 {
		report.Unknown = true
	}
	m.mu.RUnlock()
	return report
}
