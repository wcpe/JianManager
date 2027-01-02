package process

import "time"

// ConfigSampleState 只复制只读采样所需的工作目录、游戏端口和进程代次，不携带启动命令或环境变量。
type ConfigSampleState struct {
	WorkDir    string
	State      InstanceState
	StartedAt  time.Time
	ServerPort int
	QueryPort  int
}

// ConfigSampleSnapshot 在同一个临界区取代次与工作目录，避免读取正在被生命周期操作更新的实例指针。
func (m *Manager) ConfigSampleSnapshot(id string) (ConfigSampleState, bool) {
	// 锁序：仅管理器读锁。至多一次映射查询与字段复制，不持锁读取文件。
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[id]
	if !ok {
		return ConfigSampleState{}, false
	}
	return ConfigSampleState{WorkDir: inst.WorkDir, State: inst.State, StartedAt: inst.StartedAt, ServerPort: inst.ServerPort, QueryPort: inst.QueryPort}, true
}
