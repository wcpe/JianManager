package process

import (
	"bytes"
)

// rawOutputRingCap 是单实例原始输出留存的字节上限（跨 stdout/stderr 合并计）。
// 与终端环形缓冲（64KiB 解码后文本）同量级放大到 256KiB：重解要覆盖足够上下文，
// 内存代价按 100+ 实例同节点估算约数十 MiB 上限，可接受。
const rawOutputRingCap = 256 * 1024

// rawFrame 是一帧未解码的原始输出，带流标签保序留存。
type rawFrame struct {
	stream string
	data   []byte
}

// rawOutputRing 按到达顺序跨流留存原始输出帧，超 cap 丢最旧。
// 非并发安全：访问一律在 Manager.outputDecodersMu 保护下。
type rawOutputRing struct {
	frames []rawFrame
	bytes  int
}

func (r *rawOutputRing) append(stream string, data []byte) {
	cp := make([]byte, len(data))
	copy(cp, data)
	r.frames = append(r.frames, rawFrame{stream: stream, data: cp})
	r.bytes += len(cp)
	for r.bytes > rawOutputRingCap && len(r.frames) > 0 {
		r.bytes -= len(r.frames[0].data)
		r.frames = r.frames[1:]
	}
}

// RedecodeOutput 以指定编码重解实例当前留存的原始输出，并把存活解码器钉到该编码。
//
// 这是人在回路的终极裁决：机器猜编码存在理论不可判定区，人一眼能看懂乱码。
// 返回重解后的文本（按帧到达顺序交织），供终端整屏重绘；实例无留存输出时 ok=false。
//
// 副作用：存活的流解码器立即翻转为钉死模式（后续输出按同一编码解码），
// 并按类型记忆键写入持久记忆——人工确认是最强类型信号，同类型实例跟着受益。
// 运行期动作不落实例配置：要持久化请走实例配置（显式配置在下一纪元仍覆盖此处翻转）。
func (m *Manager) RedecodeOutput(instanceID, charset string) (text string, ok bool) {
	if m == nil {
		return "", false
	}
	if charset != "utf8" && charset != "gbk" {
		return "", false
	}
	gb := charset == "gbk"

	m.outputDecodersMu.Lock()
	ring := m.rawRings[instanceID]
	if ring == nil || len(ring.frames) == 0 {
		m.outputDecodersMu.Unlock()
		return "", false
	}
	frames := make([]rawFrame, len(ring.frames))
	copy(frames, ring.frames)

	// 翻转存活解码器为钉死模式：human 指令立即生效，不等纪元。
	prefix := instanceID + "\x00"
	for key, dec := range m.outputDecoders {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			_ = dec
			m.outputDecoders[key] = newOutputDecoderPinned(gb)
		}
	}

	// 尚未首次输出的流（典型：stderr 尚无输出）此时没有存活解码器可翻，
	// 它们的首个解码器走 newOutputDecoderForInstance 读生效快照——快照不改，
	// 显式配错编码的实例会在另一条流首次输出时继续乱码。
	// 把本纪元生效快照同步为人工裁决：新流与已翻流一致（下一纪元仍回到实例配置）。
	spec := m.activeEncodingSpecs[instanceID]
	if spec.instanceType == "" {
		spec = m.encodingSpecs[instanceID]
	}
	if m.activeEncodingSpecs == nil {
		m.activeEncodingSpecs = make(map[string]instanceEncodingSpec)
	}
	spec.encoding = charset
	m.activeEncodingSpecs[instanceID] = spec

	// 人工确认是最强类型信号：写记忆让同类型实例首行即对。
	mem := m.encodingMemory
	m.outputDecodersMu.Unlock()

	if mem != nil {
		if key := encodingMemoryKey(spec.instanceType, spec.processType, spec.startCommand); key != "" {
			mem.store(key, charset)
		}
	}

	// 按帧序重解：每流一个钉死解码器保持字符边界，输出按到达顺序交织。
	decs := map[string]*outputDecoder{}
	var out bytes.Buffer
	for _, f := range frames {
		dec, exists := decs[f.stream]
		if !exists {
			dec = newOutputDecoderPinned(gb)
			decs[f.stream] = dec
		}
		out.Write(dec.Write(f.data))
	}
	for _, dec := range decs {
		out.Write(dec.Flush())
	}
	return out.String(), true
}

// clearRawOutput 清空实例原始输出留存（新运行纪元调用）。
// 调用方须持有 outputDecodersMu。
func (m *Manager) clearRawOutputLocked(instanceID string) {
	if m.rawRings != nil {
		delete(m.rawRings, instanceID)
	}
}

// captureRawLocked 留存一帧原始输出。调用方须持有 outputDecodersMu。
func (m *Manager) captureRawLocked(instanceID, stream string, data []byte) {
	if m.rawRings == nil {
		m.rawRings = make(map[string]*rawOutputRing)
	}
	ring := m.rawRings[instanceID]
	if ring == nil {
		ring = &rawOutputRing{}
		m.rawRings[instanceID] = ring
	}
	ring.append(stream, data)
}
