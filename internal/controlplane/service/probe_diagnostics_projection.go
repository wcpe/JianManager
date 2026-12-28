package service

import (
	"regexp"
	"strconv"
)

const redactedDiagnostic = "[REDACTED]"

type diagnosticThread struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	State        string   `json:"state"`
	CPUTimeNanos *int64   `json:"cpuTimeNanos"`
	Stack        []string `json:"stack"`
}

// 线程名可被插件设置为任意文本，只识别常见的系统线程，其余用已有线程编号指代。
var diagnosticThreadName = regexp.MustCompile(`^(?:main|Server thread|Server console handler|Server Watchdog|Watchdog Thread|` +
	`Reference Handler|Finalizer|Signal Dispatcher|Notification Thread|Common-Cleaner|Attach Listener|` +
	`Thread-\d+|pool-\d+-thread-\d+|Worker-(?:Main-)?\d+|ForkJoinPool(?:\.commonPool|-\d+)-worker-\d+|` +
	`(?:Netty (?:Server|Epoll Server|Client) IO|User Authenticator|Region Scheduler Thread|Folia Region Scheduler Thread) #?\d+|` +
	`ServerProbe-(?:MCP-Audit|Bridge|Metrics|Scheduler)(?:-\d+)?)$`)

// 仅保留类的短名与方法名，舍弃模块、类加载器、包路径、源文件及行号。
var diagnosticFrame = regexp.MustCompile(`^(?:[A-Za-z0-9_.$@+-]+/{1,2})?(?:[A-Za-z_$][\w$]*\.)*([A-Z_$][\w$]*)\.([A-Za-z_$][\w$]*)\([^()\r\n]*\)$`)

type diagnosticThreadPage struct {
	Threads []diagnosticThread `json:"threads"`
}

func (q diagnosticsQuery) threads(call diagnosticsRPC) ProbeDiagnosticsResult {
	var raw struct {
		Threads, Deadlocked []diagnosticThread
		Truncated           bool
	}
	if reason := call(q.tool, struct{}{}, &raw); reason != "" {
		return diagnosticFailure(reason)
	}
	rows := raw.Threads
	if q.tool == "thread_deadlocks" {
		rows = raw.Deadlocked
	}
	if rows == nil {
		return diagnosticFailure(diagnosticUpstream)
	}
	// 探针的线程榜和死锁列表最多各取 128 条，并非每个模式都会附带截断标志。
	truncated := raw.Truncated || len(rows) >= 128
	threads := make([]diagnosticThread, 0, min(len(rows), q.limit))
	for _, row := range rows {
		if row.ID <= 0 || row.Name == "" || (row.CPUTimeNanos != nil && *row.CPUTimeNanos < 0) {
			return diagnosticFailure(diagnosticUpstream)
		}
		switch row.State {
		case "NEW", "RUNNABLE", "BLOCKED", "WAITING", "TIMED_WAITING", "TERMINATED":
		default:
			return diagnosticFailure(diagnosticUpstream)
		}
		if q.threadID != nil && *q.threadID != row.ID {
			continue
		}
		if len(threads) == q.limit {
			truncated = true
			break
		}
		if len(row.Name) > 64 || !diagnosticThreadName.MatchString(row.Name) {
			row.Name = "Thread-" + strconv.FormatInt(row.ID, 10)
			truncated = true
		}
		var clipped bool
		row.Stack, clipped = summarizeDiagnosticStack(row.Stack)
		truncated = truncated || clipped
		threads = append(threads, row)
	}
	return diagnosticSuccess(diagnosticThreadPage{Threads: threads}, truncated)
}

func summarizeDiagnosticStack(stack []string) ([]string, bool) {
	// 200 条线程各保留至多 8 个百字节的 ASCII 摘要，为响应信封和其他字段留足空间。
	frames := make([]string, 0, min(len(stack), 8))
	clipped := len(stack) > 8
	for _, frame := range stack[:min(len(stack), 8)] {
		if len(frame) > 512 {
			clipped = true
			continue
		}
		match := diagnosticFrame.FindStringSubmatch(frame)
		if match == nil || len(match[1])+1+len(match[2]) > 100 {
			clipped = true
			continue
		}
		frames = append(frames, match[1]+"."+match[2])
	}
	return frames, clipped
}

type diagnosticPlayer struct {
	Online         *bool    `json:"online"`
	Ping           *int     `json:"ping"`
	Health         *float64 `json:"health"`
	FoodLevel      *int     `json:"foodLevel"`
	XPLevel        *int     `json:"xpLevel"`
	GameMode       string   `json:"gameMode"`
	InventoryCount *int     `json:"inventoryCount"`
}

func (q diagnosticsQuery) player(call diagnosticsRPC) ProbeDiagnosticsResult {
	args := struct {
		Name string `json:"name"`
	}{q.name}
	var raw struct {
		diagnosticPlayer
		Inventory []struct{}
	}
	if reason := call(q.tool, args, &raw); reason != "" {
		return diagnosticFailure(reason)
	}
	if raw.Online == nil {
		return diagnosticFailure(diagnosticUpstream)
	}
	if !*raw.Online {
		return diagnosticSuccess(diagnosticPlayer{Online: raw.Online}, false)
	}
	player := raw.diagnosticPlayer
	switch player.GameMode {
	case "SURVIVAL", "CREATIVE", "ADVENTURE", "SPECTATOR", "":
	default:
		return diagnosticFailure(diagnosticUpstream)
	}
	// 背包条目只计数，不反序列化物品属性。缺测与已确认空背包不能混淆。
	player.InventoryCount = nil
	if raw.Inventory != nil {
		count := len(raw.Inventory)
		player.InventoryCount = &count
	}
	return diagnosticSuccess(player, false)
}

