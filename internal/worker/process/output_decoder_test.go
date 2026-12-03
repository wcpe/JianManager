package process

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"github.com/stretchr/testify/require"
)

// mustGBKEncode 把文本编码为 GBK 字节。
func mustGBKEncode(t *testing.T, s string) []byte {
	t.Helper()
	b, _, err := transform.Bytes(simplifiedchinese.GBK.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// decodeAll 按给定切分点把 data 分块喂入解码器，返回拼接后的全部输出。
func decodeAll(d *outputDecoder, data []byte, cuts []int) []byte {
	var out bytes.Buffer
	prev := 0
	for _, c := range cuts {
		if c > len(data) {
			c = len(data)
		}
		if c < prev {
			continue
		}
		out.Write(d.Write(data[prev:c]))
		prev = c
	}
	out.Write(d.Write(data[prev:]))
	return out.Bytes()
}

// TestOutputDecoder_UTF8SurvivesEveryChunkBoundary 是本次缺陷的核心回归测试。
//
// 旧实现下，只要切块边界落在多字节字符中间就会产生乱码（实测 46% 的切点）。
// 新解码器要求：**任意**切块方式都必须完整还原原文。
func TestOutputDecoder_UTF8SurvivesEveryChunkBoundary(t *testing.T) {
	const original = "服主: 地址已解析，玩家数 0，逻辑处理器 36\n"
	raw := []byte(original)

	for cut := 1; cut < len(raw); cut++ {
		d := newOutputDecoder()
		got := string(decodeAll(d, raw, []int{cut}))
		if got != original {
			t.Fatalf("在字节 %d 处切块后内容被破坏:\n got: %q\nwant: %q", cut, got, original)
		}
	}
}

// TestOutputDecoder_MultiChunkArbitrarySplits 用逐字节喂入（最恶劣的切分）验证不丢字。
func TestOutputDecoder_MultiChunkArbitrarySplits(t *testing.T) {
	const original = "[23:06:23] [Folia Async Scheduler Thread #17/INFO]: [AllinMobs] 任务重置：第36个刷怪区 · 本区域修复 0 个玩家\n"
	raw := []byte(original)

	// 每 1 字节一块。
	cuts := make([]int, 0, len(raw))
	for i := 1; i < len(raw); i++ {
		cuts = append(cuts, i)
	}
	d := newOutputDecoder()
	got := string(decodeAll(d, raw, cuts))
	if got != original {
		t.Fatalf("逐字节喂入后内容被破坏:\n got: %q\nwant: %q", got, original)
	}
}

// TestOutputDecoder_NoMojibakeAcrossBoundaries 确认不会产出典型 GBK 误判乱码。
func TestOutputDecoder_NoMojibakeAcrossBoundaries(t *testing.T) {
	// 这些是 UTF-8 中文被当成 GBK 解码后最常见的产物。
	mojibake := []string{"鏈", "嶄", "鍦", "宸", "潃", "�"}

	const original = "服主: 地址已解析，玩家数 0\n"
	raw := []byte(original)
	for cut := 1; cut < len(raw); cut++ {
		d := newOutputDecoder()
		got := string(decodeAll(d, raw, []int{cut}))
		for _, m := range mojibake {
			if strings.Contains(got, m) {
				t.Fatalf("切点 %d 产出乱码字符 %q: %q", cut, m, got)
			}
		}
	}
}

// TestOutputDecoder_GBKStillDecoded 确认真 GBK 源仍然被正确解码（不因修复而退化）。
func TestOutputDecoder_GBKStillDecoded(t *testing.T) {
	const original = "[Lodestone] 已解析 BC 实例\n"
	raw := mustGBKEncode(t, original)

	// 整块
	d := newOutputDecoder()
	if got := string(decodeAll(d, raw, nil)); got != original {
		t.Fatalf("整块 GBK 未正确解码: %q", got)
	}

	// 任意切块（GBK 双字节也可能被切断）
	for cut := 1; cut < len(raw); cut++ {
		d := newOutputDecoder()
		got := string(decodeAll(d, raw, []int{cut}))
		if got != original {
			t.Fatalf("在字节 %d 处切块后 GBK 解码错误:\n got: %q\nwant: %q", cut, got, original)
		}
	}
}

// TestOutputDecoder_UTF8FastPathZeroCopy 确认 UTF-8 稳态走原切片直传（零拷贝）。
func TestOutputDecoder_UTF8FastPathZeroCopy(t *testing.T) {
	d := newOutputDecoder()
	first := []byte("第一块中文\n")
	if out := d.Write(first); string(out) != string(first) {
		t.Fatalf("首块被改动: %q", out)
	}

	second := []byte("第二块中文\n")
	out := d.Write(second)
	if string(out) != string(second) {
		t.Fatalf("第二块被改动: %q", out)
	}
	if len(out) > 0 && &out[0] != &second[0] {
		t.Fatal("UTF-8 快路径未零拷贝直传（返回了新切片）")
	}
}

// TestOutputDecoder_ConcurrentSafe 确认 stdout/stderr 并发写入不会数据竞争或崩坏。
func TestOutputDecoder_ConcurrentSafe(t *testing.T) {
	d := newOutputDecoder()
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 200; j++ {
				_ = d.Write([]byte("并发输出测试 line\n"))
			}
		}()
	}
	for i := 0; i < 4; i++ {
		<-done
	}
}

// TestOutputDecoder_EmptyInput 空块不应破坏状态。
func TestOutputDecoder_EmptyInput(t *testing.T) {
	d := newOutputDecoder()
	_ = d.Write([]byte("前缀\n"))
	if got := d.Write(nil); len(got) != 0 {
		t.Fatalf("空输入应返回空，得到 %q", got)
	}
	got := string(d.Write([]byte("后缀\n")))
	if got != "后缀\n" {
		t.Fatalf("空输入后状态异常: %q", got)
	}
}

// TestOutputDecoder_SplitInsideThreeByteChar 精确锁定「解」字被切开的原始现场。
func TestOutputDecoder_SplitInsideThreeByteChar(t *testing.T) {
	const line = "地址已解析\n"
	raw := []byte(line)
	// 「解」= E8 A7 A3，找到它的起始位置并在中间切断。
	idx := bytes.Index(raw, []byte("解"))
	if idx < 0 {
		t.Fatal("测试数据缺少目标字符")
	}
	for off := 1; off < 3; off++ {
		d := newOutputDecoder()
		got := string(decodeAll(d, raw, []int{idx + off}))
		if got != line {
			t.Fatalf("在「解」的第 %d 字节后切块导致损坏: %q", off, got)
		}
	}
}

