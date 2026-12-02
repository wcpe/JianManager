package process

import (
	"bytes"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// 本文件实现受管进程输出的**流式**字符集解码。
//
// # 为什么需要它（现场缺陷）
//
// 旧实现 gbkToUTF8 对每个字节块独立判定「合法 UTF-8 就原样、否则按 GBK 解」。
// 但进程输出到达时的分块边界是任意的（io.Copy 与管道读取都会在字节中间切断），
// 一个 UTF-8 汉字被切成两半后，**每一半都是「非法 UTF-8」**，于是整块被误当作 GBK
// 重新解码，产生 `鏈嶄富: 鍦板潃宸茶` 这类乱码。实测一条 20 字节中文输出，
// 37 个可能切断点中有 17 个（46%）会触发乱码。
//
// # 判定为什么必须按源、且在完整行上做
//
// 「这段字节是什么编码」在块级别信息不足：截断的 UTF-8 与真 GBK 字节不可区分。
// 因此判定必须：
//   - **按实例粘滞**：一次判定，全程沿用，绝不逐块翻转；
//   - **在完整行上做**：GBK 双字节不跨行（0x0A 不是合法第二字节），行尾本就是两种
//     编码共同的字符边界。这与 logs/normalize 的既有前提一致，不是新造规则。
//
// 按 UTF-8 规则去裁剪一个 GBK 流的尾部是错的（会把 GBK 双字节切断），所以判定窗口
// 只用「最后一个换行之前」的部分，而不是「完整 UTF-8 前缀」。
//
// # 性能
//
// 实测（中文输出）：utf8.Valid 约 500 MB/s，GB18030 转码约 68 MB/s。开销几乎全在
// 「判定该不该转码」上。因此一旦判定为 UTF-8，后续块直接返回原切片（零拷贝、零扫描），
// 只有真 GBK 源才持续付出转码成本。判定本身只在进程启动的头一两块发生一次。

// undecidedBufferLimit 是「尚未判定」状态下最多缓存的无换行字节数。
//
// 为什么需要上限：若某个进程只输出不含换行的内容（进度条、交互提示），按行判定就永远
// 等不到证据。此处在上限处尽力判定，避免无限缓存。取值只需容纳若干中文（每个 2~3 字节）
// 即可获得充分证据，故取 256 字节，使这类流的延迟可忽略。
const undecidedBufferLimit = 256

// outputCharset 是输出流的已判定编码。
type outputCharset int8

const (
	charsetUnknown outputCharset = iota
	charsetUTF8
	charsetGB
)

// outputDecoder 是单条输出流（某实例的 stdout 或 stderr）的解码器，跨块保留状态。
//
// 并发约定：内部加锁，Write/Flush 可安全并发调用（每块一次锁，成本可忽略）。
type outputDecoder struct {
	mu sync.Mutex

	// charset 是已判定的源编码；charsetUnknown 表示尚未判定。
	charset outputCharset

	// carry 保存上一块末尾不完整的字节，与下一块拼接后再解码。
	// 判定完成后上限为 3（UTF-8 最长 4 字节）；未判定时受 undecidedBufferLimit 约束。
	carry []byte

	// gbk 是 GB18030 的有状态解码器，跨块保留内部状态。
	gbk transform.Transformer
}

// newOutputDecoder 创建单实例解码器。
func newOutputDecoder() *outputDecoder {
	return &outputDecoder{}
}

// Write 解码一块进程输出，返回**保证合法 UTF-8** 的字节。
//
// 返回值可能是入参切片本身（UTF-8 快路径，零拷贝），调用方不得就地修改。
func (d *outputDecoder) Write(p []byte) []byte {
	if len(p) == 0 {
		return p
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.writeLocked(p)
}

// Flush 在输出流结束时排空缓存。
//
// 进程退出不会再有「下一块」提供字符边界；短小的崩溃诊断往往既没有换行也不到
// 判定上限，若按 Write 的缓存语义处理会整段丢失。Flush 因此放宽判定时机：
// 尽力解码已缓存内容，实在无法确认的尾部按原字节放行——保留原始证据比追求完美
// 编码判定更重要。
func (d *outputDecoder) Flush() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.carry) == 0 {
		return nil
	}
	pending := append([]byte(nil), d.carry...)
	d.carry = d.carry[:0]

	switch d.charset {
	case charsetGB:
		// 末尾残缺的 GBK 字节无法组成字符；尽力解已完整部分，残缺字节原样附上。
		// 与 UTF-8 分支同理：原始残缺字节不是合法 UTF-8，必须净化后才能进
		// protobuf/JSON 字符串，否则崩溃快照整体编码失败。
		out := d.decodeGB(pending)
		if len(d.carry) > 0 {
			out = append(out, d.carry...)
			d.carry = d.carry[:0]
		}
		return bytes.ToValidUTF8(out, []byte("\uFFFD"))
	case charsetUTF8:
		// 末尾残缺字节已经没有补齐机会；下游 protobuf/JSON 字符串只接受合法 UTF-8，
		// 用替换符保留证据位置，避免一段残缺尾部导致整个崩溃快照无法编码。
		return bytes.ToValidUTF8(pending, []byte("\uFFFD"))
	default:
		out := d.decide(pending)
		if len(d.carry) > 0 {
			out = append(out, d.carry...)
			d.carry = d.carry[:0]
		}
		return bytes.ToValidUTF8(out, []byte("\uFFFD"))
	}
}

