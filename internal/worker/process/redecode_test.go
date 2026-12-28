package process

import (
	"github.com/stretchr/testify/require"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func redrawText(chunks []RedecodeChunk) string {
	var b strings.Builder
	for _, chunk := range chunks {
		b.WriteString(chunk.Data)
	}
	return b.String()
}

// gbkEncode 测试助手：把UTF-8中文转成GBK字节（复用包内转码能力反向构造）。
func gbkEncode(t *testing.T, s string) []byte {
	t.Helper()
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if r < 0x80 {
			out = append(out, byte(r))
			continue
		}
		// 测试只覆盖常见汉字：借 GB18030 编码器标准库行为手查表不现实，
		// 用 decodeGBStream 的逆过程不可靠——改为直接内置本测试需要的字符映射。
		m, ok := testGBKTable[r]
		if !ok {
			t.Fatalf("测试字符 %q 未在 GBK 映射表登记", string(r))
		}
		out = append(out, byte(m>>8), byte(m&0xff))
	}
	return out
}

// testGBKTable 仅登记测试用到的字符：停/通/系/统/状/失/败/止。
var testGBKTable = map[rune]uint16{
	'停': 0xCDA3, '通': 0xCDA8, '系': 0xCFB5, '统': 0xCDB3,
	'状': 0xD7B4, '失': 0xCAA7, '败': 0xB0DC, '止': 0xD6B9,
}

// TestRedecodeOutput_RawReplayUTF8ToGBK 覆盖核心场景：GBK 流被误判为 UTF-8 显示乱码，
// 人工按 GBK 重解后历史输出还原为正确中文。
func TestRedecodeOutput_RawReplayUTF8ToGBK(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")

	// GBK 原始字节经过自动解码（钉到 utf8 时原样保留/替换），原始帧必须留存。
	raw := gbkEncode(t, "系统停止\n")
	_ = m.decodeOutput("inst-1", "stdout", raw)

	chunks, ok := m.RedecodeOutput("inst-1", "gbk")
	if !ok {
		t.Fatal("有留存输出时重解应成功")
	}
	if text := redrawText(chunks); text != "系统停止\n" {
		t.Fatalf("重解应还原 GBK 中文，得到: %q", text)
	}
}

// TestRedecodeOutput_FlipsLiveDecoder 覆盖重解后存活解码器钉死：后续输出按新编码解码。
func TestRedecodeOutput_FlipsLiveDecoder(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")

	_ = m.decodeOutput("inst-1", "stdout", gbkEncode(t, "系统\n"))
	if _, ok := m.RedecodeOutput("inst-1", "gbk"); !ok {
		t.Fatal("重解应成功")
	}

	// 翻转后新的 GBK 输出应直接正确解码（钉死 GBK）。
	out := string(m.decodeOutput("inst-1", "stdout", gbkEncode(t, "停止\n")))
	if out != "停止\n" {
		t.Fatalf("翻转后存活解码器应按 GBK 解码，得到: %q", out)
	}
}

// TestRedecodeOutput_DoesNotWriteTypeMemory 覆盖越权防线：人工裁决只作用于本实例。
func TestRedecodeOutput_DoesNotWriteTypeMemory(t *testing.T) {
	m := NewManager(t.TempDir())
	memPath := t.TempDir() + "/mem.json"
	m.SetEncodingMemoryPath(memPath)
	m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")

	_ = m.decodeOutput("inst-1", "stdout", []byte("hello\n"))
	if _, ok := m.RedecodeOutput("inst-1", "gbk"); !ok {
		t.Fatal("重解应成功")
	}

	m.outputDecodersMu.Lock()
	mem := m.encodingMemory
	m.outputDecodersMu.Unlock()
	if mem == nil {
		t.Fatal("记忆应已启用")
	}
	key := encodingMemoryKey("minecraft_java", "daemon", "java -jar server.jar")
	if got := mem.lookup(key); got != "" {
		t.Fatalf("人工重解不得写节点级类型记忆，得到: %q", got)
	}
}

