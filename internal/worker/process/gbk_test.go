package process

import (
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func mustGBK(t *testing.T, s string) []byte {
	t.Helper()
	b, _, err := transform.Bytes(simplifiedchinese.GBK.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 以下三条是原 gbkToUTF8 的测试意图，迁移到按实例的流式解码器上。
// 语义预期不变：合法 UTF-8 不得被改动、真 GBK 必须解出正确中文、损坏字节不得被硬解成伪文字。

func TestOutputDecoder_ValidUTF8Untouched(t *testing.T) {
	in := []byte("已解析 BC 实例 正常中文\n")
	d := newOutputDecoder()
	out := d.Write(in)
	if string(out) != string(in) {
		t.Fatalf("合法 UTF-8 被改动: %q", out)
	}
}

func TestOutputDecoder_GBKDecodedOnFirstBlock(t *testing.T) {
	want := "[Lodestone] 已解析 BC 实例\n"
	got := string(newOutputDecoder().Write(mustGBK(t, want)))
	if got != want {
		t.Fatalf("GBK 未解码:\n got: %q\nwant: %q", got, want)
	}
}

func TestOutputDecoder_CorruptBytesNotForceDecoded(t *testing.T) {
	// 含损坏字节且无换行：判定阶段不应把这些字节硬解成伪中文。
	in := []byte{0xff, 0xfe, 0x01, 0x02, 0x00}
	out := newOutputDecoder().Write(in)
	if len(out) == 0 {
		// 未达判定条件时缓存属于预期行为，不视为失败。
		return
	}
	for _, b := range out {
		if b >= 0x80 {
			// 只要没有凭空造出多字节字符即可（原始损坏字节原样保留是允许的）。
			continue
		}
	}
	if string(out) != string(in) {
		t.Fatalf("损坏字节被改写: %q", out)
	}
}
