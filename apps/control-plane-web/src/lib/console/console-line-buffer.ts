import { createLogLineParser, type LogLine, type LogStream } from './console-log-line'

/** 
 * 控制台行环形缓冲（spec §2.1）。
 *
 * 取代 xterm 内部 buffer 成为「常驻缓冲」的载体：会话保活语义不变——
 * 缓冲挂在 {@link import('./terminal-session-manager').TerminalSessionManager} 的会话上，
 * 渲染层卸载只解绑订阅，缓冲与 WS 都不动。
 */

/** 缓冲上限（spec §2.1）。超出丢最旧，更早历史由从数据库游标分页取回。 */
export const CONSOLE_BUFFER_LIMIT = 5000

/** 按 `\r\n` / `\n` / 裸 `\r` 断行。裸 `\r` 断成多行而非原地覆盖。 */
const LINE_BREAK = /\r\n|\n|\r/

export class ConsoleLineBuffer {
  private lines: LogLine[] = []
  private readonly parser = createLogLineParser()
  private nextSeq = 0
  private droppedLines = 0
  /** 会话创建时刻；未发生溢出时它就是历史回溯的接缝。`clear()` 不重置它。 */
  readonly startedAt = new Date()
  /** 每个已落定行的浏览器接收时刻，与 lines 始终同下标。仅用于历史回溯接缝，不参与展示。 */
  private receivedAt: number[] = []
  /** 尚未收到换行的尾段（WS 分包会把一行切两半）。 */
  private pendingText = ''
  /** 当前未终止尾段是否曾被命令/系统行落定成可见进程行。 */
  private trailingFragmentCommitted = false
  private pendingStream: LogStream = 'stdout'
  /** 
   * 快照缓存。`useSyncExternalStore` 要求 getSnapshot 在无变更时返回同一引用，
   * 否则会判定「快照未缓存」并陷入重渲染循环。
   */
  private snapshotCache: readonly LogLine[] | null = null

  /** 追加一段 stdout/stderr 原始文本，按行落定；未终止的尾段留待下次拼接。 */
  appendChunk(text: string, stream: LogStream): void {
    if (!text) return
    // 流切换时先把尾段落定：stdout 的半行与 stderr 的半行拼成一行会造出不存在的日志。
    if (this.pendingText && this.pendingStream !== stream) {
      this.flushPending()
      this.trailingFragmentCommitted = false
    }
    this.pendingStream = stream

    const combined = this.pendingText + text
    // 末尾孤零零的 CR 还不能落定：下一帧可能补 LF 组成同一个 CRLF。
    // 先把它留在尾段里，避免实时分包把一行切成额外空行。
    const danglingCR = combined.endsWith(String.fromCharCode(13))
    const parseTarget = danglingCR ? combined.slice(0, -1) : combined
    const parts = parseTarget.split(LINE_BREAK)
    this.pendingText = (parts.pop() ?? '') + (danglingCR ? String.fromCharCode(13) : '')
    if (parts.length > 0) this.trailingFragmentCommitted = false
    for (const part of parts) this.commit(this.parser.parse(part, { seq: this.nextSeq, stream }))
    this.invalidate()
  }

  /** 命令本地回显（spec §2.2：不等服务端，提交即入输出区）。 */
  appendCommand(line: string): LogLine {
    return this.appendSynthetic(line, 'command')
  }

  /** 系统提示行（连接断开 / 状态诊断等）。 */
  appendSystem(text: string): LogLine {
    return this.appendSynthetic(text, 'system')
  }

  /** 
   * 当前全部行（含未落定的尾段预览）。
   *
   * 尾段用 `preview` 而非 `parse`：它稍后还会以同一个 `seq` 真正落定，
   * 提前推进解析器状态会让紧随其后的堆栈帧挂错异常头。
   */
  snapshot(): readonly LogLine[] {
    if (this.snapshotCache) return this.snapshotCache
    const out = this.pendingText
      ? [...this.lines, this.parser.preview(this.pendingTextForParse(), { seq: this.nextSeq, stream: this.pendingStream })]
      : this.lines.slice()
    this.snapshotCache = out
    return out
  }

  /** 因超出上限被丢弃的行数（>0 时输出区顶部挂「更早日志需回溯」锚点）。 */
  get droppedCount(): number {
    return this.droppedLines
  }

  /** 已分配的 seq 总数（= 历史上出现过的行数，含已丢弃）。 */
  get totalSeq(): number {
    return this.nextSeq
  }

