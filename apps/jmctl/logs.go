package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type logCLIArgs struct {
	componentTarget
	lines  int
	follow bool
	json   bool
}

func parseLogsArgs(role string, args []string) (logCLIArgs, error) {
	out := logCLIArgs{lines: 100}
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--lines":
			if i+1 >= len(args) {
				return out, fmt.Errorf("%w: logs: --lines 需要参数", errUsage)
			}
			n, err := parseLinesFlag(args[i+1])
			if err != nil {
				return out, fmt.Errorf("%w: logs: %v", errUsage, err)
			}
			out.lines = n
			i++
		case strings.HasPrefix(a, "--lines="):
			n, err := parseLinesFlag(strings.TrimPrefix(a, "--lines="))
			if err != nil {
				return out, fmt.Errorf("%w: logs: %v", errUsage, err)
			}
			out.lines = n
		case a == "-f" || a == "--follow":
			out.follow = true
		case a == "--json":
			out.json = true
		default:
			filtered = append(filtered, a)
		}
	}
	if out.follow && out.json {
		return out, fmt.Errorf("%w: logs: --follow 不支持 --json", errUsage)
	}
	target, err := parseComponentTargetArgs("logs", role, filtered)
	if err != nil {
		return out, err
	}
	out.componentTarget = target
	return out, nil
}

var sensitiveLogValue = regexp.MustCompile(`(?i)(\b(?:[\w-]*(?:token|password|passwd|credentials?|secret|api[_-]?key)|authorization)\b["']?\s*[:=]\s*)(?:(?:bearer|basic)\s+)?(?:"(?:[^"\\]|\\.)*"|'[^']*'|[^\s,;&]+)`)

func redactLogLine(line string) string {
	return sensitiveLogValue.ReplaceAllString(line, `${1}"***"`)
}

// logTailStart 从末尾分块寻找起点，不把大日志的历史内容读入内存。
func logTailStart(r io.ReaderAt, size int64, lines int) (int64, error) {
	if lines == 0 {
		return size, nil
	}
	buf := make([]byte, 32*1024)
	for end := size; end > 0; {
		start := max(int64(0), end-int64(len(buf)))
		block := buf[:end-start]
		if _, err := r.ReadAt(block, start); err != nil {
			return 0, err
		}
		for i := len(block) - 1; i >= 0; i-- {
			if block[i] == '\n' && start+int64(i) != size-1 {
				lines--
				if lines == 0 {
					return start + int64(i) + 1, nil
				}
			}
		}
		end = start
	}
	return 0, nil
}

// logCursor 以同一次 Stat 的大小限定读取范围并记录偏移，防止漏掉打印期间的追加。
// 不跨轮询持有文件句柄，否则 Windows 上的日志重命名会失败。
type logCursor struct {
	info     os.FileInfo
	marker   string
	fragment string
}

// 原地截断后可能在两次轮询间重新长到旧大小以上，额外核对上次读取的末尾。
func logMarker(f *os.File, size int64) (string, error) {
	buf := make([]byte, min(size, 64))
	_, err := f.ReadAt(buf, size-int64(len(buf)))
	return string(buf), err
}

func (c *logCursor) start(f *os.File, info os.FileInfo, lines int) (int64, error) {
	if c.info == nil {
		offset, err := logTailStart(f, info.Size(), lines)
		if err != nil {
			return 0, fmt.Errorf("定位日志末尾失败: %w", err)
		}
		return offset, nil
	}
	if !os.SameFile(c.info, info) || info.Size() < c.info.Size() {
		return 0, nil
	}
	marker, err := logMarker(f, c.info.Size())
	if err != nil {
		return 0, fmt.Errorf("检查日志截断失败: %w", err)
	}
	if marker != c.marker {
		return 0, nil
	}
	return c.info.Size(), nil
}

func (c *logCursor) read(path string, lines int, follow bool, emit func(string) error) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := rejectInstallLinks(abs); err != nil {
		return err
	}
	// 打开前也检查文件类型，避免依赖命名管道写端而阻塞。
	if entry, err := os.Lstat(abs); err == nil && !entry.Mode().IsRegular() {
		return fmt.Errorf("日志路径不是普通文件: %s", path)
	}
	f, err := os.Open(abs)
	if err != nil {
		if os.IsNotExist(err) {
			if c.info != nil {
				return nil // 轮转时短暂无活跃文件，等待下次轮询。
			}
			return fmt.Errorf("日志文件不存在，请检查系统服务事件或日志: %w", err)
		}
		return fmt.Errorf("打开日志失败: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("读取日志属性失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("日志路径不是普通文件: %s", path)
	}
	start, err := c.start(f, info, lines)
	if err != nil {
		return err
	}
	if follow {
		c.marker, err = logMarker(f, info.Size())
		if err != nil {
			return fmt.Errorf("记录日志位置失败: %w", err)
		}
	}
	if start == 0 && c.fragment != "" {
		if err := emit(redactLogLine(c.fragment)); err != nil {
			return err
		}
		c.fragment = ""
	}
	// 只读取本次快照内的字节，长行不受 Scanner 默认 64 KiB 限制。
	if err := c.scan(io.NewSectionReader(f, start, info.Size()-start), follow, emit); err != nil {
		return err
	}
	c.info = info
	return nil
}

func (c *logCursor) scan(src io.Reader, follow bool, emit func(string) error) error {
	r := bufio.NewReader(src)
	for {
		line, err := r.ReadString('\n')
		if err != nil && err != io.EOF {
			return fmt.Errorf("读取日志失败: %w", err)
		}
		if len(line) > 0 {
			line = c.fragment + line
			c.fragment = ""
			if follow && err == io.EOF {
				c.fragment = line
				break
			}
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if err := emit(redactLogLine(line)); err != nil {
				return err
			}
		}
		if err == io.EOF {
			break
		}
	}
	return nil
}

func readTail(path string, lines int) ([]string, error) {
	tail := make([]string, 0, lines)
	var cursor logCursor
	err := cursor.read(path, lines, false, func(line string) error {
		tail = append(tail, line)
		return nil
	})
	return tail, err
}

func runJmctlLogs(role string, args []string) error {
	opts, err := parseLogsArgs(role, args)
	if err != nil {
		return err
	}
	path := componentLogPath(opts.componentTarget)
	if opts.json {
		lines, err := readTail(path, opts.lines)
		if err != nil {
			return err
		}
		return printJSONValue(map[string]any{"role": opts.Role, "worker": opts.Worker, "path": path, "lines": lines, "follow": opts.follow})
	}
	if opts.follow {
		return followLog(context.Background(), path, opts.lines)
	}
	var cursor logCursor
	return cursor.read(path, opts.lines, false, printLogLine)
}

func printLogLine(line string) error {
	_, err := fmt.Println(line)
	return err
}

func followLog(parent context.Context, path string, lines int) error {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	var cursor logCursor
	for {
		if err := cursor.read(path, lines, true, printLogLine); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			if cursor.fragment != "" {
				return printLogLine(redactLogLine(cursor.fragment))
			}
			return nil
		case <-ticker.C:
		}
	}
}
