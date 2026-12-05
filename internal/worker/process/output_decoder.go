package process

import (
	"bytes"
	"math/bits"
	"sync"
	"unicode"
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

// suspectBufferLimit 是嫌疑缓存的上限。真 GBK 误锁流在远小于此的证据内即凑齐汉字对翻转;
// 到上限仍无证据说明不是可恢复的 GBK 中文流,净化放行避免无限缓存(不换行的进度条类输出)。
const suspectBufferLimit = 4096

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

	// suspect 保存「已锁 UTF-8 但出现非法 UTF-8」后的原始字节,等待换行/上限/Flush 一次性裁决。
	// 与 carry 互斥:嫌疑态期间一切输入进 suspect,carry 恒空。
	suspect []byte

	// gbk 是 GB18030 的有状态解码器，跨块保留内部状态。
	gbk transform.Transformer

	// pinned 为真表示编码由实例显式配置钉死：跳过全部自动判定与翻转启发式。
	// 显式配置是消除「猜编码」问题域的正解——配置后零猜测零误判，
	// UTF-8 钉死也免去逐块扫描，性能优于任何启发式路径。
	pinned bool

	// onDecision 在编码判定/翻转发生时回调（charset, strongEvidence），
	// 供类型记忆持久化高置信结论；nil 表示不上报。
	onDecision func(charset outputCharset, strong bool)
}

// newOutputDecoder 创建单实例解码器。
func newOutputDecoder() *outputDecoder {
	return &outputDecoder{}
}