  /** 
   * 历史回溯接缝。
   *
   * 未溢出时，内存缓冲覆盖整个会话，数据库只需取会话开始前的行；溢出后，`startedAt` 到
   * 当前首行之间正是被环形缓冲挤掉的日志。此时必须把接缝推进到**最早保留行的接收时刻**，
   * 否则向上滚会直接跨过这一段空洞。收到时刻和 DB 写入时刻可能相差极短，展示层会在边界
   * 以连续原文重叠去重（见 mergeHistoryAndLive），宁可保守保留一行也不漏整段。
   */
  get historyAnchorAt(): Date {
    const firstReceivedAt = this.receivedAt[0]
    // 未溢出（缓冲覆盖整个会话）或尚无接收时刻 → 用会话起点；后者等价于原 `length === 0` 判据。
    if (this.droppedLines === 0 || firstReceivedAt === undefined) return this.startedAt
    return new Date(firstReceivedAt)
  }

  /** 
   * 用编码重绘内容替换尾部进程输出，保留覆盖范围之前的旧行与浏览器合成行。
   * coveredLines 是重绘覆盖的完整进程行数；换行字节在 UTF-8/GBK 中一致，
   * 所以重解只改字符内容、不改覆盖范围内有多少条完整行。
   */
  replaceDecodedTail(runs: Array<{ stream: LogStream; data: string }>): void {
    const probe = new ConsoleLineBuffer()
    for (const run of runs) probe.appendChunk(run.data, run.stream)
    const isProcessLine = (line: LogLine) => line.kind === 'log' || line.kind === 'stack-frame' || line.kind === 'stack-cause'
    const trailingPartialCommitted = probe.pendingText !== '' && this.trailingFragmentCommitted
    const coveredLines = probe.lines.length + (trailingPartialCommitted ? 1 : 0)
    const totalProcessLines = this.lines.filter(isProcessLine).length
    const preserveProcessLines = Math.max(0, totalProcessLines - coveredLines)
    const keptLines: LogLine[] = []
    const keptReceivedAt: number[] = []
    let processSeen = 0
    this.lines.forEach((line, index) => {
      if (!isProcessLine(line)) {
        keptLines.push(line)
        keptReceivedAt.push(this.receivedAt[index] ?? Date.now())
        return
      }
      processSeen++
      if (processSeen <= preserveProcessLines) {
        keptLines.push(line)
        keptReceivedAt.push(this.receivedAt[index] ?? Date.now())
      }
    })
    this.lines = keptLines
    this.receivedAt = keptReceivedAt
    this.pendingText = ''
    this.trailingFragmentCommitted = false
    this.parser.reset()
    for (const run of runs) this.appendChunk(run.data, run.stream)
    this.invalidate()
  }

  /** 清空缓冲（「清屏」）。seq 不回绕——已被复制/引用的 seq 不能指向别的行。 */
  clear(): void {
    this.lines = []
    this.receivedAt = []
    this.pendingText = ''
    this.droppedLines = 0
    this.parser.reset()
    this.invalidate()
  }

  private appendSynthetic(text: string, kind: 'command' | 'system'): LogLine {
    // 先落定尾段：合成行插到半行中间会让那半行的 seq 排到合成行之后，顺序就乱了。
    const flushedPending = this.pendingText !== ''
    this.flushPending()
    if (flushedPending) this.trailingFragmentCommitted = true
    const line = this.parser.synthesize(text, this.nextSeq, kind)
    this.commit(line)
    this.invalidate()
    return line
  }

  private flushPending(): void {
    if (!this.pendingText) return
    const raw = this.pendingTextForParse()
    this.pendingText = ''
    this.commit(this.parser.parse(raw, { seq: this.nextSeq, stream: this.pendingStream }))
  }

  private pendingTextForParse(): string {
    // CR 只是等待下一帧判断 CRLF 的协议边界，不是日志正文；落行/预览都不能带进导出文本。
    return this.pendingText.endsWith(String.fromCharCode(13)) ? this.pendingText.slice(0, -1) : this.pendingText
  }

  private commit(line: LogLine): void {
    this.nextSeq++
    this.lines.push(line)
    this.receivedAt.push(Date.now())
    while (this.lines.length > CONSOLE_BUFFER_LIMIT) {
      this.lines.shift()
      this.receivedAt.shift()
      this.droppedLines++
    }
  }

  private invalidate(): void {
    this.snapshotCache = null
  }
}