// TestCompleteUTF8Prefix 单测边界计算。
func TestCompleteUTF8Prefix(t *testing.T) {
	tests := []struct {
		name string
		in   []byte
		want int
	}{
		{"空", nil, 0},
		{"纯 ASCII", []byte("abc"), 3},
		{"完整中文", []byte("中"), 3},
		{"中文缺第3字节", []byte{0xE4, 0xB8}, 0},
		{"中文缺第2字节", []byte{0xE4}, 0},
		{"中文后接半截", []byte{0xE4, 0xB8, 0xAD, 0xE4}, 3},
		{"四字节 emoji 缺尾", []byte{0xF0, 0x9F, 0x98}, 0},
		{"四字节完整", []byte{0xF0, 0x9F, 0x98, 0x80}, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := completeUTF8Prefix(tt.in); got != tt.want {
				t.Fatalf("completeUTF8Prefix(%v) = %d, 期望 %d", tt.in, got, tt.want)
			}
		})
	}
}

// TestOutputDecoder_FlushEmitsShortNoNewlineOutput 锁定进程崩溃诊断丢失场景：
// 「Missing server.jar」没有换行、也不到未判定缓存上限；进程退出时必须能排空，
// 不能因为等不到下一块而整段消失。
func TestOutputDecoder_FlushEmitsShortNoNewlineOutput(t *testing.T) {
	d := newOutputDecoder()
	if out := d.Write([]byte("Missing server.jar")); len(out) != 0 {
		t.Fatalf("未判定的无换行短输出应先缓存，得到 %q", out)
	}
	if got := string(d.Flush()); got != "Missing server.jar" {
		t.Fatalf("Flush 未排出短输出: %q", got)
	}
	if got := d.Flush(); len(got) != 0 {
		t.Fatalf("Flush 应幂等排空，二次调用得到 %q", got)
	}
}

// TestOutputDecoder_FlushEmitsUTF8Tail 确认 UTF-8 无换行尾部在进程退出时不丢。
func TestOutputDecoder_FlushEmitsUTF8Tail(t *testing.T) {
	d := newOutputDecoder()
	if out := d.Write([]byte("启动失败")); len(out) != 0 {
		t.Fatalf("无换行中文应先缓存，得到 %q", out)
	}
	if got := string(d.Flush()); got != "启动失败" {
		t.Fatalf("Flush 未还原 UTF-8 尾部: %q", got)
	}
}

// TestManagerDecodeOutputSeparatesStdoutAndStderr 确认两条流不共享跨块缓存。
// stdout 的半个 UTF-8 字符必须等 stdout 自己的下一字节；stderr 到达时不能被拼进去。
func TestManagerDecodeOutputSeparatesStdoutAndStderr(t *testing.T) {
	m := NewManager(t.TempDir())
	raw := []byte("解")
	if out := m.decodeOutput("inst", "stdout", raw[:2]); len(out) != 0 {
		t.Fatalf("stdout 半字符应先缓存，得到 %q", out)
	}
	if got := string(m.decodeOutput("inst", "stderr", []byte("err\n"))); got != "err\n" {
		t.Fatalf("stderr 被 stdout 的半字符污染: %q", got)
	}
	if out := m.decodeOutput("inst", "stdout", raw[2:]); len(out) != 0 {
		t.Fatalf("stdout 无换行尾部应等 Flush，得到 %q", out)
	}
	if got := string(m.flushOutputDecoder("inst", "stdout")); got != "解" {
		t.Fatalf("stdout 半字符未在同流内补齐: %q", got)
	}
}

// TestOutputDecoder_UTF8SplitAfterDetection 锁定稳态 UTF-8 快路径回归：
// 第一行完成编码判定后，后续块仍必须保留被切断的多字节字符，不能逐块直接交给 JSON 编码。
func TestOutputDecoder_UTF8SplitAfterDetection(t *testing.T) {
	d := newOutputDecoder()
	require.Equal(t, "启动完成\n", string(d.Write([]byte("启动完成\n"))))
	raw := []byte("解")
	require.Empty(t, d.Write(raw[:2]))
	require.Equal(t, "解", string(d.Write(raw[2:])))
	require.Empty(t, d.Flush())
}

// TestOutputDecoder_FlushDecodesGBKTail 锁定 EOF 场景：无换行 GBK 诊断必须按完整缓存判定，
// 不能再按 UTF-8 前缀裁剪尾部导致完整 GBK 字符被拆坏。
func TestOutputDecoder_FlushDecodesGBKTail(t *testing.T) {
	d := newOutputDecoder()
	require.Empty(t, d.Write(mustGBKEncode(t, "启动失败")))
	require.Equal(t, "启动失败", string(d.Flush()))
}

// TestOutputDecoder_UndecidedLimitDoesNotCorruptPrefix 锁定缓存达到判定上限时的切片别名问题：
// 释放完整前缀与保存尾部残字必须不共享 backing array。
func TestOutputDecoder_UndecidedLimitDoesNotCorruptPrefix(t *testing.T) {
	d := newOutputDecoder()
	prefix := bytes.Repeat([]byte{'a'}, 255)
	ch := []byte("中")
	first := append(append([]byte(nil), prefix...), ch[0])
	out := d.Write(first)
	require.Len(t, out, 255)
	require.Equal(t, string(prefix), string(out))
	require.Empty(t, d.Write(ch[1:]))
	require.Equal(t, "中", string(d.Flush()))
}

// noNewlineCrashCmd 输出一段无换行短诊断后以非零码退出。
func noNewlineCrashCmd() string {
	if runtime.GOOS == "windows" {
		return "<nul set /p=Missing server.jar& exit 1"
	}
	return "printf 'Missing server.jar'; exit 1"
}