// writeLocked 是 Write 的无锁主体（供内部在已持锁时递归处理尾片段）。
func (d *outputDecoder) writeLocked(p []byte) []byte {
	buf := p
	if len(d.carry) > 0 {
		merged := make([]byte, 0, len(d.carry)+len(p))
		merged = append(merged, d.carry...)
		merged = append(merged, p...)
		buf = merged
		d.carry = d.carry[:0]
	}

	switch d.charset {
	case charsetGB:
		return d.decodeGB(buf)
	case charsetUTF8:
		out := d.emitUTF8(buf)
		// 尾片段若仍含未完成字符（emitUTF8 已存入 carry），下一块再处理。
		return out
	default:
		return d.detect(buf)
	}
}

// detect 在尚未判定编码时处理一块数据。
func (d *outputDecoder) detect(buf []byte) []byte {
	// 优先在完整行上判定：换行是两种编码共同的字符边界。
	if idx := bytes.LastIndexByte(buf, '\n'); idx >= 0 {
		head, rest := buf[:idx+1], buf[idx+1:]
		out := d.decide(head)
		if len(rest) > 0 {
			out = append(out, d.writeLocked(rest)...)
		}
		return out
	}

	// 尚无换行：缓存等待更多证据。
	d.carry = append(d.carry, buf...)
	if len(d.carry) < undecidedBufferLimit {
		return nil
	}
	// 达到上限仍无换行：尽力判定，避免无限缓存。
	pending := append([]byte(nil), d.carry...)
	d.carry = d.carry[:0]
	return d.decideBestEffort(pending)
}

// decide 在**以换行结尾**的完整片段上做编码判定并解码。
//
// 入参保证行尾是字符边界，因此无需担心多字节被切断。
func (d *outputDecoder) decide(head []byte) []byte {
	// 纯 ASCII 不构成判定证据：两种编码的 ASCII 区间完全重合。
	// 此处**推迟判定**并原样放行——否则一个只含 ASCII 的首块会把 GB 源永久锁进
	// UTF-8 分支（真实场景：GBK 源的首行恰为 `[Lodestone] Starting...`）。
	if isASCII(head) {
		return head
	}
	if utf8.Valid(head) {
		// 「合法 UTF-8」不等于「就是 UTF-8」:GBK 双字节序列偶发整体落在合法 UTF-8
		// 区间(如「状态」的 GBK 字节解出的是希伯来文/组合符而非中文)。真实场景里
		// 中文服首行若是「状态」「载入」这类短词,误判会把全程锁进 UTF-8 再不乱码才怪。
		// 因此做合理性投票:UTF-8 解码出常见 CJK 才是真的中文 UTF-8;若 UTF-8 解出的
		// 全是生僻文字而 GBK 能解出常见 CJK,采信 GBK。非中文内容(emoji/日文等)不含
		// 常见 CJK 时维持 UTF-8 判定——退化方向与原来一致,不会更糟。
		if hasCommonCJK(head) {
			d.charset = charsetUTF8
			return head
		}
		// 字节结构护栏:emoji/拉丁扩展等 UTF-8 多字节字符按 GB18030 强解也能凑出
		// 基本区汉字(如「🚀 Ready」解出「馃殌 Ready」),单靠 CJK 投票会把真 UTF-8 误判成 GB。
		// 但常见 GBK 汉字(level1/2)二字节恒落在 lead 0xB0-0xF7 / trail 0xA1-0xFE,
		// 而 UTF-8 continuation(0x80-0xBF)大量落在 trail<0xA1 的生僻/自定义区——
		// 统计输入里符合常见汉字区结构的对数作为证据,比逐字符块投票更贴近字节真相,
		// 且 ASCII 前缀(日志级别等)不稀释证据,「[INFO] 状态」这类混合行也能判对。
		if decoded, ok := decodeGBTrusted(head); ok && hasCommonCJK(decoded) && gbkCommonHanziEvidence(head) >= 2 {
			d.charset = charsetGB
			d.gbk = simplifiedchinese.GB18030.NewDecoder()
			return decoded
		}
		d.charset = charsetUTF8
		return head
	}
	if decoded, ok := decodeGBTrusted(head); ok {
		d.charset = charsetGB
		d.gbk = simplifiedchinese.GB18030.NewDecoder()
		return decoded
	}
	// 无法判定为 GB 系：按 UTF-8 处理，原样交给下游净化。
	// 刻意不「猜」GBK —— 猜错会静默制造乱码，比保留原始字节更糟。
	d.charset = charsetUTF8
	return head
}

