package ws

import "sync"

// outputChunkRing 按 stdout/stderr 分块留存终端回放历史。
// 字节环形缓冲会抹掉流身份，重绘后的跨流半行与 stderr 级别在重连回放时再次丢失。
type outputChunkRing struct {
	mu     sync.RWMutex
	chunks []RedrawChunk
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
	if len(data) > r.cap {
		data = data[len(data)-r.cap:]
	}
	r.chunks = append(r.chunks, RedrawChunk{Stream: stream, Data: data})
	r.bytes += len(data)
	for r.bytes > r.cap && len(r.chunks) > 0 {
		r.bytes -= len(r.chunks[0].Data)
		r.chunks = r.chunks[1:]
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
	out := make([]RedrawChunk, len(r.chunks))
	copy(out, r.chunks)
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
	r.bytes = 0
}