// newOutputDecoderPinned 创建显式编码钉死的解码器：gb 为真钉 GB18030，否则钉 UTF-8。
// 钉死后跳过全部自动判定与翻转启发式，首字节起即按指定编码解码。
func newOutputDecoderPinned(gb bool) *outputDecoder {
	d := &outputDecoder{pinned: true}
	if gb {
		d.charset = charsetGB
		d.gbk = simplifiedchinese.GB18030.NewDecoder()
	} else {
		d.charset = charsetUTF8
	}
	return d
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
	if len(d.carry) == 0 && len(d.suspect) == 0 {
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
		// 进程结束是最后裁决时机:等不到换行的崩溃诊断(如「失败」)在此对累计证据
		// 一次性判决——凑齐汉字对即按 GBK 还原整段,否则净化放行,两种方向都保证
		// 输出是合法 UTF-8,崩溃快照不会因编码失败整体报废。
		if len(d.suspect) > 0 {
			suspect := append([]byte(nil), d.suspect...)
			d.suspect = d.suspect[:0]
			// EOF 不再有下一块:末尾残缺不是写边界截断而是最终证据,必须整行评估——
			// 按 Write 的截断假设排除尾部会把唯一的非法性证据(如 GBK「瀚」E5AB 恰似
			// UTF-8 未完成序列)藏掉,让整行走有损净化变成乱码。
			// 模糊尾部收紧门槛:要求完整 GB18030 解码无任何替换字符,且汉字证据照旧——
			// 真 UTF-8 截断尾强解 GBK 必然错位出替换符,过不了完整解码门。
			// UTF-8 解读本身含常见汉字即是否决:截断的 UTF-8 中文诊断强解 GBK 也常能
			// 凑出无替换符的完整解码(错位字节恰好配成合法对),仅靠严格门照样误翻——
			// 但真 GBK 字节按 UTF-8 解读几乎不可能落在常见汉字区(需连续多个三字
			// 节序列巧合对齐),而真 UTF-8 中文诊断必然整行连贯汉字。
			if !utf8.Valid(suspect) && !hasCommonCJK(suspect) {
				if decoded, ok := decodeGBTrusted(suspect); ok && countCommonCJK(decoded) >= 2 {
					d.charset = charsetGB
					d.gbk = simplifiedchinese.GB18030.NewDecoder()
					d.reportDecision(charsetGB, true)
					return decoded
				}
			}
			return bytes.ToValidUTF8(suspect, []byte("\uFFFD"))
		}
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
		if d.pinned {
			// 显式钉死 UTF-8：只摘末尾不完整字符，不做任何翻转扫描。
			complete := completeUTF8Prefix(buf)
			d.carry = append(d.carry, buf[complete:]...)
			return bytes.ToValidUTF8(buf[:complete], []byte("�"))
		}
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
			d.reportDecision(charsetUTF8, true)
			return head
		}
		// 字节结构护栏:emoji/拉丁扩展等 UTF-8 多字节字符按 GB18030 强解也能凑出
		// 基本区汉字(如「🚀 Ready」解出「馃殌 Ready」),单靠 CJK 投票会把真 UTF-8 误判成 GB。
		// 但常见 GBK 汉字(level1/2)二字节恒落在 lead 0xB0-0xF7 / trail 0xA1-0xFE,
		// 而 UTF-8 continuation(0x80-0xBF)大量落在 trail<0xA1 的生僻/自定义区——
		// 统计输入里符合常见汉字区结构的对数作为证据,比逐字符块投票更贴近字节真相,
		// 且 ASCII 前缀(日志级别等)不稀释证据,「[INFO] 状态」这类混合行也能判对。
		// 连贯文字否决:UTF-8 解读若本身是成串的西里尔/希腊字母(俄语等控制台合法文字),
		// 其二字节序列在字节结构上与 GBK 汉字对天然互撞,任何字节证据都会说谎——
		// 此时不得翻转,否则俄语控制台整路乱码。
		if !plausibleConsoleScriptCount(head) {
			if decoded, ok := decodeGBTrusted(head); ok && hasCommonCJK(decoded) {
				// 相邻成团证据(强度最高):真实 GBK 中文以词为单位成行。
				// 隔离汉字证据:字段分隔符/ANSI 颜色码会把汉字隔开,相邻对数永远到不了 2,
				// 但这类流的 UTF-8 解读会落在希伯来/阿拉伯/组合符等游戏机控制台事实上
				// 不会出现的文字区——巧合签名本身就是证据,且法语重音/俄语西里尔等合法
				// 文本不落在这些区间,不受误伤。
				if gbkCommonHanziEvidence(head) >= 2 ||
					(gbkCommonHanziPairTotal(head) >= 2 && gbkCoincidenceSignature(head)) {
					d.charset = charsetGB
					d.gbk = simplifiedchinese.GB18030.NewDecoder()
					d.reportDecision(charsetGB, true)
					return decoded
				}
			}
		}
		d.charset = charsetUTF8
		d.reportDecision(charsetUTF8, false)
		return head
	}
	if decoded, ok := decodeGBTrusted(head); ok {
		d.charset = charsetGB
		d.gbk = simplifiedchinese.GB18030.NewDecoder()
		d.reportDecision(charsetGB, true)
		return decoded
	}
	// 无法判定为 GB 系：按 UTF-8 处理，原样交给下游净化。
	// 刻意不「猜」GBK —— 猜错会静默制造乱码，比保留原始字节更糟。
	d.charset = charsetUTF8
	d.reportDecision(charsetUTF8, false)
	return head
}