// TestRedecodeOutput_RejectsBadCharset 覆盖非法编码拒绝。
func TestRedecodeOutput_RejectsBadCharset(t *testing.T) {
	m := NewManager(t.TempDir())
	_ = m.decodeOutput("inst-1", "stdout", []byte("hello\n"))
	if _, ok := m.RedecodeOutput("inst-1", "latin1"); ok {
		t.Fatal("非法编码应拒绝")
	}
}

// TestRedecodeOutput_NoOutput 覆盖无留存输出返回 ok=false。
func TestRedecodeOutput_NoOutput(t *testing.T) {
	m := NewManager(t.TempDir())
	if _, ok := m.RedecodeOutput("inst-x", "gbk"); ok {
		t.Fatal("无留存输出应 ok=false")
	}
}

// TestRedecodeOutput_EpochClearsRaw 覆盖新运行纪元清空原始留存：
// 上一轮输出不得翻进新一轮的重绘。
func TestRedecodeOutput_EpochClearsRaw(t *testing.T) {
	m := NewManager(t.TempDir())
	_ = m.decodeOutput("inst-1", "stdout", gbkEncode(t, "系统\n"))
	m.resetOutputDecoder("inst-1")
	if _, ok := m.RedecodeOutput("inst-1", "gbk"); ok {
		t.Fatal("新纪元后上一轮原始留存应已清空")
	}
}

// TestRedecodeOutput_FutureStreamAlsoPinned 回归（review）：只有 stdout 输出过时重解，
// stderr 尚未有解码器可翻——其首个解码器必须同样钉到人工裁决编码，
// 否则显式配错编码的实例在另一条流首次输出时继续乱码。
func TestRedecodeOutput_FutureStreamAlsoPinned(t *testing.T) {
	m := NewManager(t.TempDir())
	// 显式钉错：实例配置 utf8，实际输出 GBK。
	m.SetConsoleEncoding("inst-1", "utf8", "minecraft_java", "daemon", "java -jar server.jar")
	_ = m.decodeOutput("inst-1", "stdout", gbkEncode(t, "系统\n"))

	if _, ok := m.RedecodeOutput("inst-1", "gbk"); !ok {
		t.Fatal("重解应成功")
	}
	// stderr 首次输出（此前无解码器）：必须按人工裁决的 GBK 解码。
	out := string(m.decodeOutput("inst-1", "stderr", gbkEncode(t, "失败\n")))
	if out != "失败\n" {
		t.Fatalf("重解后新流应按裁决编码解码，得到: %q", out)
	}
}

// TestRedecodeOutput_PreservesSplitCharacterState 回归（review）：重解恰好落在
// 多字节字符中间时，存活解码器必须从原始帧重放继承完整字符边界状态；
// 否则后续半个字会变成孤立 continuation byte，控制台与日志采集一起损坏。
func TestRedecodeOutput_PreservesSplitCharacterState(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")

	utf8Bytes := []byte("中")
	_ = m.decodeOutput("inst-1", "stdout", utf8Bytes[:2])
	chunks, ok := m.RedecodeOutput("inst-1", "utf8")
	if !ok {
		t.Fatal("重解应成功")
	}
	if text := redrawText(chunks); text != "" {
		t.Fatalf("存活流的未完成字符不得提前 Flush 成替换符，重绘得到: %q", text)
	}

	out := string(m.decodeOutput("inst-1", "stdout", utf8Bytes[2:]))
	if out != "中" {
		t.Fatalf("重解后的存活解码器应拼接被切断的 UTF-8 字符，得到: %q", out)
	}
}

// TestRedecodeOutput_ChunksPreserveStreams 回归（review）：重绘必须保留按帧交织的
// stdout/stderr 身份；拼成单个 stdout 文本会把跨流半行并成一行，并让未带前缀的
// stderr 诊断丢掉 ERROR 分类。
func TestRedecodeOutput_ChunksPreserveStreams(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")

	_ = m.decodeOutput("inst-1", "stdout", []byte("Loading "))
	_ = m.decodeOutput("inst-1", "stderr", []byte("Permission denied\n"))
	chunks, ok := m.RedecodeOutput("inst-1", "utf8")
	if !ok {
		t.Fatal("重解应成功")
	}
	if len(chunks) < 2 {
		t.Fatalf("跨流重绘应保留分块身份，得到: %#v", chunks)
	}
	if chunks[0].Stream != "stdout" || chunks[1].Stream != "stderr" {
		t.Fatalf("重绘分块流身份错误: %#v", chunks)
	}
}

