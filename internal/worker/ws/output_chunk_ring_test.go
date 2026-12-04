package ws

import (
	"testing"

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