// reportDecision 在编码锁定/翻转时上报结论（供类型记忆持久化高置信判定）。
func (d *outputDecoder) reportDecision(cs outputCharset, strong bool) {
	if d.onDecision != nil {
		d.onDecision(cs, strong)
	}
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

// gbkCommonHanziPairTotal 统计输入里符合 GBK 常见汉字区结构的对数(不要求相邻)。
// 与 gbkCommonHanziEvidence 互补:被分隔符/ANSI 颜色码隔离的汉字相邻成团证据恒为 1,
// 但一行真实中文通常仍有多个汉字,总量证据能覆盖这类隔离分布。
func gbkCommonHanziPairTotal(p []byte) int {
	total := 0
	for i := 0; i+1 < len(p); {
		if p[i] >= 0xB0 && p[i] <= 0xF7 && p[i+1] >= 0xA1 && p[i+1] <= 0xFE {
			total++
			i += 2
			continue
		}
		i++
	}
	return total
}

// implausibleConsoleRangeMask 报告按 UTF-8 解读后命中「游戏机控制台事实上不会出现」
// 文字区的**区段位掩码**:位0 希伯来(U+0590-U+05FF)、位1 阿拉伯/叙利亚/塔纳(U+0600-U+08FF)、
// 位2 组合附加符(U+0300-U+036F)。GBK 字节巧合为合法 UTF-8 时解读离散地散落在多个区段
// (如「状态」同时解出塔纳文与组合符),而真实的希伯来/阿拉伯文本是**单一区段连贯文字**——
// 因此证据要求命中至少两个不同区段(用 bits.OnesCount 判定),连贯真文字不构成巧合签名。
func implausibleConsoleRangeMask(p []byte) int {
	mask := 0
	for len(p) > 0 {
		r, size := utf8.DecodeRune(p)
		if r == utf8.RuneError && size <= 1 {
			break
		}
		switch {
		case r >= '\u0590' && r <= '\u05ff':
			mask |= 1
		case r >= '\u0600' && r <= '\u08ff':
			mask |= 2
		case r >= '\u0300' && r <= '\u036f':
			mask |= 4
		}
		p = p[size:]
	}
	return mask
}

// stripANSIEscapes 剥离 ANSI CSI 转义序列(ESC [ 参数字节 终结字节),
// 返回仅供编码判定分析用的副本;不在分析内的字节原样保留。
func stripANSIEscapes(p []byte) []byte {
	out := make([]byte, 0, len(p))
	for i := 0; i < len(p); {
		if p[i] == 0x1b && i+1 < len(p) && p[i+1] == '[' {
			j := i + 2
			for j < len(p) && p[j] >= 0x30 && p[j] <= 0x3f {
				j++
			}
			if j < len(p) && p[j] >= 0x40 && p[j] <= 0x7e {
				i = j + 1
				continue
			}
		}
		out = append(out, p[i])
		i++
	}
	return out
}

// gbkCoincidenceSignature 判定 UTF-8 解读是否带「巧合签名」:要么稀有文字落在至少两个
// 不同区段(真实文本是单一区段连贯文字,巧合解读才离散跨区),要么出现两个以上裸组合附加符——
// 组合符在现实文字里必须附着基字符零星出现,成串裸组合符(如「停」「通」巧合解读)不是任何真实文字。
func gbkCoincidenceSignature(p []byte) bool {
	// ANSI 转义序列是终端控制指令而非可见文字:其收尾字母(如颜色序列的 m)会被误认为
	// 组合符的附着基字符,从而抑制巧合签名。分析副本先剥离转义序列,仅用于判定,不影响输出。
	// 无 ESC 时零分配直接用原切片——热路径不为小概率形态付拷贝成本。
	if bytes.IndexByte(p, 0x1b) >= 0 {
		p = stripANSIEscapes(p)
	}
	if bits.OnesCount(uint(implausibleConsoleRangeMask(p))) >= 2 {
		return true
	}
	// 组合符附着对象为字母时是真实排版(越南语等分解重音文字合法存在),
	// 只有附着标点/符号/其他组合符的才算巧合签名——真实文字不存在那种附着形态。
	// 附着基字符是「最近一个非组合符」而非紧邻前一字符:越南语叠加重音(如 ê 再加声调)
	// 第二层组合符的紧邻前字符是上一层组合符,若按紧邻判定会把合法叠音误当孤立符号。
	combining := 0
	var lastBase rune
	for len(p) > 0 {
		r, size := utf8.DecodeRune(p)
		if r == utf8.RuneError && size <= 1 {
			break
		}
		if r >= '\u0300' && r <= '\u036f' {
			if lastBase == 0 || !unicode.IsLetter(lastBase) {
				combining++
			}
		} else {
			lastBase = r
		}
		p = p[size:]
	}
	return combining >= 2
}

// plausibleConsoleScriptCount 判定 UTF-8 解读是否为「连贯单脚本文字」:非拉丁字母集中落在
// 同一个文字区(西里尔/希腊)且数量足够。真实俄语/希腊语控制台文字是连贯单脚本的;GBK 字节
// 巧合解读则离散跨多个区段(如「系统状态」同落希腊/塔纳/组合符),不构成连贯文字,不否决。
func plausibleConsoleScriptCount(p []byte) bool {
	cyrillic, greek, other := 0, 0, 0
	for len(p) > 0 {
		r, size := utf8.DecodeRune(p)
		if r == utf8.RuneError && size <= 1 {
			break
		}
		switch {
		case r >= '\u0400' && r <= '\u04ff':
			cyrillic++
		case (r >= '\u0391' && r <= '\u03a9') || (r >= '\u03ac' && r <= '\u03ce'):
			// 仅现代希腊字母成字:古文字/符号区(如 ϵ ͳ)虽在希腊块内却不构成现代希腊词,
			// 而它们恰是 GBK 短行巧合解读的实证落点(「系统」→ ϵͳ),计入会否决正确判定。
			greek++
		case r >= '\u0590' && r <= '\u08ff':
			other++
		}
		p = p[size:]
	}
	// 跨区混合(巧合特征)不否决;单一区段成串才是否决对象。
	if other > 0 || (cyrillic > 0 && greek > 0) {
		return false
	}
	return cyrillic >= 2 || greek >= 2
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
//
// 安全网：真 UTF-8 源在字符完整处不可能出现非法 UTF-8。首段判定存在理论盲区
// （隔离分布的 GBK 汉字整体巧合为合法 UTF-8 且 UTF-8 解读未落入稀有文字区），
// 一旦误判会把整路流锁死成乱码。此处发现完整位置上的非法 UTF-8 且按 GBK 重解
// 得到常见汉字时翻转为 GBK——把误锁损害从整路乱码收敛到翻转前的头几行。
// 单向翻转不回摆：GBK 分支本身能正确透传 ASCII，而真 UTF-8 源不会被误翻
// （随机二进制按 GBK 解出常见汉字区的概率极低）。
func (d *outputDecoder) emitUTF8(buf []byte) []byte {
	if len(d.suspect) > 0 {
		d.suspect = append(d.suspect, buf...)
		return d.resolveSuspect()
	}
	complete := completeUTF8Prefix(buf)
	if complete == 0 {
		d.carry = append(d.carry, buf...)
		return nil
	}
	if !utf8.Valid(buf[:complete]) {
		// 不在此处快速翻转:翻转裁决统一走 resolveSuspect 门禁(正向证据限触发行、
		// 替换符否决按整块),避免两处口径漂移——同批多行到达时,整块宽口径会把
		// 健康邻行错算成证据。门禁通过时同样在本写内完成翻转,时序无损。
		// 证据不足时不得逐块净化发射:裁切边界按 UTF-8 假定计算,可能落在 GBK 字符
		// 中间(如「失败」的末字),发射即销毁原始字节与累计证据,自愈再无可能——崩溃
		// 诊断恰是这种无换行短行。换行是两种编码共同的字符边界,缓存原始字节待边界
		// 处一次性裁决,证据随新块累计,凑齐即翻转。
		d.suspect = append(d.suspect, buf...)
		return d.resolveSuspect()
	}
	// 块级原子扫描:任何行带触发证据(非法 UTF-8、合法但带巧合签名、末尾不完整行
	// 已带候选信号)即将整块移交嫌疑裁决——不得在评估完所有行之前发射前面的行:
	// 翻转门禁作用在整块重解码内容上,提前发射会让门禁漏算已发射行的替换符,
	// 合法多语言同批输出因此被误翻成整路乱码。无触发则零拷贝直通,普通输出不受影响。
	if chunkHasFlipTrigger(buf[:complete]) {
		d.carry = d.carry[:0]
		d.suspect = append(d.suspect, buf...)
		return d.resolveSuspect()
	}
	d.carry = append(d.carry, buf[complete:]...)
	return buf[:complete]
}

// orphanCombiningCount 统计附着基字符不是字母的组合符个数(见 gbkCoincidenceSignature 的附着判定)。
func orphanCombiningCount(p []byte) int {
	// 与 gbkCoincidenceSignature 同理:ANSI 收尾字母会被误认为附着基字符,先条件剥离。
	if bytes.IndexByte(p, 0x1b) >= 0 {
		p = stripANSIEscapes(p)
	}
	count := 0
	var lastBase rune
	for len(p) > 0 {
		r, size := utf8.DecodeRune(p)
		if r == utf8.RuneError && size <= 1 {
			break
		}
		if r >= '\u0300' && r <= '\u036f' {
			if lastBase == 0 || !unicode.IsLetter(lastBase) {
				count++
			}
		} else {
			lastBase = r
		}
		p = p[size:]
	}
	return count
}

// chunkHasFlipTrigger 逐行扫描块内是否存在翻转触发证据,三种形态:
//  1. 行在完整前缀内含非法 UTF-8——误锁 GBK 流的典型证据;
//  2. 合法行带完整巧合签名(稀有文字跨区离散或成串裸组合符)——巧合合法 GBK 行的证据;
//  3. 末尾不完整行已出现孤立组合符——行被管道分块切碎时证据永远凑不齐,
//     单个孤立组合符在真实文字中不存在(合法分解重音必附着字母),足以作为候选留存信号。
//
// 扫描只决定「要不要裁决」,翻转与否由门禁单独判定;扫描成本是一趟字符迭代,无分配。
func chunkHasFlipTrigger(p []byte) bool {
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		complete := idx >= 0
		line := p
		if complete {
			line = p[:idx+1]
			p = p[idx+1:]
		} else {
			p = nil
		}
		probe := line
		if !complete {
			probe = line[:completeUTF8Prefix(line)]
		}
		if !utf8.Valid(probe) {
			return true
		}
		if gbkCoincidenceSignature(line) {
			return true
		}
		if !complete && orphanCombiningCount(line) >= 1 {
			return true
		}
	}
	return false
}

// suspectTriggeredGBEvidence 逐行扫描嫌疑缓存:报告是否存在带强触发证据的行,
// 以及这些行按 GB18030 宽容解码累计的常见汉字数。强触发证据只有两种——
// 完整前缀内含非法 UTF-8,或整行带完整巧合签名;末尾不完整行的孤立单组合符
// 只是「值得留存等行尾」的候选信号,不足以授权不可逆的整流翻转。
// positiveCJKEvidence 报告嫌疑缓存的 GB18030 正向汉字证据是否达标(>=2)。
// 逐行累计,但排除本身是连贯 UTF-8 中文的行:合法 UTF-8 中文行按 GBK 强解
// 常能错位凑出几个汉字(如「你好」解出浣犲ソ),把它们计入正向证据会让一个
// 碰巧配成合法 GBK 对的杂散字节借健康行翻过门禁——真 GBK 字节按 UTF-8 解读
// 几乎不可能落在常见汉字区(需连续多个三字节序列巧合对齐),排除无真实代价。
func positiveCJKEvidence(p []byte) bool {
	cjk := 0
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		line := p
		if idx >= 0 {
			line = p[:idx+1]
			p = p[idx+1:]
		} else {
			p = nil
		}
		if utf8.Valid(line) && hasCommonCJK(line) {
			continue
		}
		decoded, _ := decodeGBLenientCount(line)
		cjk += countCommonCJK(decoded)
		if cjk >= 2 {
			return true
		}
	}
	return false
}