// TestDirect_ProcessExitFlushesNoNewlineOutput 是端到端回归：
// 进程只输出无换行短文本就崩溃时，Wait 后必须排空解码缓存并交付 stdout。
func TestDirect_ProcessExitFlushesNoNewlineOutput(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	uuid := "flush-crash-output"
	require.NoError(t, createDirect(m, uuid, "CrashOutput", noNewlineCrashCmd(), t.TempDir()))

	outputs := make(chan string, 4)
	m.SetOutputHandler(func(id, stream string, data []byte) {
		if id == uuid && stream == "stdout" && len(data) > 0 {
			outputs <- string(data)
		}
	})

	require.NoError(t, m.Start(uuid))
	inst, ok := m.GetInstance(uuid)
	require.True(t, ok)
	direct, ok := inst.strategy.(*directStrategy)
	require.True(t, ok)
	t.Cleanup(func() {
		_ = m.Remove(uuid)
		waitDirectStrategy(t, direct)
	})

	select {
	case got := <-outputs:
		require.Equal(t, "Missing server.jar", got)
	case <-time.After(10 * time.Second):
		t.Fatal("进程退出后未收到无换行 stdout 尾部")
	}
	waitDirectStrategy(t, direct)
	require.NoError(t, m.Remove(uuid))
}

// TestOutputDecoder_FlushGBBranchSanitizesInvalidTail GB 源 flush 的残缺尾部必须净化为合法
// UTF-8:崩溃快照走 protobuf 字符串,一段非法尾部会让整个快照编码失败。
func TestOutputDecoder_FlushGBBranchSanitizesInvalidTail(t *testing.T) {
	d := newOutputDecoder()
	// 先喂一段带换行的真 GBK 完成判定(「服」GBK=0xB7 0xFE,「务」=0xCE 0xF1)。
	gbkLine := []byte{0xB7, 0xFE, 0xCE, 0xF1, '\n'}
	_ = d.Write(gbkLine)
	// 再喂半个 GBK 字符(0xB7 单独不成字)作为无换行尾部。
	_ = d.Write([]byte{0xB7})
	out := d.Flush()
	require.True(t, utf8.Valid(out), "GB 分支 flush 必须保证合法 UTF-8,实际: %q", out)
}

// TestOutputDecoder_ShortGBKLineNotMislockedAsUTF8 GBK 短行(如「状态」)字节序列偶发整体合法
// UTF-8,但解出的是生僻文字而非中文;判定必须投票给能解出常见 CJK 的 GBK,否则全程锁错。
func TestOutputDecoder_ShortGBKLineNotMislockedAsUTF8(t *testing.T) {
	d := newOutputDecoder()
	// 「状态」GBK = D7 B4 CC AC,四个字节恰好是两组合法 UTF-8 双字节序列。
	gbkLine := []byte{0xD7, 0xB4, 0xCC, 0xAC, '\n'}
	out := d.Write(gbkLine)
	require.Equal(t, "状态\n", string(out), "短 GBK 行不得因字节巧合锁进 UTF-8")
	// 锁定后后续 GBK 必须持续转码:「失败」GBK = CA A7 B0 DC
	more := d.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC, '\n'})
	require.Equal(t, "失败\n", string(more))
}

// TestOutputDecoder_RealUTF8ChineseStillLocksUTF8 真 UTF-8 中文不受投票影响:本身就能解出常见 CJK。
func TestOutputDecoder_RealUTF8ChineseStillLocksUTF8(t *testing.T) {
	d := newOutputDecoder()
	out := d.Write([]byte("状态正常\n"))
	require.Equal(t, "状态正常\n", string(out))
	more := d.Write([]byte("继续\n"))
	require.Equal(t, "继续\n", string(more), "真 UTF-8 源不得被误转 GBK")
}

func TestOutputDecoder_EmojiUTF8NotMislockedAsGB(t *testing.T) {
	// 回归:首块为 emoji+ASCII 的 UTF-8 输出不得被 GB 投票误判——
	// 「🚀 Ready」按 GB18030 强解会凑出基本区汉字(馃殌),但高字节占比不过半,
	// 真实身份是 UTF-8,后续中文输出必须照常解码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("🚀 Ready\n"))
	if !utf8.Valid(first) {
		t.Fatalf("首块输出不是合法 UTF-8: %q", first)
	}
	second := dec.Write([]byte("准备就绪\n"))
	if string(second) != "准备就绪\n" {
		t.Fatalf("UTF-8 中文被错误转码: %q", second)
	}
}

func TestOutputDecoder_ASCIIPrefixedGBKLineStillLocksGB(t *testing.T) {
	// 回归:「[INFO] 状态」这类 ASCII 前缀混合行是 GBK 控制台的真实形态——
	// 证据须看字节结构而非整体密度,否则前缀稀释会把 GBK 锁错成 UTF-8。
	dec := newOutputDecoder()
	out := dec.Write([]byte("[INFO] \xD7\xB4\xCC\xAC\n"))
	if string(out) != "[INFO] 状态\n" {
		t.Fatalf("ASCII 前缀混合 GBK 行误判: %q", out)
	}
}

func TestOutputDecoder_AccentedUTF8NotMislockedAsGB(t *testing.T) {
	// 回归:「Démarrage terminé」的孤立 é 对与 GBK 常见区结构互撞,
	// 但重音彼此稀疏不相邻成团,不得误判为 GB——误判会让整行及后续输出乱码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	if string(first) != "Démarrage terminé\n" {
		t.Fatalf("带重音 UTF-8 行被误判: %q", first)
	}
	second := dec.Write([]byte("prêt\n"))
	if string(second) != "prêt\n" {
		t.Fatalf("后续重音输出被错误转码: %q", second)
	}
}

func TestOutputDecoder_IsolatedGBKHanziNotMislockedAsUTF8(t *testing.T) {
	// 回归(Devin Review BUG_0001):被 ANSI 颜色码/分隔符隔离的 GBK 汉字没有相邻成团证据,
	// 但整体巧合合法 UTF-8 时不得误锁——「状」「态」各自成对、互不相邻,
	// UTF-8 解读落入塔纳文/组合符等控制台不可能出现的文字区,须采信 GBK。
	dec := newOutputDecoder()
	line := []byte("\x1b[32m")
	line = append(line, 0xD7, 0xB4) // 状
	line = append(line, []byte("\x1b[0m:\x1b[33m")...)
	line = append(line, 0xCC, 0xAC) // 态
	line = append(line, []byte("\x1b[0m\n")...)
	require.True(t, utf8.Valid(line), "前提:该 GBK 行整体巧合为合法 UTF-8")
	require.Less(t, gbkCommonHanziEvidence(line), 2, "前提:隔离汉字无相邻成团证据")
	out := dec.Write(line)
	require.Equal(t, "\x1b[32m状\x1b[0m:\x1b[33m态\x1b[0m\n", string(out), "隔离 GBK 汉字不得误锁 UTF-8")
	// 锁定后后续 GBK 持续转码
	more := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC, '\n'})
	require.Equal(t, "失败\n", string(more))
}

