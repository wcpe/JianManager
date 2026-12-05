package service

// IsReadOnlyProbeDiagnostic 判断探针工具是否可经专用观测入口调用。
// 只认可人工核对过的精确名称，不信任探针返回的清单来授权，也不按前缀放行。
func IsReadOnlyProbeDiagnostic(name string) bool {
	switch name {
	// 原生诊断读取 JVM、线程和探针快照；汇总诊断仅组合这些读取。
	case "server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle":
		return true
	// 读取插件元数据、已有 CPU 采样、日志和玩家快照，不驱动采样或类加载。
	case "plugin_list", "plugin_cpu", "log_tail", "log_search", "player_lookup":
		return true
	default:
		// GC 诊断推进共享差分窗口，插件类清单和线程归属查询可能触发类加载，均不在此授权。
		return false
	}
}
