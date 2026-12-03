package process

import (
	"strings"
	"testing"
)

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

	text, ok := m.RedecodeOutput("inst-1", "gbk")
	if !ok {
		t.Fatal("有留存输出时重解应成功")
	}
	if !strings.Contains(text, "系统") {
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
	if !strings.Contains(out, "停止") {
		t.Fatalf("翻转后存活解码器应按 GBK 解码，得到: %q", out)
	}
}

// TestRedecodeOutput_WritesTypeMemory 覆盖人工裁决写类型记忆：同类型实例跟着受益。
func TestRedecodeOutput_WritesTypeMemory(t *testing.T) {
	m := NewManager(t.TempDir())
	memPath := t.TempDir() + "/mem.json"
	m.SetEncodingMemoryPath(memPath)
	m.SetConsoleEncoding("inst-1", "auto", "minecraft_java", "daemon", "java -jar server.jar")

	_ = m.decodeOutput("inst-1", "stdout", gbkEncode(t, "系统\n"))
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
	if got := mem.lookup(key); got != "gbk" {
		t.Fatalf("人工重解应写类型记忆 gbk，得到: %q", got)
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
	if !strings.Contains(out, "失败") {
		t.Fatalf("重解后新流应按裁决编码解码，得到: %q", out)
	}
}

// TestRemoveInstanceFreesRawRing 回归（review）：实例删除必须回收原始输出留存，
// 否则建删循环无界累积内存。
func TestRemoveInstanceFreesRawRing(t *testing.T) {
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

	if err := m.removeLocked("inst-1", inst); err != nil {
		t.Fatalf("移除实例失败: %v", err)
	}
	m.outputDecodersMu.Lock()
	_, ringLeft := m.rawRings["inst-1"]
	decLeft := 0
	for k := range m.outputDecoders {
		if strings.HasPrefix(k, "inst-1\x00") {
			decLeft++
		}
	}
	m.outputDecodersMu.Unlock()
	if ringLeft {
		t.Fatal("实例移除后原始输出留存应回收")
	}
	if decLeft > 0 {
		t.Fatalf("实例移除后流解码器应回收，残留 %d 个", decLeft)
	}
}