func TestOutputDecoder_MislockedStreamSelfCorrects(t *testing.T) {
	// 安全网:首段判定误锁 UTF-8 后(此处用合法法语重音行建立 UTF-8 锁定),
	// 后续出现字符完整位置上的非法 UTF-8 且按 GBK 能解出常见汉字时,流必须翻转回 GBK,
	// 而不是把剩余输出全程乱码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	require.Equal(t, "Démarrage terminé\n", string(first))
	// 「失败」GBK = CA A7 B0 DC:B0 孤立续字节在完整位置上非法,触发安全网。
	out := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC, '\n'})
	require.Equal(t, "失败\n", string(out), "误锁流应在证据出现时翻转回 GBK")
	more := dec.Write([]byte{0xB3, 0xC9, 0xB9, 0xA6, '\n'}) // 成功
	require.Equal(t, "成功\n", string(more), "翻转后持续按 GBK 解码")
}

func TestOutputDecoder_PureUTF8NotFlippedBySafetyNet(t *testing.T) {
	// 安全网不得误伤真 UTF-8 源:合法 UTF-8 输出全程无非法字节,翻转逻辑不应触发。
	dec := newOutputDecoder()
	first := dec.Write([]byte("服务器启动完成\n"))
	require.Equal(t, "服务器启动完成\n", string(first))
	second := dec.Write([]byte("玩家 张三 加入了游戏\n"))
	require.Equal(t, "玩家 张三 加入了游戏\n", string(second))
}

func TestOutputDecoder_CyrillicUTF8NotMislockedAsGB(t *testing.T) {
	// 俄语西里尔(U+0400-04FF)是控制台合法文字,不在稀有问题区——不得因字节结构误判 GB。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Сервер запущен\n"))
	require.Equal(t, "Сервер запущен\n", string(first), "西里尔 UTF-8 不得误判")
}

func TestOutputDecoder_HebrewUTF8NotMislockedAsGB(t *testing.T) {
	// 回归(review):真实希伯来文控制台输出是单一区段连贯文字,不构成巧合签名,
	// 不得被误判为 GBK——误判会把整路流永久锁死。
	dec := newOutputDecoder()
	first := dec.Write([]byte("שלום עולם\n"))
	require.Equal(t, "שלום עולם\n", string(first), "连贯希伯来文不得误判 GBK")
	second := dec.Write([]byte("שרת מוכן\n"))
	require.Equal(t, "שרת מוכן\n", string(second))
}

func TestOutputDecoder_GBKDecodingToGreekStillDetectsGB(t *testing.T) {
	// 回归(review):「系统状态」GBK 字节巧合为合法 UTF-8 且解读落入希腊区,
	// 希腊不是控制台合法文字,不得否决正确的 GBK 判定。
	dec := newOutputDecoder()
	// 系=CF B5 统=CD B3 状=D7 B4 态=CC AC(GBK)
	line := []byte{0xCF, 0xB5, 0xCD, 0xB3, 0xD7, 0xB4, 0xCC, 0xAC, '\n'}
	require.True(t, utf8.Valid(line), "前提:该 GBK 行整体巧合为合法 UTF-8")
	out := dec.Write(line)
	require.Equal(t, "系统状态\n", string(out), "巧合落入希腊区不得否决 GBK 判定")
}

func TestOutputDecoder_MislockedCrashDiagnosticSelfHealsClean(t *testing.T) {
	// 回归(review):误锁流上的 GBK 崩溃诊断(无换行)自愈时不得把字符从中间切坏,
	// 输出必须始终是合法 UTF-8,崩溃快照可编码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	require.Equal(t, "Démarrage terminé\n", string(first))
	// 「失败」GBK 无换行到达:触发安全网,输出必须合法 UTF-8 且内容完整。
	out := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC})
	require.True(t, utf8.Valid(out), "自愈输出必须是合法 UTF-8: %q", out)
	// 不完整尾部可能在 carry,Flush 后整体必须还原「失败」。
	tail := dec.Flush()
	full := append(out, tail...)
	require.Equal(t, "失败", string(full), "自愈后崩溃诊断内容必须完整")
	require.True(t, utf8.Valid(full), "自愈后整体必须是合法 UTF-8")
}

func TestOutputDecoder_CorruptByteDoesNotFlipUTF8ToGB(t *testing.T) {
	// 回归(review):真 UTF-8 中文流混入坏字节时,强解 GBK 必然错位出大量替换符,
	// 不得因此把整个流翻转为 GBK——翻转会让后续所有 UTF-8 中文永远乱码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("服务器启动完成\n"))
	require.Equal(t, "服务器启动完成\n", string(first))
	// 混入坏字节的 UTF-8 中文块:不得翻转,输出净化但流保持 UTF-8。
	out := dec.Write([]byte("玩家\xff加入\n"))
	require.True(t, utf8.Valid(out), "输出必须合法 UTF-8: %q", out)
	after := dec.Write([]byte("世界加载完成\n"))
	require.Equal(t, "世界加载完成\n", string(after), "坏字节不得把 UTF-8 流翻转成 GBK")
}

func TestOutputDecoder_GreekUTF8NotMislockedAsGB(t *testing.T) {
	// 回归(review):连贯单脚本的希腊语是合法控制台文字;GBK 巧合解读跨区离散,
	// 连贯性判据区分二者,希腊语不得误锁 GBK。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Γεια σας κόσμε\n"))
	require.Equal(t, "Γεια σας κόσμε\n", string(first), "连贯希腊语不得误判 GBK")
	second := dec.Write([]byte("ετοιμο\n"))
	require.Equal(t, "ετοιμο\n", string(second))
}

func TestOutputDecoder_SingleRangeCombiningCoincidenceDetectsGB(t *testing.T) {
	// 回归(review):「A=停 B=通」两个汉字被字段分隔,UTF-8 巧合解读全部落在组合符区
	// 同一区段——但成串裸组合符不是任何真实文字,仍须判为 GBK。
	dec := newOutputDecoder()
	line := []byte{'A', '=', 0xCD, 0xA3, ' ', 'B', '=', 0xCD, 0xA8, '\n'} // 停 通
	require.True(t, utf8.Valid(line), "前提:整体巧合为合法 UTF-8")
	out := dec.Write(line)
	require.Equal(t, "A=停 B=通\n", string(out), "单区段组合符巧合仍须判为 GBK")
}

