package service

import (
	"strings"
	"testing"
)

func TestIsReadOnlyProbeDiagnostic(t *testing.T) {
	for _, name := range []string{
		"server_status", "thread_top", "thread_dump", "thread_deadlocks", "diagnostic_bundle",
		"plugin_list", "plugin_cpu", "log_tail", "log_search", "player_lookup",
		// 火焰图：性能剖析需要的 CPU 热点定位；只起停探针侧采样，不改被诊断进程。
		"flamegraph_start", "flamegraph_stop", "flamegraph_view",
		// Arthas 观测族：只挂观测增强或读任务表，结束后由 Arthas reset 撤销。
		"arthas_execute", "arthas_watch", "arthas_trace", "arthas_stack", "arthas_monitor",
		"arthas_profiler", "arthas_task_status", "arthas_task_output",
		"arthas_task_cancel", "arthas_retry_attach",
	} {
		if !IsReadOnlyProbeDiagnostic(name) {
			t.Errorf("已核对的只读诊断 %q 未放行", name)
		}
	}

	// 只核对名字分类，不构造或执行探针请求。
	for _, name := range []string{
		"", "future_diagnostic", "SERVER_STATUS", " server_status", "server_status ", "thread_dump_extra",
		"gc_stats", "gc_events", "plugin_classes", "plugin_threads",
		"server_command", "jfr_start", "artifact_write_chunk",
		// Arthas 写入档：改字节码 / 任意表达式执行 / 有状态录制。
		"arthas_redefine", "arthas_retransform", "arthas_revert", "arthas_ognl", "arthas_tt",
		// 前缀相似但不在名单内的名字，验证不做前缀匹配。
		"arthas", "arthas_", "arthas_execute_extra",
	} {
		if IsReadOnlyProbeDiagnostic(name) {
			t.Errorf("名单外的探针工具 %q 被放行", name)
		}
	}
}

// TestIsReadOnlyArthasCommand 只读命令白名单按首词判定，并拒收任何拼接符号。
//
// 这条白名单是 arthas_execute 唯一的内容约束：探针侧接受任意 Arthas 原始命令，
// 所以 `redefine` / `ognl` 只能靠这里挡。
func TestIsReadOnlyArthasCommand(t *testing.T) {
	for _, command := range []string{
		"trace com.example.Foo bar",
		"watch com.example.Foo bar",
		"monitor -c 5 com.example.Foo bar",
		"stack com.example.Foo bar",
		"profiler start",
		"profiler stop",
		"thread",
		"thread -n 3",
		"jvm",
		"sc *com.example*",
		"sm com.example.Foo bar",
		"getstatic com.example.Foo CONST",
		"version",
		// 大小写与前后空白不影响判定。
		"  THREAD  ",
		"\ttrace\tcom.example.Foo bar",
	} {
		if !IsReadOnlyArthasCommand(command) {
			t.Errorf("只读命令 %q 被拒绝", command)
		}
	}

	for _, command := range []string{
		"",
		"   ",
		// 改写或撤销字节码。
		"redefine /tmp/x.class",
		"retransform /tmp/x.class",
		"reset",
		// 任意表达式执行。
		"ognl '@java.lang.Runtime@getRuntime().exec(\"id\")'",
		"vmtool --action forceGc",
		// 大文件可能耗尽共享磁盘空间。
		"heapdump /tmp/x.hprof",
		"dump com.example.Foo",
		// 同一命令名既可读也可写，首词白名单区分不了，保守拒绝。
		"logger",
		"logger --name ROOT --level DEBUG",
		"vmoption PrintGC true",
		"sysprop user.dir /tmp",
		// 关闭调试通道 / 切换 unsafe 模式。
		"stop",
		"shutdown",
		"options unsafe true",
		// 非交互内存 shell 下 dashboard 会持续刷新不返回，占住并发任务槽到超时。
		"dashboard",
		// 拼接符号一律拒绝：白名单只校验首词，拼上第二条命令就绕过了。
		"thread; redefine /tmp/x.class",
		"thread | grep main",
		"trace Foo bar && stop",
		"trace Foo bar || stop",
		"thread `whoami`",
		"thread $(whoami)",
		// 首词不在名单内。
		"cat /etc/passwd",
		"session",
		"tunnel",
	} {
		if IsReadOnlyArthasCommand(command) {
			t.Errorf("非只读命令 %q 被放行", command)
		}
	}
}

