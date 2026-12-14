package service

import "strings"

// IsReadOnlyProbeDiagnostic 判断探针工具是否可经专用观测入口调用。
// 只认可人工核对过的精确名称，不信任探针返回的清单来授权，也不按前缀放行。
//
// 本函数只按**工具名**判断，用在只拿得到名字的场景（如 probe_tools 的清单过滤）。
// 真正下发调用前必须改用 ProbeInvocationDenial：同一工具在不同参数下风险不同
// （arthas_execute 跑 `thread` 是只读的，跑 `redefine` 是改字节码）。
func IsReadOnlyProbeDiagnostic(name string) bool {
	switch name {
	// 原生诊断读取 JVM、线程和探针快照；汇总诊断仅组合这些读取。
	case "server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle":
		return true
	// 读取插件元数据、已有 CPU 采样、日志和玩家快照，不驱动采样或类加载。
	case "plugin_list", "plugin_cpu", "log_tail", "log_search", "player_lookup":
		return true
	// 火焰图：本轮压测需要的 CPU 热点定位能力。
	//
	// 它此前未列入故入口不可见。副作用只有一个——在探针侧起停一次采样并把结果落成制品，
	// 不改动被诊断进程的字节码、类定义或运行时配置，与 arthas_redefine / server_command
	// 那族「能改行为」的工具本质不同，故可放进只读入口。
	//
	// 注意 gc_stats 仍**不**放行（见 default 分支与既有测试的断言）：它推进共享差分窗口，
	// 与火焰图自成一体的采样窗口不是一回事。
	case "flamegraph_start", "flamegraph_stop", "flamegraph_view":
		return true
	// Arthas 观测族：排查 CPU 热点/慢调用链的主力，与火焰图同性质——只在目标方法上挂观测
	// 增强，结束后由 Arthas reset 撤销，不改类定义、不改运行时配置。
	//
	// 分档判据（详见 ProbeInvocationDenial）是「是否可能改写被诊断进程」：
	//   - 放行：execute（命令首词另受白名单约束）、watch/trace/stack/monitor（纯观测）、
	//     profiler（采样）、task_status/task_output（读任务表）、task_cancel（只终止已有任务）、
	//     retry_attach（幂等重取 Instrumentation）。
	//   - 排除：redefine/retransform/revert（改写或还原字节码）、ognl（任意表达式执行）、
	//     tt（把每次调用快照进堆，长时间录制吃内存且能力被 watch 覆盖）。
	case "arthas_execute", "arthas_watch", "arthas_trace", "arthas_stack", "arthas_monitor",
		"arthas_profiler", "arthas_task_status", "arthas_task_output",
		"arthas_task_cancel", "arthas_retry_attach":
		return true
	default:
		// 明确排除的有副作用工具：arthas_redefine / arthas_retransform（改字节码）、
		// arthas_revert（批量还原类字节码，会打断他人正在跑的观测）、arthas_ognl（任意表达式执行）、
		// arthas_tt（有状态录制）、server_command（执行任意控制台命令）、
		// jfr_stop（停止全局 JFR 录制，可能属于他人）、gc_stats（推进共享差分窗口）。
		return false
	}
}

