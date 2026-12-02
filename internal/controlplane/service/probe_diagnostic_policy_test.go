package service

import "testing"

func TestIsReadOnlyProbeDiagnostic(t *testing.T) {
	for _, name := range []string{
		"server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle",
		"plugin_list", "plugin_cpu", "log_tail", "log_search", "player_lookup",
	} {
		if !IsReadOnlyProbeDiagnostic(name) {
			t.Errorf("已核对的只读诊断 %q 未放行", name)
		}
	}

	// 只核对名字分类，不构造或执行探针请求。
	for _, name := range []string{
		"", "future_diagnostic", "SERVER_STATUS", " server_status", "server_status ", "thread_dump_extra",
		"gc_stats", "gc_events", "plugin_classes", "plugin_threads",
		"server_command", "arthas_trace", "jfr_start", "artifact_write_chunk",
	} {
		if IsReadOnlyProbeDiagnostic(name) {
			t.Errorf("名单外的探针工具 %q 被放行", name)
		}
	}
}