func TestOutputDecoder_VietnameseCombiningUTF8NotMislockedAsGB(t *testing.T) {
	// 回归(review):越南语分解重音的组合符附着在字母上,是真实排版,
	// 不得算作巧合签名误锁 GBK。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Xin chào thế giới\n"))
	require.Equal(t, "Xin chào thế giới\n", string(first), "越南语组合重音不得误判 GBK")
}

// 回归(review):ANSI 颜色转义是终端控制指令而非文字,其收尾字母不得被当作组合符的附着基字符。
func TestOutputDecoder_ANSIEscapesDontSuppressSignature(t *testing.T) {
	dec := newOutputDecoder()
	line := []byte("\x1b[31m")
	line = append(line, 0xCD, 0xA3) // 停
	line = append(line, []byte("\x1b[0m \x1b[32m")...)
	line = append(line, 0xCD, 0xA8) // 通
	line = append(line, []byte("\x1b[0m\n")...)
	out := dec.Write(line)
	require.Equal(t, "\x1b[31m停\x1b[0m \x1b[32m通\x1b[0m\n", string(out))
}

// 回归:连贯现代希腊语单词受连贯性否决保护,不得误锁 GBK。
func TestOutputDecoder_CoherentGreekWordNotMislocked(t *testing.T) {
	dec := newOutputDecoder()
	first := dec.Write([]byte("Σφάλμα\n"))
	require.Equal(t, "Σφάλμα\n", string(first), "连贯希腊语不得误判 GBK")
	second := dec.Write([]byte("Γεια σας\n"))
	require.Equal(t, "Γεια σας\n", string(second))
}

// 回归(review):「系统」巧合解读落古文字符号区(ϵͳ)而非现代希腊字母,不得触发否决。
func TestOutputDecoder_ShortGBKArchaicGreekCoincidenceDetectsGB(t *testing.T) {
	dec := newOutputDecoder()
	out := dec.Write([]byte{0xCF, 0xB5, 0xCD, 0xB3, '\n'}) // 系统
	require.Equal(t, "系统\n", string(out))
}

// 回归(review):GBK 行跨读边界(split 在换行前)时自愈仍完整还原。
func TestOutputDecoder_SplitReadRecoveryIntact(t *testing.T) {
	dec := newOutputDecoder()
	_ = dec.Write([]byte{0xD7, 0xB4, '\n'})           // 状(单对,锁 UTF-8)
	out2 := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC}) // 失败(无换行)
	out3 := dec.Write([]byte{'\n'})
	full := append(append(out2, out3...), dec.Flush()...)
	require.Equal(t, "失败\n", string(full))
}

func TestOutputDecoder_SplitMidCharacterRecoveryIntact(t *testing.T) {
	// 回归(review):误锁流上「失败」按块分割到达(第二字被切开)时,自愈不得按 UTF-8
	// 假定裁切销毁证据——缓存到字符/行边界一次性裁决,内容必须完整还原。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'})         // 状(单对巧合,锁 UTF-8)
	out1 := dec.Write([]byte{0xCA, 0xA7, 0xB0}) // 失 + 败的首字节(末字被切开)
	out2 := dec.Write([]byte{0xDC})             // 败的次字节:证据凑齐,应整体翻转还原
	full := append(append(out1, out2...), dec.Flush()...)
	require.Equal(t, "失败", string(full), "切开的 GBK 崩溃诊断必须完整还原: %q", full)
	require.True(t, utf8.Valid(full), "输出必须是合法 UTF-8")
}

func TestOutputDecoder_ByteByByteCrashDiagnosticRecovers(t *testing.T) {
	// 回归(review):逐字节到达的 GBK 崩溃诊断「启动失败」——最极端的分割——也必须
	// 在证据凑齐时整体自愈,全程输出合法 UTF-8 且最终内容完整。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'})                           // 状(锁 UTF-8)
	gbk := []byte{0xC6, 0xF4, 0xB6, 0xAF, 0xCA, 0xA7, 0xB0, 0xDC} // 启动失败
	var full []byte
	for _, b := range gbk {
		out := dec.Write([]byte{b})
		require.True(t, utf8.Valid(out), "每块输出必须是合法 UTF-8: %q", out)
		full = append(full, out...)
	}
	full = append(full, dec.Flush()...)
	require.Equal(t, "启动失败", string(full), "逐字节分割的崩溃诊断必须完整还原: %q", full)
}

func TestOutputDecoder_CorruptLineDoesNotDragNextUTF8Line(t *testing.T) {
	// 回归(review):坏字节行的换行与下一行同批到达时,干净的 UTF-8 中文下一行
	// 不得被卷进 GBK 证据评估——真 UTF-8 中文强解 GBK 常能凑出汉字,会造成误判翻转。
	dec := newOutputDecoder()
	first := dec.Write([]byte("服务器启动完成\n"))
	require.Equal(t, "服务器启动完成\n", string(first))
	// 坏字节行与干净的 UTF-8 中文行同批到达:后者必须原样保留,流不得翻转。
	out := dec.Write([]byte("玩家\xff加入\n世界加载完成\n"))
	require.True(t, utf8.Valid(out), "输出必须合法 UTF-8: %q", out)
	require.Contains(t, string(out), "世界加载完成\n", "干净的 UTF-8 行不得被误判翻转: %q", out)
	after := dec.Write([]byte("玩家进入游戏\n"))
	require.Equal(t, "玩家进入游戏\n", string(after), "流必须保持 UTF-8")
}

func TestOutputDecoder_SuspectLimitCutOnCharBoundary(t *testing.T) {
	// 回归(review):嫌疑缓存达上限时截断必须落在完整 UTF-8 字符边界——
	// 截断点把多字节字符切成两半则下块送来剩余字节也无法还原。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	dec.Write([]byte{0xff})             // 坏字节进入嫌疑缓存
	// 用 ASCII 填充到接近上限,再让一个三字节 UTF-8 字符横跨上限截断点。
	pad := bytes.Repeat([]byte{'x'}, suspectBufferLimit-2)
	dec.Write(pad)
	var full []byte
	full = append(full, dec.Write([]byte("中"))...)
	full = append(full, dec.Flush()...)
	require.Contains(t, string(full), "中", "横跨截断点的字符必须完整保留: 尾部 %q", full[len(full)-8:])
}