// TestProbeInvocationDenial arthas_execute 与 watch/trace 族的放行必须看参数而非只看名字。
func TestProbeInvocationDenial(t *testing.T) {
	allowed := []struct {
		name   string
		params map[string]any
	}{
		{"server_status", nil},
		{"log_tail", map[string]any{"lines": 100}},
		{"arthas_execute", map[string]any{"command": "thread -n 5"}},
		{"arthas_execute", map[string]any{"command": "trace com.example.Foo bar", "timeoutMillis": 60000}},
		{"arthas_profiler", map[string]any{"action": "start"}},
		{"arthas_task_status", map[string]any{"taskId": "abc"}},
		{"arthas_task_output", map[string]any{"taskId": "abc", "offset": 0}},
		{"arthas_task_cancel", map[string]any{"taskId": "abc"}},
		{"arthas_retry_attach", nil},
		// 方法观测不带 expression：正是排查 CPU 热点的常规用法。
		{"arthas_trace", map[string]any{"className": "com.example.Foo", "methodName": "bar", "maxMatches": 1}},
		{"arthas_watch", map[string]any{"className": "com.example.Foo", "methodName": "bar"}},
		{"arthas_monitor", map[string]any{"className": "com.example.Foo", "methodName": "bar"}},
		{"arthas_stack", map[string]any{"className": "com.example.Foo", "methodName": "bar"}},
		// expression 为空或纯空白不算提供表达式。
		{"arthas_trace", map[string]any{"className": "com.example.Foo", "methodName": "bar", "expression": "   "}},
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
		// 工具名本身在黑名单。
		{"arthas_redefine", map[string]any{"artifactName": "x.class"}},
		{"arthas_ognl", map[string]any{"expression": "1+1"}},
		{"server_command", map[string]any{"command": "list"}},
		{"gc_stats", nil},
		{"jfr_stop", nil},
		// 名字放行但命令正文是写操作——只判名字会漏掉这两种。
		{"arthas_execute", map[string]any{"command": "redefine /tmp/x.class"}},
		{"arthas_execute", map[string]any{"command": "ognl '@java.lang.Runtime@getRuntime()'"}},
		{"arthas_execute", map[string]any{"command": "thread; stop"}},
		{"arthas_execute", map[string]any{}},
		{"arthas_execute", map[string]any{"command": 42}},
		// watch/trace 族的 expression 等价于 arthas_ognl。
		{"arthas_trace", map[string]any{"className": "com.example.Foo", "methodName": "bar",
			"expression": "@java.lang.Runtime@getRuntime().exec('id')"}},
		{"arthas_watch", map[string]any{"className": "com.example.Foo", "methodName": "bar",
			"expression": "#cost > 100"}},
		{"arthas_monitor", map[string]any{"className": "com.example.Foo", "methodName": "bar",
			"expression": "params[0]"}},
		{"arthas_stack", map[string]any{"className": "com.example.Foo", "methodName": "bar",
			"expression": "true"}},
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

// TestProbeInvocationDenial_MessageIsActionable 拒绝文本要能直接指导下一步：
// 只读命令列表必须真的出现在原因里，否则调用方还得回去翻代码。
func TestProbeInvocationDenial_MessageIsActionable(t *testing.T) {
	denial := ProbeInvocationDenial("arthas_execute", map[string]any{"command": "redefine /tmp/x.class"})
	if denial == "" {
		t.Fatal("redefine 应被拒")
	}
	for _, want := range []string{"trace", "thread", "profiler"} {
		if !strings.Contains(denial, want) {
			t.Errorf("拒绝原因应列出只读命令 %q，实际：%s", want, denial)
		}
	}

	// 同一输入必须产生同一文本（map 迭代顺序随机会让排障时的文本对不上）。
	first := ProbeInvocationDenial("arthas_execute", map[string]any{"command": "stop"})
	for i := 0; i < 20; i++ {
		if got := ProbeInvocationDenial("arthas_execute", map[string]any{"command": "stop"}); got != first {
			t.Fatalf("拒绝文本不稳定：\n%s\n%s", first, got)
		}
	}
}