func suspectHasStrongTrigger(p []byte) bool {
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		complete := idx >= 0
		line := p
		if complete {
			line = p[:idx+1]
			p = p[idx+1:]
		} else {
			p = nil
		}
		probe := line
		if !complete {
			probe = line[:completeUTF8Prefix(line)]
		}
		if !utf8.Valid(probe) || gbkCoincidenceSignature(line) {
			return true
		}
	}
	return false
}

// resolveSuspect 裁决嫌疑缓存:累计证据足够即翻转 GBK(整块原始字节按 GBK 重解,
// 连进入嫌疑态之前的合法前缀一并纠正);行尾证据仍不足按 UTF-8 净化放行本行——
// 与既往退化方向一致,剩余字节退出嫌疑态回到正常路径,下一行非法字节会重新进入裁决。
func (d *outputDecoder) resolveSuspect() []byte {
	// 逐行裁决:换行是两种编码共同的字符边界,也是翻转评估的证据单位——把下一行
	// 卷进评估会让真 UTF-8 中文(按 GBK 强解常能凑出汉字)误判翻转。每行只评估一次,
	// 避免逐行剥离重扫的平方开销。
	// 触发按行、门禁按整块:任何行带触发证据时,只有整块缓存按 GBK 重解达到门槛
	// 才翻转——替换符限额作用在全部将被重解码的内容上,合法 UTF-8 行错位产生的
	// 替换符会否决翻转,多语言同批的健康流不被破坏;真 GBK 误锁流整块解码干净,照翻。
	// 正向汉字证据只来自带强触发证据的行:健康邻行按 GBK 强解常能凑出汉字,
	// 若计入正向证据,一个坏字节就能借后续干净中文行把整流翻成乱码。
	// 孤立单组合符只是留存信号不作翻转授权:删除线等组合符附着在数字/符号上是
	// 合法排版,单标记授权翻转会把合法 UTF-8 文本误判;成串裸组合符(签名)才是
	// 真实文字不存在的形态。替换符否决保持整块——它作用在将被重解码的全部字节上。
	// 强触发是前提:没有任何行带非法 UTF-8 或完整巧合签名时,根本不存在
	// 「这可能是 GBK」的怀疑,不得翻转(孤立单组合符只是留存信号不作授权——
	// 删除线等组合符附着数字/符号是合法排版)。
	// 门禁按整块且替换符零容忍:换行在两种编码里都是硬字符边界,真 GBK 内容
	// 整块解码必然零替换符(末尾被管道切断的尾巴由流式探测宽限,不计入);
	// UTF-8 健康内容或混入了真坏字节的内容强解 GBK 必然错位出替换符——
	// 坏字节行因此无法借邻行汉字蒙混,而真 GBK 短行批(触发行只解出一个汉字、
	// 邻行巧合合法 UTF-8 不计触发)整块汉字照算,照样翻转恢复。
	// 风险不对称取舍:误翻会把健康流不可逆破坏,漏翻只是维持 master 原状,
	// 严格零替换符是有意向安全侧倾斜。
	if suspectHasStrongTrigger(d.suspect) && positiveCJKEvidence(d.suspect) {
		if _, errors := decodeGBLenientCount(d.suspect); errors == 0 {
			d.charset = charsetGB
			d.gbk = simplifiedchinese.GB18030.NewDecoder()
			d.reportDecision(charsetGB, true)
			suspect := d.suspect
			d.suspect = nil
			return d.decodeGB(suspect)
		}
	}
	var out []byte
	rest := d.suspect
	d.suspect = nil
	for len(rest) > 0 {
		idx := bytes.IndexByte(rest, '\n')
		complete := idx >= 0
		scope := rest
		if complete {
			scope = rest[:idx+1]
		}
		if !complete {
			// 行未齐的纯 ASCII 尾巴:两种编码的 ASCII 区间字节相同,放行永不出错,
			// 即便后续内容触发翻转,已放行的 ASCII 也不需要任何纠正——进程等待输入的
			// 交互提示正是此类,扣留它管理员永远看不到提示。含非 ASCII 的尾巴则相反:
			// 可能是证据未凑齐的 GBK 残片(如 Player 小按 UTF-8 读作 Player С 看似无辜),
			// 必须留存等行尾/EOF 裁决,提前放行会永久销毁跨读累计的恢复证据。
			if isASCII(rest) && len(rest) < suspectBufferLimit {
				// 放行前只把未闭合的 ANSI 转义残段留存进 carry(不发射,下块合并后
				// 自然参与分析与裁决,且无重复输出):残段先行发射会让下块脱离逃逸语境,
				// 内部字节被当成可见文字,恰好抑制或伪造巧合签名。
				// 末尾字母不留存:交互提示常以字母结尾(Y/N),扣留会让等待输入的
				// 管理员看到残缺提示——留存代价高于分块分解重音这一罕见误翻残留。
				hold := asciiTailHoldback(rest)
				out = append(out, rest[:len(rest)-hold]...)
				if hold > 0 {
					d.carry = append(d.carry, rest[len(rest)-hold:]...)
				}
				return out
			}
			// 行未齐但带候选证据:留缓存等下块。上限截断必须落在完整 UTF-8 字符边界,
			// 否则截断点把字符切成两半,下块送来剩余字节也无法还原。
			if len(rest) >= suspectBufferLimit {
				cut := completeUTF8Prefix(rest)
				out = append(out, bytes.ToValidUTF8(rest[:cut], []byte("\uFFFD"))...)
				rest = rest[cut:]
			}
			d.suspect = append(d.suspect, rest...)
			return out
		}
		out = append(out, bytes.ToValidUTF8(scope, []byte("\uFFFD"))...)
		rest = rest[idx+1:]
	}
	return out
}