// TestRemoveInstanceFreesRawRing 回归（review）：实例删除必须回收原始输出留存，
// 否则建删循环无界累积内存；流解码器不在移除时强删——它在流 EOF 排空时自清，
// 强删会让 EOF 排空找不到解码器、丢失无换行的末行尾部输出。
func TestRemoveInstanceFreesRawRing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.TempDir())
		m.mu.Lock()
		m.instances["inst-1"] = &Instance{UUID: "inst-1", Name: "inst-1"}
		inst := m.instances["inst-1"]
		m.mu.Unlock()

		_ = m.decodeOutput("inst-1", "stdout", gbkEncode(t, "系统\n"))
		m.outputDecodersMu.Lock()
		_, hasRing := m.rawRings["inst-1"]
		m.outputDecodersMu.Unlock()
		if !hasRing {
			t.Fatal("前置：输出后应有原始留存")
		}
		// 合成实例无真实管道，EOF 永不到达：模拟 waitLoop 的流 EOF 排空在移除前发生，
		// 避免 removeLocked 的排空等待走满超时。
		go func() {
			time.Sleep(50 * time.Millisecond)
			m.flushOutputDecoder("inst-1", "stdout")
			m.flushOutputDecoder("inst-1", "stderr")
		}()

		if err := m.removeLocked("inst-1", inst); err != nil {
			t.Fatalf("移除实例失败: %v", err)
		}
		m.outputDecodersMu.Lock()
		_, ringLeft := m.rawRings["inst-1"]
		m.outputDecodersMu.Unlock()
		if ringLeft {
			t.Fatal("实例移除后原始输出留存应回收")
		}
	})
}

// TestRemoveWaitsForEOFFlushAndPreservesTail 回归（review）：删除实例必须等输出流
// EOF 排空后再回收——尾部（无换行末行）由 waitLoop 的排空交付，抢先回收会丢失它。
func TestRemoveWaitsForEOFFlushAndPreservesTail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.TempDir())
		m.mu.Lock()
		m.instances["inst-1"] = &Instance{UUID: "inst-1", Name: "inst-1"}
		inst := m.instances["inst-1"]
		m.mu.Unlock()

		var mu sync.Mutex
		var got []byte
		m.SetOutputHandler(func(id, stream string, data []byte) {
			if id != "inst-1" {
				return
			}
			mu.Lock()
			got = append(got, data...)
			mu.Unlock()
		})

		// 无换行末行进解码器缓存（ASCII 直通路径会立即交付，故这里直接用解码器内部
		// 缓存语义：写入不完整行后再无后续—— flush 时才交付的内容即以不完整多字节字符
		// 形式残存。改用不完整 GBK 尾字节确保内容留在解码器内）。
		_ = m.decodeOutput("inst-1", "stdout", []byte("tail-marker-\xe4\xb8"))

		// 模拟真实时序：waitLoop 在进程被强杀后 100ms 才走到 EOF 排空。
		flushed := make(chan struct{})
		go func() {
			time.Sleep(100 * time.Millisecond)
			m.flushOutputStreams("inst-1")
			close(flushed)
		}()

		start := time.Now()
		if err := m.removeLocked("inst-1", inst); err != nil {
			t.Fatalf("移除实例失败: %v", err)
		}
		// removeLocked 必须等到排空发生（>=100ms），而不是抢先回收后秒回。
		if elapsed := time.Since(start); elapsed < 90*time.Millisecond {
			t.Fatalf("移除未等待输出流排空，%v 即返回", elapsed)
		}
		<-flushed
		// 排空交付的尾部必须完整到达输出回调。
		mu.Lock()
		text := string(got)
		mu.Unlock()
		if text != "tail-marker-涓" {
			t.Fatalf("尾部输出应随 EOF 排空交付，实际收到: %q", text)
		}
		// 留存回收不受影响。
		m.outputDecodersMu.Lock()
		_, ringLeft := m.rawRings["inst-1"]
		m.outputDecodersMu.Unlock()
		if ringLeft {
			t.Fatal("实例移除后原始输出留存应回收")
		}
	})
}