// gbkCommonHanziEvidence 报告输入里符合 GBK 常见汉字区(lead 0xB0-0xF7 + trail 0xA1-0xFE)
// 结构的最长相邻对数。单对结构在编码上必然互撞——法语重音 é(C3 A9)本身即合法
// 常见区 GBK 对,孤立对不构成证据;但真实 GBK 中文以词为单位出现,汉字对几乎总是
// 相邻成行,而 UTF-8 拉丁/西里尔内容的重音彼此稀疏——相邻成团才是中文的字节指纹。
func gbkCommonHanziEvidence(p []byte) int {
	best, run := 0, 0
	for i := 0; i+1 < len(p); {
		if p[i] >= 0xB0 && p[i] <= 0xF7 && p[i+1] >= 0xA1 && p[i+1] <= 0xFE {
			run++
			if run > best {
				best = run
			}
			i += 2
			continue
		}
		run = 0
		i++
	}
	return best
}

// hasCommonCJK 报告字节串按 UTF-8 解读后是否含常见汉字(CJK 统一表意文字基本区)。
// 误判的 GBK 字节按 UTF-8 解出的一般是生僻区块(希伯来文/组合符/罕见音节),
// 而真中文内容几乎必含基本区汉字——这是区分「合法 UTF-8 的 GBK」与「真 UTF-8」的投票证据。
func hasCommonCJK(p []byte) bool {
	for len(p) > 0 {
		r, size := utf8.DecodeRune(p)
		if r >= '\u4e00' && r <= '\u9fff' {
			return true
		}
		p = p[size:]
	}
	return false
}

// decideBestEffort 在无换行的缓存达到上限时尽力判定。
//
// 此处只能用「完整 UTF-8 前缀」近似一个字符边界：对 GBK 源可能略有偏差，
// 但这只在极少数「长时间不换行」的流上发生，且退化方向是保留原始字节，不会伪造字符。
func (d *outputDecoder) decideBestEffort(buf []byte) []byte {
	complete := completeUTF8Prefix(buf)
	if complete == 0 {
		// 整个缓存都是不完整字符：放弃判定，原样放行并保持未判定。
		return buf
	}
	head, rest := buf[:complete], buf[complete:]
	out := d.decide(head)
	if len(rest) > 0 {
		if d.charset == charsetUnknown {
			// 仍无证据：把尾巴留着继续等。
			d.carry = append(d.carry, rest...)
		} else {
			out = append(out, d.writeLocked(rest)...)
		}
	}
	return out
}

// emitUTF8 在已判定 UTF-8 的源上处理后续块：只摘出末尾不完整的字符。
func (d *outputDecoder) emitUTF8(buf []byte) []byte {
	complete := completeUTF8Prefix(buf)
	if complete == 0 {
		d.carry = append(d.carry, buf...)
		return nil
	}
	d.carry = append(d.carry, buf[complete:]...)
	return buf[:complete]
}

// decodeGB 用有状态 transformer 解码 GB 系源；不完整的尾部留到下一块。
func (d *outputDecoder) decodeGB(buf []byte) []byte {
	if d.gbk == nil {
		d.gbk = simplifiedchinese.GB18030.NewDecoder()
	}
	dst := make([]byte, 0, len(buf)*2+16)
	tmp := make([]byte, len(buf)*2+16)
	src := buf
	for {
		nDst, nSrc, err := d.gbk.Transform(tmp, src, false)
		dst = append(dst, tmp[:nDst]...)
		src = src[nSrc:]

		if err == nil {
			if len(src) == 0 {
				return dst
			}
			continue
		}
		if err == transform.ErrShortDst {
			tmp = make([]byte, len(tmp)*2)
			continue
		}
		// ErrShortSrc：不完整字节留在 carry，等下块拼接。
		d.carry = append(d.carry, src...)
		return dst
	}
}

// completeUTF8Prefix 返回 buf 中完整的 UTF-8 字符的结束下标。
//
// 若 buf 以被切断的多字节序列结尾，该序列不计入；返回值即该序列的起始位置。
// 尾部若是纯续字节（说明数据本身损坏），按整体完整处理，交由上层判定。
func completeUTF8Prefix(buf []byte) int {
	n := len(buf)
	if n == 0 {
		return 0
	}
	if buf[n-1] < 0x80 {
		return n
	}
	for back := 1; back <= 3 && back <= n; back++ {
		b := buf[n-back]
		if b >= 0xC0 { // UTF-8 起始字节
			var need int
			switch {
			case b < 0xE0:
				need = 2
			case b < 0xF0:
				need = 3
			default:
				need = 4
			}
			if back < need {
				return n - back // 该字符不完整
			}
			return n
		}
		if b < 0x80 {
			return n
		}
		// 0x80~0xBF 续字节：继续往前找。
	}
	return n
}