// asciiTailHoldback 报告纯 ASCII 尾巴末尾应留存(不随提示立即发射)的字节数:
// 仅末尾未闭合 ANSI 转义残段的整体;完整闭合的转义序列尾巴不在此列——
// 把闭合序列的终止字母拆走反而会让下块把它当可见字母,抑制签名判定。
func asciiTailHoldback(p []byte) int {
	n := len(p)
	if n == 0 {
		return 0
	}
	if esc := bytes.LastIndexByte(p, 0x1b); esc >= 0 {
		// 转义未闭合判据:ESC 之后仅出现 CSI 参数字节('['、';'、数字),
		// 覆盖颜色序列这一对签名分析最关键的逃逸形态;终止字母一出现即视为闭合。
		partial := true
		for _, b := range p[esc+1:] {
			if b != '[' && b != ';' && (b < '0' || b > '9') {
				partial = false
				break
			}
		}
		if partial {
			return n - esc
		}
	}
	return 0
}

// decodeGBLenientCount 按 GB18030 探测解码,返回剔除替换符后的文本与结构错误数。
// 错误计数是翻转门的反向证据:真 GBK 文本解码结构必然完好,
// 而 UTF-8 三字节中文或随机二进制强解 GBK 必然错位出大量非法帧——
// 只数汉字不数错误会把「碰巧解出几个汉字的 UTF-8 文本」误判为 GBK。
func decodeGBLenientCount(p []byte) ([]byte, int) {
	// 换行在 GB18030 与 UTF-8 里都是硬字符边界(0x0A 不出现在任何多字节序列的
	// 非首位置):换行终止的内容不存在「还没来齐」——序列若在换行前 dangling 就是
	// 真非法,必须按端到端语义计错误;仅末尾无换行的尾巴享受流式宽限。
	// 错误计数用结构扫描而非 transform 输出的替换符计数:GB18030 能显式编码
	// U+FFFD(84 31 A4 37),输出里的替换符无法区分「合法编码的替换符」与
	// 「非法字节的替代」,会把完好的一批误判拒绝;结构扫描只问帧能不能走通,
	// 合法编码的替换符是合法帧不计错误。
	var head, tail []byte
	if idx := bytes.LastIndexByte(p, '\n'); idx >= 0 {
		head, tail = p[:idx+1], p[idx+1:]
	} else {
		tail = p
	}
	errors := gb18030ErrorCount(head, true) + gb18030ErrorCount(tail, false)
	out := decodeGBStream(p)
	return bytes.ReplaceAll(out, []byte("\uFFFD"), nil), errors
}