func TestOutputDecoder_TruncatedWriteBoundaryNotEvidence(t *testing.T) {
	// 回归(review):坏字节行之后的合法 UTF-8 行,写边界在汉字中间截断不构成坏字节证据——
	// 不得把分块截断误判成 GBK 翻转,后续输出必须原样保留。
	dec := newOutputDecoder()
	first := dec.Write([]byte("服务器启动完成\n"))
	require.Equal(t, "服务器启动完成\n", string(first))
	dec.Write([]byte("玩家\xff加入\n")) // 坏字节行:进入嫌疑裁决后放行
	// 干净 UTF-8 中文行在汉字中间被写边界切断:不得误判翻转。
	hanzi := []byte("世界加载完成\n")
	cut := len(hanzi) - 2 // 切在末字「成」的中间
	var full []byte
	full = append(full, dec.Write(hanzi[:cut])...)
	full = append(full, dec.Write(hanzi[cut:])...)
	full = append(full, dec.Write([]byte("玩家进入游戏\n"))...)
	require.Contains(t, string(full), "世界加载完成\n", "截断不得导致误判翻转: %q", full)
	require.Contains(t, string(full), "玩家进入游戏\n", "流必须保持 UTF-8: %q", full)
}

func TestOutputDecoder_EOFRecoversGBKDiagnosticAcrossReads(t *testing.T) {
	// 回归(review):EOF 处末尾残缺不是写边界截断而是最终证据——GBK「瀚」E5AB 恰似
	// UTF-8 未完成序列,若按 Write 的截断假设排除尾部会藏掉唯一非法性证据,
	// 整行走有损净化成乱码。分段送达的 GBK 崩溃诊断必须在 Flush 完整还原。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(单对巧合,锁 UTF-8)
	// 第二块:×行(单字符证据不足,放行) + Player 小(小=D0A1 恰为合法 UTF-8 的 С)
	dec.Write([]byte{0xA1, 0xC1, '\n', 'P', 'l', 'a', 'y', 'e', 'r', ' ', 0xD0, 0xA1})
	// 最后一块:瀚=E5AB 无换行,进程退出
	out := dec.Write([]byte{0xE5, 0xAB})
	tail := dec.Flush()
	full := append(out, tail...)
	require.Equal(t, "Player 小瀚", string(full), "EOF 必须整行评估还原 GBK 诊断: %q", full)
	require.True(t, utf8.Valid(full), "输出必须是合法 UTF-8")
}

func TestOutputDecoder_EOFTruncatedUTF8DiagnosticNotFlipped(t *testing.T) {
	// 回归(review):末字残缺的 UTF-8 中文诊断强解 GBK 常能凑出无替换符的完整解码——
	// 严格门不够,EOF 不得把原本完整的汉字改写成 GBK 错位乱码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("服务器启动完成\n"))
	require.Equal(t, "服务器启动完成\n", string(first))
	dec.Write([]byte("玩家\xff加入\n")) // 坏字节行:进入嫌疑裁决后放行
	// 合法 UTF-8 诊断「连接失败」末字被截断一字节,进程退出。
	diag := []byte("连接失败")
	truncated := diag[:len(diag)-1]
	out := dec.Write(truncated)
	tail := dec.Flush()
	full := append(out, tail...)
	require.True(t, utf8.Valid(full), "输出必须是合法 UTF-8")
	require.Contains(t, string(full), "连接失", "完整汉字不得被改写成 GBK 乱码: %q", full)
}

func TestOutputDecoder_ValidCoincidenceLineTriggersFlip(t *testing.T) {
	// 回归(真机验收):误锁流上 ANSI 着色的隔离 GBK 汉字行整体巧合合法 UTF-8,
	// 快路径不得永远发射乱码——巧合签名命中且 GBK 重解出门槛即翻转,
	// 其后分块到达的崩溃诊断一并正确还原。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(单对巧合,锁 UTF-8)
	line := []byte{'\x1b', '[', '3', '1', 'm', 0xCD, 0xA3, '\x1b', '[', '0', 'm', ' ', '\x1b', '[', '3', '2', 'm', 0xCD, 0xA8, '\x1b', '[', '0', 'm', '\n'}
	out := dec.Write(line)
	require.Contains(t, string(out), "停", "ANSI 行必须翻转还原: %q", out)
	require.Contains(t, string(out), "通", "ANSI 行必须翻转还原: %q", out)
	// 翻转后 GBK 流正常工作:分块「失败」完整还原。
	var full []byte
	full = append(full, dec.Write([]byte{0xCA, 0xA7})...)
	full = append(full, dec.Write([]byte{0xB0, 0xDC})...)
	full = append(full, dec.Flush()...)
	require.Equal(t, "失败", string(full), "翻转后崩溃诊断必须完整: %q", full)
}

func TestOutputDecoder_VietnameseStackedAccentsNotFlipped(t *testing.T) {
	// 回归(review):越南语叠加重音(字母+多层组合符)第二层不得被误当孤立符号——
	// 附着基字符是最近一个非组合符,合法叠音不触发翻转。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	require.Equal(t, "Démarrage terminé\n", string(first))
	// 「Tiếng Việt」分解形式:ê = e+U+0302+U+0301 叠加重音等多处堆叠
	stacked := "Ti" + "ế" + "ng Vie" + "à" + "t khô̂ng\n"
	line := []byte(stacked)
	out := dec.Write(line)
	require.Equal(t, stacked, string(out), "叠加重音不得触发翻转: %q", out)
	after := dec.Write([]byte("tiếp tục\n"))
	require.Equal(t, "tiếp tục\n", string(after), "流必须保持 UTF-8")
}

func TestOutputDecoder_HebrewArabicSameBatchNotFlipped(t *testing.T) {
	// 回归(review):希伯来语与阿拉伯语各占一行同批到达,各自单区连贯不构成巧合签名——
	// 证据不得跨行合算,合法多语言输出不得误判翻转。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	require.Equal(t, "Démarrage terminé\n", string(first))
	batch := "שלום עולם\nمرحبا بالعالم\n"
	out := dec.Write([]byte(batch))
	require.Equal(t, batch, string(out), "多语言同批不得误判翻转: %q", out)
}

func TestOutputDecoder_MultilingualBatchNotFlipped(t *testing.T) {
	// 回归(review):含希伯来语和阿拉伯语的聊天行与其他 UTF-8 行同批到达时,
	// 门禁作用在整块重解码内容上——合法行错位产生的替换符否决翻转,
	// 健康流及其后续输出不得乱码。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	require.Equal(t, "Démarrage terminé\n", string(first))
	chunk := "[INFO] ✓ Backup complete ✓\n[chat] שלום: مرحبا\n"
	out := dec.Write([]byte(chunk))
	require.Equal(t, chunk, string(out), "多语言同批不得误翻: %q", out)
	after := dec.Write([]byte("服务器正常运行\n"))
	require.Equal(t, "服务器正常运行\n", string(after), "后续 UTF-8 中文不得乱码: %q", after)
}