type diagnosticLogLine struct {
	LineNumber *int64 `json:"lineNumber"`
	Offset     *int64 `json:"offset"`
	Text       string `json:"text"`
}

type diagnosticLogPage struct {
	Lines            []diagnosticLogLine `json:"lines"`
	NextOffset       *int64              `json:"nextOffset"`
	LineNumbersExact bool                `json:"lineNumbersExact"`
}

func (q diagnosticsQuery) logs(call diagnosticsRPC) ProbeDiagnosticsResult {
	var args any = struct {
		Lines int `json:"lines"`
	}{q.limit}
	if q.tool == "log_search" {
		args = struct {
			Keyword     string `json:"keyword"`
			SinceOffset int64  `json:"sinceOffset"`
			MaxLines    int    `json:"maxLines"`
		}{q.keyword, q.offset, q.limit}
	}
	type rawLine struct {
		LineNumber, Offset *int64
		Text               *string
	}
	var raw struct {
		Lines, Hits                 []rawLine
		NextOffset                  *int64
		LineNumbersExact, Truncated bool
	}
	if reason := call(q.tool, args, &raw); reason != "" {
		return diagnosticFailure(reason)
	}
	rows := raw.Lines
	var page diagnosticLogPage
	if q.tool == "log_search" {
		rows = raw.Hits
		if len(rows) > q.limit {
			// 上游多给行时，下一页从首条未展示命中的实际字节位置继续，不能跳过它。
			raw.NextOffset = rows[q.limit].Offset
			rows = rows[:q.limit]
		}
		if raw.NextOffset == nil || *raw.NextOffset < 0 {
			return diagnosticFailure(diagnosticUpstream)
		}
		if *raw.NextOffset > q.offset {
			page.NextOffset = raw.NextOffset
		}
	} else {
		page.LineNumbersExact = raw.LineNumbersExact
		if len(rows) > q.limit {
			rows = rows[len(rows)-q.limit:]
		}
	}
	if rows == nil {
		return diagnosticFailure(diagnosticUpstream)
	}
	page.Lines = make([]diagnosticLogLine, len(rows))
	truncated := raw.Truncated || len(rows) >= q.limit
	for i, row := range rows {
		if row.Text == nil {
			return diagnosticFailure(diagnosticUpstream)
		}
		line := &page.Lines[i]
		if q.tool == "log_search" {
			if row.Offset == nil || *row.Offset < q.offset {
				return diagnosticFailure(diagnosticUpstream)
			}
			line.Offset = row.Offset
		} else {
			if row.LineNumber == nil || *row.LineNumber <= 0 {
				return diagnosticFailure(diagnosticUpstream)
			}
			line.LineNumber = row.LineNumber
		}
		line.Text = summarizeDiagnosticLog(*row.Text)
		truncated = truncated || line.Text == redactedDiagnostic
	}
	return diagnosticSuccess(page, truncated)
}

// 仅识别完整的标准事件。不能从任意文本提取看似安全的子串，聊天、命令或凭据也可能包含它们。
var (
	diagnosticLogPrefix    = regexp.MustCompile(`^(?:\[\d{2}:\d{2}:\d{2}(?:\.\d{3})?\] )?\[(?:Server thread|main|Async Chat Thread|Worker Main Thread)/(?:INFO|WARN|ERROR)\]: `)
	diagnosticSimplePrefix = regexp.MustCompile(`^\[(?:INFO|WARN|ERROR)\]: `)
	diagnosticPluginEvent  = regexp.MustCompile(`^(?:\[([A-Za-z][\w-]{0,47})\] )?(Enabling|Disabling|Loading(?: server plugin)?) ([A-Za-z][\w-]{0,47})(?: v?\d{1,4}(?:\.\d{1,4}){1,3}(?:[-+][A-Za-z0-9.]{1,32})*)?$`)
	diagnosticStartup      = regexp.MustCompile(`^Done \(\d+(?:\.\d+)?s\)! For help, type "help"$`)
	diagnosticOverload     = regexp.MustCompile(`^Can't keep up! Is the server overloaded\? Running \d+ms or \d+ ticks behind$`)
	diagnosticException    = regexp.MustCompile(`^(?:Caused by: )?(?:java\.(?:lang|io|net|util\.concurrent)\.)?(OutOfMemoryError|StackOverflowError|NullPointerException|IllegalStateException|IllegalArgumentException|IOException|SocketTimeoutException|TimeoutException|InterruptedException|ClassNotFoundException)(?:: (?:Java heap space|GC overhead limit exceeded|Metaspace|Read timed out))?$`)
)

func summarizeDiagnosticLog(line string) string {
	if len(line) > 512 {
		return redactedDiagnostic
	}
	line = diagnosticLogPrefix.ReplaceAllString(line, "")
	line = diagnosticSimplePrefix.ReplaceAllString(line, "")
	switch line {
	case "Stopping server", "Saving players", "Saving worlds", "Starting Minecraft server", "Preparing start region":
		return line
	}
	if match := diagnosticPluginEvent.FindStringSubmatch(line); match != nil && (match[1] == "" || match[1] == match[3]) {
		if match[3] == "ServerProbe" {
			return match[2] + " ServerProbe"
		}
		return match[2] + " plugin"
	}
	if diagnosticStartup.MatchString(line) {
		return "Server started"
	}
	if diagnosticOverload.MatchString(line) {
		return "Server overloaded"
	}
	if match := diagnosticException.FindStringSubmatch(line); match != nil {
		return match[1]
	}
	return redactedDiagnostic
}