// gb18030ErrorCount 按 GB18030 帧结构扫描输入,报告非法序列数量。
// 帧形态:单字节 0x00-0x80;双字节 lead 0x81-0xFE + trail 0x40-0xFE(不含 0x7F);
// 四字节 lead + 0x30-0x39 + lead + 0x30-0x39。strictTail 为假时末尾不完整帧
// (可能被管道读切断)宽限不计;非法字节按错一处、前进一字节重新对齐。
func gb18030ErrorCount(p []byte, strictTail bool) int {
	// 结构合法不等于可映射:字节范围合法的帧里存在解码器无法映射的字节对
	// (四字节区尤其多),transform 会为它们产出替换符而纯范围校验漏计——
	// 合法多语言文本(希伯来/阿拉伯/emoji)强解出的帧大量落在这种区间,
	// 漏计会把本应在门禁否决的误翻放行。逐帧过一遍真实解码:
	// 解出替换符时,只有帧本身恰是 U+FFFD 的合法编码(84 31 A4 37)才豁免——
	// 显式编码的替换符是合法内容不是错误;其余替换符即不可映射/非法证据。
	errors := 0
	i := 0
	for i < len(p) {
		frameLen, incomplete := gb18030FrameLen(p[i:])
		if incomplete {
			if strictTail {
				errors++
			}
			break
		}
		if frameLen == 0 {
			errors++
			i++
			continue
		}
		frame := p[i : i+frameLen]
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), frame)
		if err == nil && bytes.Equal(out, []byte("\uFFFD")) && !bytes.Equal(frame, []byte{0x84, 0x31, 0xa4, 0x37}) {
			// 不可映射帧一律计错,不做用户自定义区豁免:UDC 区字节与 UTF-8 内容
			// 错位产生的帧在字节层面不可区分(实证:emoji 🫡 的尾字节恰好命中
			// 0xAAA1-0xAFFE 豁免区),任何豁免都会打开合法多语言内容被误翻的缺口——
			// 误翻不可逆破坏健康流,UDC 行不恢复只是与无自愈机制相同的良性退化,
			// 按风险不对称原则保否决。
			errors++
		}
		i += frameLen
	}
	return errors
}