func TestOutputDecoder_SplitANSILineStillRecovers(t *testing.T) {
	// 回归(review):ANSI 着色 GBK 行在两个着色字段之间被管道分块切断时,
	// 候选行留存到行尾再裁决,恢复不得因分块失效。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	part1 := []byte{'\x1b', '[', '3', '1', 'm', 0xCD, 0xA3, '\x1b', '[', '0', 'm', ' '}
	part2 := []byte{'\x1b', '[', '3', '2', 'm', 0xCD, 0xA8, '\x1b', '[', '0', 'm', '\n'}
	out1 := dec.Write(part1)
	out2 := dec.Write(part2)
	full := append(append(out1, out2...), dec.Flush()...)
	require.Contains(t, string(full), "停", "分块 ANSI 行必须恢复: %q", full)
	require.Contains(t, string(full), "通", "分块 ANSI 行必须恢复: %q", full)
	require.True(t, utf8.Valid(full))
}

func TestOutputDecoder_SplitInsideEscapeSequenceRecovers(t *testing.T) {
	// 回归(review):分块切在 ANSI 转义序列内部时恢复同样成立。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	line := []byte{'\x1b', '[', '3', '1', 'm', 0xCD, 0xA3, '\x1b', '[', '0', 'm', ' ', '\x1b', '[', '3', '2', 'm', 0xCD, 0xA8, '\x1b', '[', '0', 'm', '\n'}
	var full []byte
	// 逐字节送达是最极端的分块形态
	for _, b := range line {
		full = append(full, dec.Write([]byte{b})...)
	}
	full = append(full, dec.Flush()...)
	require.Contains(t, string(full), "停", "转义序列内切分必须恢复: %q", full)
	require.Contains(t, string(full), "通", "转义序列内切分必须恢复: %q", full)
}

func TestOutputDecoder_StrikethroughDigitNotFlipped(t *testing.T) {
	// 回归(review):组合删除线附着在数字上是合法排版,孤立单组合符只做行尾留存,
	// 不作翻转授权——含 U+0336 的合法 UTF-8 行被分块切断时不得误翻整流。
	dec := newOutputDecoder()
	first := dec.Write([]byte("Démarrage terminé\n"))
	require.Equal(t, "Démarrage terminé\n", string(first))
	line := "[chat] 2̶0 你好"
	out1 := dec.Write([]byte(line))
	out2 := dec.Write([]byte("\n"))
	full := append(out1, out2...)
	require.Equal(t, line+"\n", string(full), "删除线数字行不得误翻: %q", full)
	after := dec.Write([]byte("服务器正常运行\n"))
	require.Equal(t, "服务器正常运行\n", string(after), "后续输出不得乱码: %q", after)
}

func TestOutputDecoder_CorruptByteDoesNotBorrowNeighborEvidence(t *testing.T) {
	// 回归(review):正向汉字证据只来自带触发证据的行——坏字节行本身凑不够汉字时,
	// 不得借后续健康中文行的 GBK 巧合解读凑数翻转,健康行与后续输出不得乱码。
	dec := newOutputDecoder()
	dec.Write([]byte("Démarrage terminé\n"))
	out1 := dec.Write([]byte{'b', 'a', 'd', ' ', 0xff, ' '})
	out2 := dec.Write([]byte("\n启动完成\n"))
	full := append(out1, out2...)
	require.Contains(t, string(full), "启动完成", "健康行不得乱码: %q", full)
	after := dec.Write([]byte("服务器正常运行\n"))
	require.Equal(t, "服务器正常运行\n", string(after), "后续输出不得乱码: %q", after)
}

func TestOutputDecoder_SplitFourByteGB18030StillRecovers(t *testing.T) {
	// 回归(review):管道读切在四字节 GB18030 字符(如 emoji)第三字节时,
	// 流式探测不把残缺尾部计成替换符——前一行完整诊断照常翻转恢复,
	// 残缺尾部留存 carry,末字节到达后字符完整还原。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	// 失败 GBK = CA A7 B0 DC;94 39 FC 36 是 GB18030 四字节 emoji 😀
	out1 := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC, '\n', 0x94, 0x39, 0xFC})
	out2 := dec.Write([]byte{0x36})
	full := append(append(out1, out2...), dec.Flush()...)
	require.Contains(t, string(full), "失败", "诊断必须恢复: %q", full)
	require.Contains(t, string(full), "😀", "切碎的四字节字符必须还原: %q", full)
	require.True(t, utf8.Valid(full))
}

func TestOutputDecoder_ShortGBKBatchRecoversAcrossLines(t *testing.T) {
	// 回归(review):真 GBK 短行批——触发行只解出一个汉字、邻行巧合是合法 UTF-8
	// 不构成触发时,整块汉字证据照算,整批仍应翻转恢复。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	// 错 GBK=B4ED(非法 UTF-8,触发行,只一个汉字);停 GBK=CDA3(巧合合法 UTF-8,不触发)
	batch := []byte{0xB4, 0xED, '\n', 0xCD, 0xA3, '\n'}
	out := dec.Write(batch)
	full := append(out, dec.Flush()...)
	require.Contains(t, string(full), "错", "触发行汉字必须恢复: %q", full)
	require.Contains(t, string(full), "停", "邻行汉字必须一并恢复: %q", full)
}

func TestDecodeGBLenientCountNewlineBoundaryStrict(t *testing.T) {
	// 回归(review):0x94 0x39 是 GB18030 四字节序列的合法前缀,换行前的 dangling
	// 序列必须计替换符(换行是硬边界,不存在「还没来齐」);仅末尾无换行尾巴宽限。
	_, withNewline := decodeGBLenientCount([]byte{0x94, 0x39, '\n'})
	require.GreaterOrEqual(t, withNewline, 1, "换行前 dangling 序列必须计替换符")
	_, noNewline := decodeGBLenientCount([]byte{0x94, 0x39})
	require.Equal(t, 0, noNewline, "末尾无换行尾巴按流式宽限")
}