// TestRemoveForceCleansDecoderAfterDrainTimeout 回归（review）：管道永不 EOF
// （孤立孙进程持有）时，等待超时后仍须强清残留流解码器，否则随建删循环泄漏。
func TestRemoveForceCleansDecoderAfterDrainTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.TempDir())
		m.mu.Lock()
		m.instances["inst-1"] = &Instance{UUID: "inst-1", Name: "inst-1"}
		inst := m.instances["inst-1"]
		m.mu.Unlock()

		// 制造解码器且永不 EOF（合成实例无真实管道，不模拟 flush）。
		_ = m.decodeOutput("inst-1", "stdout", []byte("partial"))

		if err := m.removeLocked("inst-1", inst); err != nil {
			t.Fatalf("移除实例失败: %v", err)
		}
		m.outputDecodersMu.Lock()
		left := 0
		for k := range m.outputDecoders {
			if strings.HasPrefix(k, "inst-1\x00") {
				left++
			}
		}
		_, ringLeft := m.rawRings["inst-1"]
		m.outputDecodersMu.Unlock()
		if left > 0 {
			t.Fatalf("超时后残留流解码器应被强清，残留 %d 个", left)
		}
		if ringLeft {
			t.Fatal("原始输出留存应回收")
		}
	})
}

// TestRemoveForceFlushPreservesBufferedTail 回归（review）：排空超时强清解码器前，
// 已接收但仍在解码器缓存里的无换行尾部必须 Flush 交付——崩溃/停止诊断常正是这种尾部，
// 直接删除解码器会把删除前最后的证据抹掉。
func TestRemoveForceFlushPreservesBufferedTail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.TempDir())
		m.mu.Lock()
		m.instances["inst-1"] = &Instance{UUID: "inst-1", Name: "inst-1"}
		inst := m.instances["inst-1"]
		m.mu.Unlock()

		var mu sync.Mutex
		var got []byte
		m.SetOutputHandler(func(id, stream string, data []byte) {
			if id != "inst-1" {
				return
			}
			mu.Lock()
			got = append(got, data...)
			mu.Unlock()
		})

		// 无换行且不足判定上限：Write 阶段只进解码器缓存、不交付；永不 EOF 时
		// 只能依赖移除超时时机把这段尾部 Flush 出来。
		_ = m.decodeOutput("inst-1", "stdout", []byte("tail-without-newline"))

		if err := m.removeLocked("inst-1", inst); err != nil {
			t.Fatalf("移除实例失败: %v", err)
		}
		mu.Lock()
		text := string(got)
		mu.Unlock()
		if text != "tail-without-newline" {
			t.Fatalf("超时强清前应 Flush 交付缓存尾部，实际收到: %q", text)
		}
	})
}

// TestRemoveForceFlushDoesNotWriteTypeMemory 回归（review）：超时强清不是 EOF，
// 只是为了保留证据而尽力 Flush；半截字符造成的强判定不得写入共享类型记忆，
// 否则同类实例下次启动会被这处删除路径污染成乱码。
func TestRemoveForceFlushDoesNotWriteTypeMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(t.TempDir())
		memPath := t.TempDir() + "/mem.json"
		m.SetEncodingMemoryPath(memPath)
		m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")
		m.SetOutputHandler(func(_, _ string, _ []byte) {})
		m.mu.Lock()
		m.instances["inst-1"] = &Instance{UUID: "inst-1", Name: "inst-1"}
		inst := m.instances["inst-1"]
		m.mu.Unlock()

		// 无换行 GBK 诊断留在未判定缓存；若强清 Flush 上报判定，会写入类型记忆。
		_ = m.decodeOutput("inst-1", "stdout", gbkEncode(t, "失败"))
		if err := m.removeLocked("inst-1", inst); err != nil {
			t.Fatalf("移除实例失败: %v", err)
		}

		m.outputDecodersMu.Lock()
		mem := m.encodingMemory
		m.outputDecodersMu.Unlock()
		if mem == nil {
			t.Fatal("记忆应已启用")
		}
		key := encodingMemoryKey("minecraft_java", "daemon", "java -jar server.jar")
		if got := mem.lookup(key); got != "" {
			t.Fatalf("超时强清不得写共享类型记忆，得到: %q", got)
		}
	})
}

