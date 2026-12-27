package service

// IsReadOnlyProbeDiagnostic 判断探针工具是否可经专用观测入口调用。
// 只认可人工核对过的精确名称，不信任探针返回的清单来授权，也不按前缀放行。
//
// 本函数只按**工具名**判断，用在只拿得到名字的场景（如 probe_tools 的清单过滤）。
// 真正下发调用前必须改用 ProbeInvocationDenial（可能按参数追加约束）。
//
// Arthas 全族（含 redefine/retransform/ognl/tt/revert）已被显式放开：Arthas 是运维
// 排障的主力工具，观测与诊断常常需要临时改写字节码/执行表达式；其风险由
// 「`observability.read` 能力 + 实例 scope + 调用流水审计」承担，而不是在工具名
// 层做黑名单（黑名单总有漏项，且与真实排障需求冲突）。
func IsReadOnlyProbeDiagnostic(name string) bool {
	switch name {
	// 原生诊断读取 JVM、线程和探针快照；汇总诊断仅组合这些读取。
	case "server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle":
		return true
	// 读取插件元数据、已有 CPU 采样、日志和玩家快照，不驱动采样或类加载。
	case "plugin_list", "plugin_cpu", "log_tail", "log_search", "player_lookup":
		return true
	// 火焰图：性能剖析需要的 CPU 热点定位；只起停探针侧采样，不改被诊断进程。
	case "flamegraph_start", "flamegraph_stop", "flamegraph_view":
		return true
	// Arthas 全族：execute / watch / trace / stack / monitor / profiler / task_* /
	// retry_attach 以及写入档 redefine / retransform / revert / ognl / tt 一并放行。
	case "arthas_execute", "arthas_watch", "arthas_trace", "arthas_stack", "arthas_monitor",
		"arthas_profiler", "arthas_task_status", "arthas_task_output",
		"arthas_task_cancel", "arthas_retry_attach",
		"arthas_redefine", "arthas_retransform", "arthas_revert", "arthas_ognl", "arthas_tt":
		return true
	default:
		// 明确排除：server_command（执行任意控制台命令，等价任意代码执行，
		// 与控制台命令审批同口径）、jfr_stop（停止全局 JFR 录制，可能属于他人）、
		// gc_stats（推进共享差分窗口，与观测窗口语义不符）。
		return false
	}
}

// ProbeInvocationDenial 判断一次具体的探针调用是否可经专用观测入口下发，返回拒绝原因。
// 空字符串表示放行；非空为可直接回给调用方的中文原因。
//
// 为什么仍要按参数检查：`arthas_execute` 接受任意 Arthas 原始命令，工具名放行后它
// 本身能做的事就已经是「Arthas 全族」的并集——所以这里**不再做命令白名单**
// （放开 arthas 即接受其全部命令：redefine/ognl/heapdump/stop 等）。保留的唯一参数
// 级约束是 watch/trace/stack/monitor 的 `expression` 参数（OGNL 表达式，等价任意代码
// 执行）**不在此拒绝**——同样随 arthas 全族放开。
//
// 因此当前实现只按工具名判定；保留该函数是为了给未来「按参数分档」的口子（例如
// 把 `server_command` 或某类命令重新纳入时，可在这里加按参数的拒绝而不改调用点）。
func ProbeInvocationDenial(name string, params map[string]any) string {
	if !IsReadOnlyProbeDiagnostic(name) {
		return "此入口仅支持允许名单中的只读探针工具，请先用 probe_tools 查询"
	}
	return ""
}

// IsReadOnlyProbeInvocation 是 ProbeInvocationDenial 的布尔版本。
func IsReadOnlyProbeInvocation(name string, params map[string]any) bool {
	return ProbeInvocationDenial(name, params) == ""
}

// 说明：arthas_execute 的命令白名单（readOnlyArthasCommands / IsReadOnlyArthasCommand /
// arthasCommandForbiddenFragments / readOnlyArthasCommandHint）已随「arthas 全部放开」移除
// ——放开 arthas 后对命令做首词白名单等于只放行一半，自相矛盾且会误拒真实排障命令。
// 若将来需要重新收紧，可恢复「命令白名单 + 参数级校验」并同步本文件与测试。
