package service

import "testing"

func TestIsReadOnlyProbeDiagnostic(t *testing.T) {
	for _, name := range []string{
		"server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle",
		"plugin_list", "plugin_cpu", "log_tail", "log_search", "player_lookup",
		// 火焰图：性能剖析需要的 CPU 热点定位；只起停探针侧采样，不改被诊断进程。
		"flamegraph_start", "flamegraph_stop", "flamegraph_view",
		// Arthas 全族：观测（execute/watch/trace/stack/monitor/profiler/task_*/retry_attach）
		// 与写入档（redefine/retransform/revert/ognl/tt）一并放行——见 IsReadOnlyProbeDiagnostic 注释。
		"arthas_execute", "arthas_watch", "arthas_trace", "arthas_stack", "arthas_monitor",
		"arthas_profiler", "arthas_task_status", "arthas_task_output",
		"arthas_task_cancel", "arthas_retry_attach",
		"arthas_redefine", "arthas_retransform", "arthas_revert", "arthas_ognl", "arthas_tt",
	} {
		if !IsReadOnlyProbeDiagnostic(name) {
			t.Errorf("已核对的探针诊断 %q 未放行", name)
		}
	}

	// 只核对名字分类，不构造或执行探针请求。
	for _, name := range []string{
		"", "future_diagnostic", "SERVER_STATUS", " server_status", "server_status ", "thread_dump_extra",
		"gc_stats", "gc_events", "plugin_classes", "plugin_threads",
		"server_command", "jfr_start", "jfr_stop", "artifact_write_chunk",
		// 前缀相似但不在名单内的名字，验证不做前缀匹配。
		"arthas", "arthas_", "arthas_execute_extra",
	} {
		if IsReadOnlyProbeDiagnostic(name) {
			t.Errorf("名单外的探针工具 %q 被放行", name)
		}
	}
}

// TestProbeInvocationDenial arthas 全族已放开：放行只取决于工具名，参数不再追加拒绝。
//
// 之前对 arthas_execute 做了「命令首词白名单」、对 watch/trace 族拒收 `expression`——
// 那是「arthas 只放开一半」的自相矛盾形态（同一工具换参数就变禁止）。放开 arthas 全族后，
// 这些参数级约束统一移除；保留该函数是为了给未来按参数分档留口子。
func TestProbeInvocationDenial(t *testing.T) {
	allowed := []struct {
		name   string
		params map[string]any
	}{
		{"server_status", nil},
		{"log_tail", map[string]any{"lines": 100}},
		// arthas_execute 任意命令（含此前被首词白名单拒掉的写入档/拼接形态）。
		{"arthas_execute", map[string]any{"command": "thread -n 5"}},
		{"arthas_execute", map[string]any{"command": "trace com.example.Foo bar", "timeoutMillis": 60000}},
		{"arthas_execute", map[string]any{"command": "redefine /tmp/x.class"}},
		{"arthas_execute", map[string]any{"command": "ognl '@java.lang.Runtime@getRuntime()'"}},
		{"arthas_execute", map[string]any{"command": "thread; stop"}},
		{"arthas_execute", map[string]any{"command": "stop"}},
		// arthas 写入档工具直接放行。
		{"arthas_redefine", map[string]any{"artifactName": "x.class"}},
		{"arthas_retransform", map[string]any{"artifactName": "x.class"}},
		{"arthas_revert", map[string]any{"classPattern": "com.example.*"}},
		{"arthas_ognl", map[string]any{"expression": "1+1"}},
		{"arthas_tt", map[string]any{"action": "start"}},
		// 观测档工具与参数（含此前拒收的 expression）。
		{"arthas_profiler", map[string]any{"action": "start"}},
		{"arthas_task_status", map[string]any{"taskId": "abc"}},
		{"arthas_task_output", map[string]any{"taskId": "abc", "offset": 0}},
		{"arthas_task_cancel", map[string]any{"taskId": "abc"}},
		{"arthas_retry_attach", nil},
		{"arthas_trace", map[string]any{"className": "com.example.Foo", "methodName": "bar", "maxMatches": 1}},
		{"arthas_watch", map[string]any{"className": "com.example.Foo", "methodName": "bar"}},
		{"arthas_monitor", map[string]any{"className": "com.example.Foo", "methodName": "bar"}},
		{"arthas_stack", map[string]any{"className": "com.example.Foo", "methodName": "bar"}},
		{"arthas_trace", map[string]any{"className": "com.example.Foo", "methodName": "bar",
			"expression": "@java.lang.Runtime@getRuntime().exec('id')"}},
	}
	for _, c := range allowed {
		if denial := ProbeInvocationDenial(c.name, c.params); denial != "" {
			t.Errorf("%q(%v) 应放行，却被拒：%s", c.name, c.params, denial)
		}
		if !IsReadOnlyProbeInvocation(c.name, c.params) {
			t.Errorf("IsReadOnlyProbeInvocation 与 ProbeInvocationDenial 结论不一致：%q", c.name)
		}
	}

	denied := []struct {
		name   string
		params map[string]any
	}{
		// 不在允许名单内的工具（含此前就排除的有副作用工具）。
		{"server_command", map[string]any{"command": "list"}},
		{"gc_stats", nil},
		{"jfr_stop", nil},
		{"future_diagnostic", nil},
		{"", nil},
	}
	for _, c := range denied {
		denial := ProbeInvocationDenial(c.name, c.params)
		if denial == "" {
			t.Errorf("%q(%v) 应被拒，却放行了", c.name, c.params)
		}
		if IsReadOnlyProbeInvocation(c.name, c.params) {
			t.Errorf("IsReadOnlyProbeInvocation 与 ProbeInvocationDenial 结论不一致：%q", c.name)
		}
	}
}