func TestOutputDecoder_InteractivePromptNotWithheld(t *testing.T) {
	// 回归(review):门禁未通过时,不带候选证据的无换行提示必须立即放行——
	// 进程等待输入的提示被扣留,管理员永远看不到。
	dec := newOutputDecoder()
	dec.Write([]byte("Démarrage terminé\n"))
	// 坏字节行触发嫌疑但门禁必然失败(零替换符门),同批的无换行提示应照常输出
	out := dec.Write([]byte{'b', 'a', 'd', ' ', 0xff, '\n', '>', ' '})
	require.Contains(t, string(out), "> ", "交互提示不得被扣留: %q", out)
}

func TestOutputDecoder_StrayByteValidPairNotFlipped(t *testing.T) {
	// 回归(review):杂散字节与 ASCII 字母碰巧配成合法 GB18030 对(抯)时,
	// 连贯 UTF-8 中文行不得供给正向证据——健康行与后续输出不得乱码。
	dec := newOutputDecoder()
	dec.Write([]byte("Démarrage terminé\n"))
	out := dec.Write([]byte{'i', 't', 0x92, 's', ' ', 'r', 'e', 'a', 'd', 'y', '\n'})
	out = append(out, dec.Write([]byte("你好\n"))...)
	require.Contains(t, string(out), "你好", "健康中文行不得乱码: %q", out)
	after := dec.Write([]byte("服务器正常运行\n"))
	require.Equal(t, "服务器正常运行\n", string(after), "后续输出不得乱码: %q", after)
}

func TestOutputDecoder_SplitANSIEscapeKeepsContext(t *testing.T) {
	// 回归(review):转义残段随提示发射会丢逃逸语境,下块的签名分析被抑制——
	// 残段须留存 carry,下块合并后完整逃逸照常剥离,GBK 恢复不因分块失效。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	// 第一块:GBK 错(单汉字证据不足) + 转义残段 ESC[3
	dec.Write([]byte{0xB4, 0xED, '\n', 0x1b, '[', '3'})
	// 第二块:1m + GBK 停通 + 换行
	out := dec.Write([]byte{'1', 'm', 0xCD, 0xA3, 0xCD, 0xA8, '\n'})
	full := append(out, dec.Flush()...)
	require.Contains(t, string(full), "停", "分块逃逸场景必须恢复: %q", full)
	require.Contains(t, string(full), "通", "分块逃逸场景必须恢复: %q", full)
}

func TestOutputDecoder_LiteralFFFDInGBKRecovers(t *testing.T) {
	// 回归(review):GB18030 显式编码的 U+FFFD(84 31 A4 37)是合法帧,
	// 不得计为解码错误否决翻转——含字面替换符的诊断照常恢复。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	// 失败 GBK = CA A7 B0 DC;字面 U+FFFD = 84 31 A4 37
	out := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC, 0x84, 0x31, 0xA4, 0x37, '\n'})
	full := append(out, dec.Flush()...)
	require.Contains(t, string(full), "失败", "含字面替换符的诊断必须恢复: %q", full)
	require.True(t, utf8.Valid(full))
}

func TestOutputDecoder_MultilingualEmojiChatNotFlipped(t *testing.T) {
	// 回归(review):希伯来文+阿拉伯文+emoji 的合法聊天行——emoji 强解 GBK 落进
	// 不可映射字节对,结构扫描必须经逐帧核验计为错误,门禁否决翻转,
	// 合法聊天与后续输出不得乱码。
	dec := newOutputDecoder()
	dec.Write([]byte("Démarrage terminé\n"))
	line := "[chat] שלום مرحبا 🤖\n"
	out := dec.Write([]byte(line))
	require.Equal(t, line, string(out), "合法多语言聊天不得误翻: %q", out)
	after := dec.Write([]byte("服务器正常运行\n"))
	require.Equal(t, "服务器正常运行\n", string(after), "后续输出不得乱码: %q", after)
}

func TestOutputDecoder_LetterTerminatedPromptNotWithheld(t *testing.T) {
	// 回归(review):交互提示常以字母结尾(Y/N),末尾字母不得被扣留——
	// 进程停下等输入时管理员必须看到完整提示。
	dec := newOutputDecoder()
	dec.Write([]byte("Démarrage terminé\n"))
	out := dec.Write([]byte{'b', 'a', 'd', ' ', 0xff, '\n', 'Y', '/', 'N'})
	require.Contains(t, string(out), "Y/N", "字母结尾的提示必须完整发射: %q", out)
}

func TestOutputDecoder_CompleteEscapeTailNotSplit(t *testing.T) {
	// 回归(review):行尾完整闭合的颜色码不得被拆——终止字母 m 随序列整体发射,
	// 下块开头的组合符不会把它误认作附着基字符,GBK 恢复签名不被抑制。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	// 同批:坏字节行(触发但门禁失败) + 无换行尾巴以完整颜色码结尾
	dec.Write([]byte{'x', 0xff, '\n', 0x1b, '[', '0', 'm'})
	// 下块:GBK 停通 + 换行
	out := dec.Write([]byte{0xCD, 0xA3, 0xCD, 0xA8, '\n'})
	full := append(out, dec.Flush()...)
	require.Contains(t, string(full), "停", "闭合逃逸尾巴不得抑制恢复: %q", full)
	require.Contains(t, string(full), "通", "闭合逃逸尾巴不得抑制恢复: %q", full)
}

func TestOutputDecoder_PrivateUseCharDoesNotBlockRecovery(t *testing.T) {
	// 回归(review):GBK 用户自定义区的合法私用字符(如 AAA1)不得计为错误否决
	// 翻转——同一行本可恢复的中文诊断照常还原。
	dec := newOutputDecoder()
	dec.Write([]byte{0xD7, 0xB4, '\n'}) // 状(锁 UTF-8)
	// 失败 GBK = CA A7 B0 DC;私用字符帧 = AA A1(UDC 区)
	out := dec.Write([]byte{0xCA, 0xA7, 0xB0, 0xDC, 0xAA, 0xA1, '\n'})
	full := append(out, dec.Flush()...)
	require.Contains(t, string(full), "失败", "含私用字符的诊断必须恢复: %q", full)
	require.True(t, utf8.Valid(full))
}

func TestOutputDecoder_NonUDCUnmappedStillVetoes(t *testing.T) {
	// 回归:豁免区之外的不可映射帧照旧计错——多语言 emoji 聊天不误翻的保护不变。
	dec := newOutputDecoder()
	dec.Write([]byte("Démarrage terminé\n"))
	line := "[chat] שלום مرحبا 🤖\n"
	out := dec.Write([]byte(line))
	require.Equal(t, line, string(out), "合法聊天不得误翻: %q", out)
}