// ProbeInvocationDenial 判断一次具体的探针调用是否可经只读观测入口下发，返回拒绝原因。
// 空字符串表示放行；非空为可直接回给调用方的中文原因。
//
// 为什么必须看参数而不只看工具名：ServerProbe 把多个能力收口在同一个工具名后，
// 只读与否取决于参数。最典型的是 arthas_execute——它接受任意 Arthas 原始命令，
// 只放行工具名等于放行 `redefine` 和 `ognl`。
func ProbeInvocationDenial(name string, params map[string]any) string {
	if !IsReadOnlyProbeDiagnostic(name) {
		return "此入口仅支持允许名单中的只读探针工具，请先用 probe_tools 查询"
	}
	switch name {
	case "arthas_execute":
		command, _ := params["command"].(string)
		if !IsReadOnlyArthasCommand(command) {
			return "arthas_execute 仅放行只读 Arthas 命令（" + readOnlyArthasCommandHint() +
				"）；改写字节码、执行表达式或写盘类命令请走 CLI"
		}
	// watch / trace / stack / monitor 的 expression 参数是 Arthas 的 OGNL 表达式
	// （位置参数就是 condition-express / express），能力与 arthas_ognl 等价：
	// 表达式内可调任意静态方法，等于代码执行。因此拒收该参数——排查 CPU 热点
	// 只需要 maxMatches 限次，不需要表达式。
	case "arthas_watch", "arthas_trace", "arthas_stack", "arthas_monitor":
		if expr, _ := params["expression"].(string); strings.TrimSpace(expr) != "" {
			return name + " 不支持 expression 参数：它是 Arthas 的 OGNL 表达式，等价于执行任意代码；" +
				"如需按条件过滤请改用其他只读手段"
		}
	}
	return ""
}

// IsReadOnlyProbeInvocation 是 ProbeInvocationDenial 的布尔版本。
func IsReadOnlyProbeInvocation(name string, params map[string]any) bool {
	return ProbeInvocationDenial(name, params) == ""
}

// readOnlyArthasCommands 是 arthas_execute 放行的命令首词。
//
// 只收「读现状」的命令。刻意不收的有：
//   - redefine / retransform / reset / revert：改写或撤销字节码，会改变运行中服务器的行为，
//     且 reset 会连带撤掉他人正在跑的 trace/watch 增强。
//   - ognl / vmtool：允许执行表达式或触发垃圾回收，可能影响运行中的服务。
//   - heapdump / dump / jad -d：大文件可能耗尽共享磁盘空间，影响同机实例。
//   - logger / vmoption / sysprop：同一个命令名既能只读列出、也能改写运行时配置，
//     首词白名单无法区分，保守拒绝。
//   - stop / shutdown / options / session / tunnel：关闭调试通道或切换 unsafe 模式。
//   - dashboard：在非交互内存 shell 下会持续刷新不返回，占住并发任务槽直到 30 分钟超时，
//     而 thread / jvm 已能给出同等信息。
var readOnlyArthasCommands = map[string]struct{}{
	"trace":     {},
	"watch":     {},
	"monitor":   {},
	"stack":     {},
	"profiler":  {},
	"thread":    {},
	"jvm":       {},
	"sc":        {},
	"sm":        {},
	"getstatic": {},
	"version":   {},
}

// arthasCommandForbiddenFragments 拦截命令拼接。
//
// Arthas 的 `|` 只接 grep/plaintext/wc 三个内建，本身无害；但它同样是把
// 「一条已校验命令」变成「多条可组合命令」的入口，而我们无法在此校验管道后的形态。
// 代价是 trace 输出不能再管道过滤——换来的是白名单只看首词也够安全，取其稳妥。
var arthasCommandForbiddenFragments = []string{";", "|", "&&", "||", "`", "$("}

// IsReadOnlyArthasCommand 判断一条 Arthas 原始命令是否只读：首词在白名单内且不含拼接符号。
func IsReadOnlyArthasCommand(command string) bool {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false
	}
	for _, fragment := range arthasCommandForbiddenFragments {
		if strings.Contains(trimmed, fragment) {
			return false
		}
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return false
	}
	_, ok := readOnlyArthasCommands[strings.ToLower(fields[0])]
	return ok
}

// readOnlyArthasCommandHint 生成放行命令列表，让拒绝原因自带可操作的候选。
func readOnlyArthasCommandHint() string {
	names := make([]string, 0, len(readOnlyArthasCommands))
	for name := range readOnlyArthasCommands {
		names = append(names, name)
	}
	// 固定顺序：map 迭代顺序随机，直接拼接会让同一输入产生不同的错误文本，排障时对不上。
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return strings.Join(names, "、")
}
