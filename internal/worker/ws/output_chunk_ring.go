package ws

import (
	"strings"
	"sync"
	"unicode/utf8"
)

// outputChunkRing 按 stdout/stderr 分块留存终端回放历史。
// 字节环形缓冲会抹掉流身份，重绘后的跨流半行与 stderr 级别在重连回放时再次丢失。
type outputChunkRing struct {
	mu     sync.RWMutex
	chunks []RedrawChunk
	head   int
	bytes  int
	cap    int
}

func newOutputChunkRing(capBytes int) *outputChunkRing {
	return &outputChunkRing{cap: capBytes}
}

func (r *outputChunkRing) Write(stream, data string) {
	if data == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.head >= 64 {
		active := copy(r.chunks, r.chunks[r.head:])
		for i := active; i < len(r.chunks); i++ {
			r.chunks[i] = RedrawChunk{}
		}
		r.chunks = r.chunks[:active]
		r.head = 0
	}
	// 超大新块不提前裁剪：先按全量计入窗口，再由统一淘汰逻辑裁掉越窗前缀。
	// 若先在字符边界多裁掉几字节又用旧输出填满窗口，回放会把本不相邻的文本拼起来。
	r.chunks = append(r.chunks, RedrawChunk{Stream: stream, Data: data})
	r.bytes += len(data)
	for overflow := r.bytes - r.cap; overflow > 0 && r.head < len(r.chunks); {
		first := len(r.chunks[r.head].Data)
		if first <= overflow {
			r.bytes -= first
			// 显式清空再前移起点：切片缩头不会释放底层数组里已淘汰字符串的引用，
			// 输出高峰后的空闲实例会把旧日志一直挂在 Worker 内存里。
			r.chunks[r.head] = RedrawChunk{}
			r.head++
			overflow -= first
			continue
		}
		// 最旧分块只有前缀越窗：剪掉该前缀即可。整块丢弃会把仍在 64KiB
		// 尾窗内的崩溃诊断一并抹掉，崩溃快照无法再从别处补回。裁剪点还必须在
		// UTF-8 字符边界，半截字符会让 protobuf 拒绝编码整段崩溃快照。
		trimmed := trimUTF8Prefix(r.chunks[r.head].Data, overflow)
		r.bytes -= len(r.chunks[r.head].Data) - len(trimmed)
		if trimmed == "" {
			r.chunks[r.head] = RedrawChunk{}
			r.head++
		} else {
			// 子串会钉住原始超大写入的整块底层内存；克隆尾窗后才能让丢弃前缀真正释放。
			r.chunks[r.head].Data = strings.Clone(trimmed)
		}
		overflow = 0
	}
	if r.head == len(r.chunks) {
		r.chunks = r.chunks[:0]
		r.head = 0
	}
}

func (r *outputChunkRing) WriteChunks(chunks []RedrawChunk) {
	for _, chunk := range chunks {
		r.Write(chunk.Stream, chunk.Data)
	}
}

func (r *outputChunkRing) ReadAll() []RedrawChunk {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RedrawChunk, len(r.chunks)-r.head)
	copy(out, r.chunks[r.head:])
	return out
}

func (r *outputChunkRing) Text() string {
	chunks := r.ReadAll()
	n := 0
	for _, chunk := range chunks {
		n += len(chunk.Data)
	}
	buf := make([]byte, 0, n)
	for _, chunk := range chunks {
		buf = append(buf, chunk.Data...)
	}
	return string(buf)
}

func (r *outputChunkRing) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chunks = nil
	r.head = 0
	r.bytes = 0
}

// trimUTF8Prefix 删除至多 n 字节前缀，并把裁剪点推进到下一个完整 UTF-8 字符。
func trimUTF8Prefix(data string, n int) string {
	if n >= len(data) {
		return ""
	}
	for n < len(data) && !utf8.RuneStart(data[n]) {
		n++
	}
	return data[n:]
}