// gb18030FrameLen 报告 p 开头一个 GB18030 帧的长度;0 表示非法起始,
// incomplete 为真表示输入末尾是不完整帧(可能被管道切断,本身不是非法证据)。
// 帧形态:单字节 0x00-0x80;双字节 lead 0x81-0xFE + trail 0x40-0xFE(不含 0x7F);
// 四字节 lead + 0x30-0x39 + lead + 0x30-0x39。
func gb18030FrameLen(p []byte) (int, bool) {
	b := p[0]
	if b <= 0x80 {
		return 1, false
	}
	if b == 0xff {
		return 0, false
	}
	if len(p) < 2 {
		return 0, true
	}
	b2 := p[1]
	if b2 >= 0x30 && b2 <= 0x39 {
		// 四字节帧:第三字节 lead 0x81-0xFE、第四字节 0x30-0x39。
		if len(p) >= 3 && (p[2] < 0x81 || p[2] > 0xfe) {
			return 0, false
		}
		if len(p) >= 4 && (p[3] < 0x30 || p[3] > 0x39) {
			return 0, false
		}
		if len(p) < 4 {
			return 0, true
		}
		return 4, false
	}
	if b2 >= 0x40 && b2 != 0x7f && b2 <= 0xfe {
		return 2, false
	}
	return 0, false
}

// decodeGBStream 按 GB18030 流式(atEOF=false)解码,末尾不完整帧宽限不产出替换符。
// 仅用于取得解码文本;错误计数由结构扫描独立完成。
func decodeGBStream(p []byte) []byte {
	if len(p) == 0 {
		return nil
	}
	dec := simplifiedchinese.GB18030.NewDecoder()
	var out []byte
	tmp := make([]byte, len(p)*2+16)
	src := p
	for len(src) > 0 {
		nDst, nSrc, err := dec.Transform(tmp, src, false)
		out = append(out, tmp[:nDst]...)
		src = src[nSrc:]
		if err == nil {
			break
		}
		if err == transform.ErrShortDst {
			tmp = make([]byte, len(tmp)*2)
			continue
		}
		break
	}
	return out
}

// countCommonCJK 统计 UTF-8 字节串里常见汉字(CJK 基本区)的个数。
func countCommonCJK(p []byte) int {
	count := 0
	for len(p) > 0 {
		r, size := utf8.DecodeRune(p)
		if r == utf8.RuneError && size <= 1 {
			break
		}
		if r >= '\u4e00' && r <= '\u9fff' {
			count++
		}
		p = p[size:]
	}
	return count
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
