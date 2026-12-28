package logtail_test

// 本文件验证多行与 gz 经**真实 Collector + Runner** 的行为。
//
// # 为何要端到端再验一次
//
// 多行聚合器单测已验过语义，但“能不能真的接上采集链”是另一件事：
// offset 推进、批次切分、超时冲刷、gzip 去重——这些只在组装后才暴露。

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/logs/logtail"
	"github.com/wcpe/JianManager/internal/worker/logs/tailer"
)

// TestMultilineStacktraceMergedEndToEnd 验 Java 堆栈被合成**一条**事件。
func TestMultilineStacktraceMergedEndToEnd(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "servers", "ml")
	logPath := filepath.Join(workDir, "logs", "latest.log")
	lines := []string{
		`[18:00:01] [Server thread/ERROR]: Could not pass event`,
		"\tat com.example.Book.getTitle(Book.java:16)",
		"\tat com.example.Bootstrap.main(Bootstrap.java:14)",
		`[18:00:02] [Server thread/INFO]: recovered`,
	}
	writeLines(t, logPath, lines...)

	rule, err := tailer.NewMultiline(tailer.MultilineConfig{Pattern: `^\[`, Negate: true})
	if err != nil {
		t.Fatalf("编译多行: %v", err)
	}
	fake := newFakeVL(t)
	runner, err := logtail.Start(context.Background(), logtail.Config{
		Enabled:          true,
		ReadFromHead:     true,
		RegistryPath:     filepath.Join(root, "registry.jsonl"),
		ScanInterval:     30 * time.Millisecond,
		ProgressInterval: 30 * time.Millisecond,
		Bindings:         newBindings(t, workDir),
		Multiline:        rule,
		MultilineTimeout: 50 * time.Millisecond,
	}, fake.client(t), nil)
	if err != nil {
		t.Fatalf("启动: %v", err)
	}
	defer runner.Stop()

	// 4 行原文 ⇒ 2 条事件（1 条堆栈 + 1 条 INFO）。
	if !waitFor(t, 8*time.Second, func() bool { return fake.count() >= 2 }) {
		t.Fatalf("期望 2 条事件（堆栈已合并），实际 %d：%v", fake.count(), fake.snapshot())
	}
	waitWritten(t, runner, 2)
	rows := fake.snapshot()
	require.Len(t, rows, 2)
	require.Equal(t, strings.Join(lines[:3], "\n"), rows[0]["_msg"])
	require.Equal(t, "ERROR", rows[0]["level"])
	require.Equal(t, lines[3], rows[1]["_msg"])
	require.Equal(t, "INFO", rows[1]["level"])
}

// TestGzipArchiveImportedEndToEnd 验历史 gz 归档真的被导入。
func TestGzipArchiveImportedEndToEnd(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "servers", "gz")
	logsDir := filepath.Join(workDir, "logs")
	writeLines(t, filepath.Join(logsDir, "latest.log"), `[18:00:01] [Server thread/INFO]: live`)

	// 造 2 份归档。
	for i, name := range []string{"2026-09-20-10.log.gz", "2026-09-20-11.log.gz"} {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write([]byte("[09:00:0" + string(rune('1'+i)) + "] [Server thread/INFO]: archived-" + name + "\n"))
		_ = zw.Close()
		if err := os.WriteFile(filepath.Join(logsDir, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	fake := newFakeVL(t)
	runner, err := logtail.Start(context.Background(), logtail.Config{
		Enabled:          true,
		ReadFromHead:     true,
		RegistryPath:     filepath.Join(root, "registry.jsonl"),
		ScanInterval:     30 * time.Millisecond,
		ProgressInterval: 30 * time.Millisecond,
		Bindings:         newBindings(t, workDir),
		IncludeGzip:      true,
	}, fake.client(t), nil)
	if err != nil {
		t.Fatalf("启动: %v", err)
	}
	defer runner.Stop()

	// 1 条 live + 2 条归档 = 3 条
	if !waitFor(t, 10*time.Second, func() bool { return fake.count() >= 3 }) {
		t.Fatalf("期望 3 条（live + 2 归档），实际 %d：%v", fake.count(), fake.snapshot())
	}
	waitWritten(t, runner, 3)
	assertNextBatch(t, runner, fake, filepath.Join(logsDir, "latest.log"),
		"[18:00:01] [Server thread/INFO]: live",
		"[09:00:01] [Server thread/INFO]: archived-2026-09-20-10.log.gz",
		"[09:00:02] [Server thread/INFO]: archived-2026-09-20-11.log.gz")
}

// TestGzipNotReadWhenDisabled 验默认不读 gz（用户明确要求实时不碰归档）。
func TestGzipNotReadWhenDisabled(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "servers", "gzoff")
	logsDir := filepath.Join(workDir, "logs")
	writeLines(t, filepath.Join(logsDir, "latest.log"), `[18:00:01] [Server thread/INFO]: live`)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte("[09:00:01] [Server thread/INFO]: should-not-appear\n"))
	_ = zw.Close()
	if err := os.WriteFile(filepath.Join(logsDir, "a.log.gz"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := newFakeVL(t)
	runner, err := logtail.Start(context.Background(), logtail.Config{
		Enabled:          true,
		ReadFromHead:     true,
		RegistryPath:     filepath.Join(root, "registry.jsonl"),
		ScanInterval:     30 * time.Millisecond,
		ProgressInterval: 30 * time.Millisecond,
		Bindings:         newBindings(t, workDir),
		IncludeGzip:      false,
	}, fake.client(t), nil)
	if err != nil {
		t.Fatalf("启动: %v", err)
	}
	defer runner.Stop()

	if !waitFor(t, 8*time.Second, func() bool { return fake.count() >= 1 }) {
		t.Fatalf("live 行未采到")
	}
	waitWritten(t, runner, 1)
	assertNextBatch(t, runner, fake, filepath.Join(logsDir, "latest.log"), "[18:00:01] [Server thread/INFO]: live")
}
