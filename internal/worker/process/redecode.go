package process

// rawOutputRingCap 是单实例原始输出留存的字节上限（跨 stdout/stderr 合并计）。
// 与终端环形缓冲（64KiB 解码后文本）同量级放大到 256KiB：重解要覆盖足够上下文，
// 内存代价按 100+ 实例同节点估算约数十 MiB 上限，可接受。
const rawOutputRingCap = 256 * 1024

// rawFrame 是一帧未解码的原始输出，带流标签保序留存。
type rawFrame struct {
	stream string
	data   []byte
	// leadingCR 表示被淘汰上一帧以 CR 结尾、本帧以 LF 开头，重放时须在帧首补回 CR。
	// 只作边界元数据不改动 data：窗口账本始终按原始帧长记账，不会因补偿字节漂移。
	leadingCR bool
}

// RedecodeChunk 是一段重解后的输出，保留原始 stdout/stderr 身份。
// 前端按分块顺序走普通行缓冲路径，跨流半行不会被拼成一行。
type RedecodeChunk struct {
	Stream string
	Data   string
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
		dropped := r.frames[0]
		r.bytes -= len(dropped.data)
		r.frames = r.frames[1:]
		// 管道分包可能把 CRLF 拆在两帧。若 CR 所在帧被挤出而 LF 帧留下，
		// 重绘会把裸 LF 当成额外空行并多删一行旧日志；把 CR 补回留存帧，
		// 代价最多一个字节，换行边界与重绘行数保持真实。
		if len(r.frames) > 0 && len(dropped.data) > 0 && len(r.frames[0].data) > 0 &&
			dropped.stream == r.frames[0].stream && dropped.data[len(dropped.data)-1] == 13 && r.frames[0].data[0] == 10 {
			r.frames[0].leadingCR = true
		}
	}
}

// RedecodeOutput 以指定编码重解实例当前留存的原始输出，并把存活解码器钉到该编码。
//
// 这是人在回路的终极裁决：机器猜编码存在理论不可判定区，人一眼能看懂乱码。
// 返回按帧到达顺序交织且保留流身份的重绘分块；实例无留存输出时 ok=false。
//
// 副作用：存活的流解码器立即翻转为钉死模式（后续输出按同一编码解码），
// 但不写节点级类型记忆——终端授权按实例收口，不能扩散到操作者无权访问的实例。
// 运行期动作不落实例配置：要持久化请走实例配置（显式配置在下一纪元仍覆盖此处翻转）。
func (m *Manager) RedecodeOutput(instanceID, charset string) (chunks []RedecodeChunk, ok bool) {
	if m == nil {
		return nil, false
	}
	if charset != "utf8" && charset != "gbk" {
		return nil, false
	}
	gb := charset == "gbk"

	m.outputDecodersMu.Lock()
	ring := m.rawRings[instanceID]
	if ring == nil || len(ring.frames) == 0 {
		m.outputDecodersMu.Unlock()
		return nil, false
	}

	// 在同一锁内用原始帧同时构造两套钉死解码器：一套生成重绘分块，一套接管后续输出。
	// 必须重放原始帧而不是新建空解码器：重解可能恰好落在多字节字符中间，空解码器
	// 会把后续半个字当成孤立字节；重放后的解码器则保留完整 carry/转换器状态。
	// 锁内重放也让帧快照与解码器接管处在同一输出边界——后续 decodeOutput 先阻塞在
	// 原始帧捕获上，解锁后自然进入新解码器。留存上限 256KiB，罕见人工操作的毫秒级
	// 停顿可接受。
	replayDecs := map[string]*outputDecoder{}
	liveDecs := map[string]*outputDecoder{}
	streamOrder := make([]string, 0, 2)
	for _, f := range ring.frames {
		data := f.data
		if f.leadingCR {
			data = append([]byte{13}, f.data...)
		}
		replayDec, exists := replayDecs[f.stream]
		if !exists {
			replayDec = newOutputDecoderPinned(gb)
			replayDecs[f.stream] = replayDec
			liveDecs[f.stream] = newOutputDecoderPinned(gb)
			streamOrder = append(streamOrder, f.stream)
		}
		if decoded := replayDec.Write(data); len(decoded) > 0 {
			chunks = append(chunks, RedecodeChunk{Stream: f.stream, Data: string(decoded)})
		}
		_ = liveDecs[f.stream].Write(data)
	}

	// 接管存活解码器。流已 EOF 的解码器通常已自清，不在 map 中；没有后续输出的
	// 流无需接管。decodeOutput 与替换 decoder 的并发间隙已在既有设计评审中按
	// 毫秒级显示竞态接受，本处保证的是接管状态本身不丢字符边界。
	prefix := instanceID + "\x00"
	streamLive := map[string]bool{}
	for key := range m.outputDecoders {
		if len(key) < len(prefix) || key[:len(prefix)] != prefix {
			continue
		}
		stream := key[len(prefix):]
		streamLive[stream] = true
		if dec, exists := liveDecs[stream]; exists {
			m.outputDecoders[key] = dec
		} else {
			// 该流的原始帧可能已被 256KiB 留存窗口挤掉，无法重建字符边界；
			// 仍必须把后续输出钉到人工裁决编码，不能留在旧判定结果上。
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

	// 不写节点级类型记忆：终端令牌只授权当前实例，人工重解若扩散到同键实例，
	// 就越过该令牌边界改写了操作者无权访问的控制台。类型记忆只保留输出 EOF
	// 自然判定的信号；人工裁决的作用域止于本实例本纪元。
	m.outputDecodersMu.Unlock()

	// 只有已结束（EOF 自清后无存活解码器）的流才在重绘里 Flush：存活流的末尾
	// 可能只是写边界切开的多字节字符，剩余字节随后会经接管解码器补发；提前 Flush
	// 会先画一个替换符、后再补完整字符，造成重复与假损坏。
	for _, stream := range streamOrder {
		if streamLive[stream] {
			continue
		}
		if data := replayDecs[stream].Flush(); len(data) > 0 {
			chunks = append(chunks, RedecodeChunk{Stream: stream, Data: string(data)})
		}
	}
	return chunks, true
}

// RedecodeOutputAndPublish 在实例输出发布锁内完成重解快照与重绘发布。
// publish 回调必须把 chunks 写入终端后再返回；这样已解码未发布的输出不可能
// 在重绘后重复插队，后续新输出也必然排在重绘之后。
func (m *Manager) RedecodeOutputAndPublish(instanceID, charset string, publish func([]RedecodeChunk)) bool {
	if m == nil {
		return false
	}
	release := m.acquireOutputPublicationLock(instanceID)
	defer release()
	chunks, ok := m.RedecodeOutput(instanceID, charset)
	if !ok {
		return false
	}
	publish(chunks)
	return true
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
