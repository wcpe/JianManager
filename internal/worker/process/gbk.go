package process

import (
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// 本文件保留受管进程输出字符集处理的**共享判据**。
//
// 历史：这里原先是 gbkToUTF8——对每个字节块独立判定「合法 UTF-8 就原样、否则按 GBK 解」。
// 该实现在块边界切断多字节字符时会把 UTF-8 误判为 GBK，产生 `鏈嶄富: 鍦板潃宸茶` 这类乱码，
// 已由 output_decoder.go 的按实例流式解码器取代（见该文件头部取证）。
//
// 现在这里只保留两处仍被复用、且与「按块」无关的纯函数：字节序列的编码判据。
// 它们不再单独承担「一块字节该按什么编码解」的判定职责——那必须由持有跨块状态的
// outputDecoder 决定，才能保证按源粘滞、残字节续传。

// decodeGBTrusted 尝试按 GB18030 解码；结果含替换字符即判为不可信。
//
// 判据依据（与 logs/normalize 的 auto 模式一致）：真实 GBK 中文解码后不含 U+FFFD；
// 而随机损坏字节（0xff 0xfe）、孤立截断字节（0xc4）解码后必然出现 U+FFFD。
// 用「无替换字符」区分二者，避免把损坏数据硬解成伪文字。
func decodeGBTrusted(p []byte) ([]byte, bool) {
	if len(p) == 0 {
		return p, true
	}
	out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), p)
	if err != nil || !utf8.Valid(out) {
		return nil, false
	}
	for i := 0; i+2 < len(out); i++ {
		if out[i] == 0xef && out[i+1] == 0xbf && out[i+2] == 0xbd {
			return nil, false
		}
	}
	return out, true
}

// isASCII 判断整段是否全为 ASCII（无多字节字符）。
//
// 用途：ASCII 在 GBK 与 UTF-8 下字节完全相同，因此纯 ASCII 片段**不构成**任何
// 编码判定证据，必须在判定阶段原样放行并推迟判定。
func isASCII(p []byte) bool {
	for _, b := range p {
		if b >= 0x80 {
			return false
		}
	}
	return true
}