// TestRedecodeOutput_RotatesWrapperRestartEpoch 回归：daemon 内部自动重启不经过
// manager.Start；全部流 EOF 后第一块输出必须开启新的原始留存纪元。
func TestRedecodeOutput_RotatesWrapperRestartEpoch(t *testing.T) {
	m := NewManager(t.TempDir())
	_ = m.decodeOutput("inst-1", "stdout", []byte("old crash\n"))
	_ = m.flushOutputDecoder("inst-1", "stdout")
	_ = m.decodeOutput("inst-1", "stdout", []byte("new boot\n"))

	chunks, ok := m.RedecodeOutput("inst-1", "utf8")
	if !ok {
		t.Fatal("重解应成功")
	}
	if text := redrawText(chunks); text != "new boot\n" {
		t.Fatalf("自动重启后重解不得混入上一轮输出: %q", text)
	}
}

// TestRawOutputRingPreservesSplitCRLFBoundary 回归：CRLF 跨帧时，淘汰 CR 所在帧
// 不得让留下的裸 LF 在重绘里变成额外空行。
func TestRawOutputRingPreservesSplitCRLFBoundary(t *testing.T) {
	ring := &rawOutputRing{
		frames: []rawFrame{
			{stream: "stdout", data: []byte{'x', 13}},
			{stream: "stdout", data: []byte{10, 'n', 'e', 'x', 't'}},
		},
		bytes: rawOutputRingCap,
	}
	ring.append("stdout", []byte("z"))
	if len(ring.frames) == 0 || !ring.frames[0].leadingCR || len(ring.frames[0].data) == 0 || ring.frames[0].data[0] != 10 {
		t.Fatalf("淘汰后应以边界元数据保留 CRLF: %+v", ring.frames)
	}
}

// TestRedecodeOutputAndPublishWaitsForInFlightOutput 回归：已解码但卡在发布回调里的
// 输出仍持有实例发布锁，重绘必须排在它之后；否则同一帧会先被重绘包含、随后又以普通输出重复。
func TestRedecodeOutputAndPublishWaitsForInFlightOutput(t *testing.T) {
	m := NewManager(t.TempDir())
	outputStarted := make(chan struct{})
	releaseOutput := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseOutput) })
	defer release()
	outputDelivered := make(chan struct{})
	m.SetOutputHandler(func(_, _ string, _ []byte) {
		close(outputStarted)
		<-releaseOutput
		close(outputDelivered)
	})

	const line = "hello\n"
	outputDone := make(chan struct{})
	go func() {
		defer close(outputDone)
		m.emitOutput("inst-1", "stdout", []byte(line))
	}()
	select {
	case <-outputStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("未收到输出回调")
	}

	redecodeDone := make(chan bool, 1)
	published := make(chan string, 1)
	go func() {
		redecodeDone <- m.RedecodeOutputAndPublish("inst-1", "utf8", func(chunks []RedecodeChunk) {
			select {
			case <-outputDelivered:
			default:
				t.Error("普通输出发布完成前重绘不得插队")
			}
			published <- redrawText(chunks)
		})
	}()

	// 普通回调持锁，重绘拿到同一条目的引用后才会等待。等到两者同时存在，
	// 不用固定延时推测重绘协程已启动。普通互斥锁不属于 synctest 可判定的阻塞。
	require.Eventually(t, func() bool {
		m.outputPublicationMu.Lock()
		defer m.outputPublicationMu.Unlock()
		item := m.outputPublicationLocks["inst-1"]
		return item != nil && item.refs == 2
	}, 5*time.Second, time.Millisecond)
	release()
	select {
	case ok := <-redecodeDone:
		require.True(t, ok)
	case <-time.After(5 * time.Second):
		t.Fatal("重解未在普通输出发布后完成")
	}
	<-outputDone
	select {
	case got := <-published:
		require.Equal(t, line, got)
	default:
		t.Fatal("重解没有发布重绘帧")
	}
}
