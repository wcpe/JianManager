package ws

import (
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

// TestOutputChunkRingTrimsOnlyOverflow 回归（review）：环形上限溢出时只裁掉
// 溢出的前缀，不能整块丢弃仍处在 64KiB 尾窗内的崩溃证据。
func TestOutputChunkRingTrimsOnlyOverflow(t *testing.T) {
	ring := newOutputChunkRing(10)
	ring.Write("stdout", "12345678")
	ring.Write("stdout", "abcdefg")

	chunks := ring.ReadAll()
	if len(chunks) == 0 {
		t.Fatal("溢出后应仍有分块")
	}
	assert.Equal(t, "678", chunks[0].Data)
	assert.Equal(t, "678abcdefg", ring.Text())
	assert.Equal(t, "stdout", chunks[0].Stream)
}

// TestOutputChunkRingTrimKeepsUTF8Boundary 回归（review）：字节窗口裁剪只能落在
// UTF-8 字符边界，崩溃快照经不起半截字符导致 protobuf 编码失败。
func TestOutputChunkRingTrimKeepsUTF8Boundary(t *testing.T) {
	ring := newOutputChunkRing(10)
	ring.Write("stdout", "中abcdefg")
	ring.Write("stdout", "1")

	for _, chunk := range ring.ReadAll() {
		if !utf8.ValidString(chunk.Data) {
			t.Fatalf("裁剪后的分块不是合法 UTF-8: %q", chunk.Data)
		}
	}
	if !utf8.ValidString(ring.Text()) {
		t.Fatalf("展平崩溃尾部不是合法 UTF-8: %q", ring.Text())
	}
}

// TestOutputChunkRingCompactsEvictedSlots 回归（review）：持续输出时淘汰槽位
// 必须定期压实复用；只前移切片起点会让底层数组随日志量无上限增长。
func TestOutputChunkRingCompactsEvictedSlots(t *testing.T) {
	ring := newOutputChunkRing(4)
	for i := 0; i < 200; i++ {
		ring.Write("stdout", "ab")
	}
	if got := len(ring.chunks); got >= 64+2 {
		t.Fatalf("淘汰槽位未压实复用，chunks 长度: %d", got)
	}
	full := ring.chunks[:cap(ring.chunks)]
	for i := len(ring.chunks); i < len(full); i++ {
		if full[i].Data != "" {
			t.Fatalf("压实尾部仍引用旧日志 slot=%d len=%d", i, len(full[i].Data))
		}
	}
	if len(ring.Text()) > 4 {
		t.Fatalf("字节窗口超过容量: %d", len(ring.Text()))
	}
}

// TestOutputChunkRingOversizedWriteKeepsContiguousSuffix 回归（review）：超大写入
// 在 UTF-8 边界多裁掉的字节也是已丢弃历史，不能用更旧输出回填窗口。
func TestOutputChunkRingOversizedWriteKeepsContiguousSuffix(t *testing.T) {
	ring := newOutputChunkRing(10)
	ring.Write("stdout", "old-")
	ring.Write("stdout", "中abcdefghi")

	assert.Equal(t, "abcdefghi", ring.Text())
}
