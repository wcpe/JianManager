/** 
 * 会话级 SSE 客户端。
 * - fetch ReadableStream 解析 event/id/data
 * - Last-Event-ID 重连、退避 1→2→5→10s
 * - 按 runId 模块级单例 + 引用计数
 * - complete / 404 永久关闭；401 可刷新 token 后重试
 */

export type SseFrame = {
  event: string
  id?: string
  data: string
  retry?: number
}

export type BotLoadEventClientStatus =
  | 'idle'
  | 'connecting'
  | 'open'
  | 'reconnecting'
  | 'closed'
  | 'error'
  | 'unavailable'

export type BotLoadEventHandler = (frame: SseFrame) => void
export type BotLoadStatusHandler = (status: BotLoadEventClientStatus, detail?: string) => void

export interface BotLoadEventClientOptions {
  runId: number | string
  url: string
  getToken: () => Promise<string | null>
  onEvent: BotLoadEventHandler
  onStatus?: BotLoadStatusHandler
  /** 自定义 fetch，便于测试注入。 */
  fetchImpl?: typeof fetch
  /** 页面是否可见；hidden 超 60s 可断开。 */
  isDocumentHidden?: () => boolean
  /** 退避序列，默认 [1000,2000,5000,10000]。 */
  backoffMs?: number[]
  /** 隐藏断开阈值（ms），默认 60000。 */
  hiddenDisconnectMs?: number
  /** 测试可关闭自动重连循环。 */
  autoReconnect?: boolean
}

/** 解析 SSE 文本缓冲，返回已完整帧与剩余缓冲。 */
export function parseSseBuffer(buffer: string): { frames: SseFrame[]; rest: string } {
  const frames: SseFrame[] = []
  // SSE 事件以空行分隔；兼容 \r\n 与 \n。
  const parts = buffer.split(/\r?\n\r?\n/)
  const rest = parts.pop() ?? ''
  for (const block of parts) {
    if (!block.trim()) continue
    let event = 'message'
    let id: string | undefined
    let retry: number | undefined
    const dataLines: string[] = []
    let hasField = false
    for (const rawLine of block.split(/\r?\n/)) {
      const line = rawLine.endsWith('\r') ? rawLine.slice(0, -1) : rawLine
      if (!line || line.startsWith(':')) continue
      if (line.startsWith('event:')) {
        event = line.slice(6).trim()
        hasField = true
        continue
      }
      if (line.startsWith('id:')) {
        id = line.slice(3).trim()
        hasField = true
        continue
      }
      if (line.startsWith('retry:')) {
        const n = Number(line.slice(6).trim())
        if (Number.isFinite(n)) retry = n
        hasField = true
        continue
      }
      if (line.startsWith('data:')) {
        // 规范允许 "data:" 后可选单空格。
        dataLines.push(line.slice(5).startsWith(' ') ? line.slice(6) : line.slice(5))
        hasField = true
      }
    }
    // 纯注释/空块不产出帧（: keep-alive）。
    if (!hasField) continue
    frames.push({ event, id, data: dataLines.join('\n'), retry })
  }
  return { frames, rest }
}

const DEFAULT_BACKOFF = [1000, 2000, 5000, 10000]

export class BotLoadEventClient {
  private readonly opts: Required<
    Pick<BotLoadEventClientOptions, 'runId' | 'url' | 'getToken' | 'onEvent'>
  > &
    BotLoadEventClientOptions
  private abort: AbortController | null = null
  private lastEventId: string | null = null
  private attempt = 0
  private status: BotLoadEventClientStatus = 'idle'
  private closedPermanently = false
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private hiddenTimer: ReturnType<typeof setTimeout> | null = null
  private visibilityHandler: (() => void) | null = null

  constructor(opts: BotLoadEventClientOptions) {
    this.opts = {
      autoReconnect: true,
      backoffMs: DEFAULT_BACKOFF,
      hiddenDisconnectMs: 60_000,
      ...opts,
    }
  }

  getStatus(): BotLoadEventClientStatus {
    return this.status
  }

  getLastEventId(): string | null {
    return this.lastEventId
  }

  start(): void {
    if (this.closedPermanently) return
    this.bindVisibility()
    void this.connect()
  }

  stop(): void {
    this.finish('closed')
  }

  /** 收到 complete 后调用，永久关闭。 */
  complete(): void {
    this.stop()
  }

  private finish(status: 'closed' | 'error', detail?: string) {
    if (this.closedPermanently) return
    this.closedPermanently = true
    this.clearReconnect()
    this.unbindVisibility()
    this.abort?.abort()
    this.abort = null
    this.setStatus(status, detail)
  }

  private setStatus(status: BotLoadEventClientStatus, detail?: string) {
    this.status = status
    this.opts.onStatus?.(status, detail)
  }

  private clearReconnect() {
    if (this.reconnectTimer != null) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
  }

  private scheduleReconnect(reason?: string) {
    if (this.closedPermanently) return
    if (this.opts.autoReconnect === false) {
      this.setStatus('error', reason)
      return
    }
    const delays = this.opts.backoffMs ?? DEFAULT_BACKOFF
    const delay = delays[Math.min(this.attempt, delays.length - 1)] ?? 10_000
    this.attempt += 1
    this.clearReconnect()
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      void this.connect()
    }, delay)
    this.setStatus('reconnecting', reason)
  }

  private async connect() {
    if (this.closedPermanently) return
    this.clearReconnect()
    this.abort?.abort()
    const controller = new AbortController()
    this.abort = controller
    // 旧连接即使不响应 AbortSignal，也不能交付帧或更改新连接的状态。
    const current = () => this.abort === controller && !controller.signal.aborted && !this.closedPermanently
    this.setStatus(this.attempt > 0 ? 'reconnecting' : 'connecting')

    try {
      if (!current()) return
      const token = await this.opts.getToken()
      if (!current()) return
      if (!token) {
        this.scheduleReconnect('no_token')
        return
      }

      const headers: Record<string, string> = {
        Authorization: `Bearer ${token}`,
        Accept: 'text/event-stream',
      }
      if (this.lastEventId) headers['Last-Event-ID'] = this.lastEventId

      const fetchImpl = this.opts.fetchImpl ?? fetch
      const resp = await fetchImpl(this.opts.url, {
        headers,
        signal: controller.signal,
      })

      if (!current()) {
        await resp.body?.cancel().catch(() => {})
        return
      }
      if (resp.status === 404) {
        this.finish('error', 'not_found')
        return
      }
      if (resp.status === 401) {
        // 上层 getToken 应已刷新；仍 401 则退避重试。
        this.scheduleReconnect('unauthorized')
        return
      }
      if (resp.status === 503) {
        this.setStatus('unavailable', 'stream_unavailable')
        if (current()) this.scheduleReconnect('unavailable')
        return
      }
      if (!resp.ok || !resp.body) {
        this.scheduleReconnect(`http_${resp.status}`)
        return
      }

      this.attempt = 0
      const reader = resp.body.getReader()
      const cancel = () => { void reader.cancel().catch(() => {}) }
      controller.signal.addEventListener('abort', cancel, { once: true })
      this.setStatus('open')
      const decoder = new TextDecoder()
      let buffer = ''

      while (current()) {
        const { done, value } = await reader.read()
        if (!current()) return
        if (done) {
          this.scheduleReconnect('stream_end')
          break
        }
        buffer += decoder.decode(value, { stream: true })
        const { frames, rest } = parseSseBuffer(buffer)
        buffer = rest
        for (const frame of frames) {
          if (!current()) return
          if (frame.id !== undefined) this.lastEventId = frame.id || null
          this.opts.onEvent(frame)
          if (frame.event === 'complete') {
            if (current()) this.complete()
            return
          }
        }
      }
    } catch (err) {
      if (!current()) return
      this.scheduleReconnect(err instanceof Error ? err.message : 'network_error')
    }
  }

  private bindVisibility() {
    if (typeof document === 'undefined') return
    this.unbindVisibility()
    this.visibilityHandler = () => {
      const hidden = this.opts.isDocumentHidden
        ? this.opts.isDocumentHidden()
        : document.visibilityState === 'hidden'
      if (hidden) {
        if (this.hiddenTimer != null) return
        this.hiddenTimer = setTimeout(() => {
          this.hiddenTimer = null
          // 长时间隐藏：断开以省资源，可见时重连。
          this.clearReconnect()
          this.abort?.abort()
          this.abort = null
          this.setStatus('idle', 'hidden')
        }, this.opts.hiddenDisconnectMs ?? 60_000)
      } else {
        if (this.hiddenTimer != null) {
          clearTimeout(this.hiddenTimer)
          this.hiddenTimer = null
        }
        if (!this.closedPermanently && (this.status === 'idle' || this.reconnectTimer !== null)) {
          void this.connect()
        }
      }
    }
    document.addEventListener('visibilitychange', this.visibilityHandler)
    if (this.opts.isDocumentHidden?.() ?? document.visibilityState === 'hidden') this.visibilityHandler()
  }

  private unbindVisibility() {
    if (this.hiddenTimer != null) {
      clearTimeout(this.hiddenTimer)
      this.hiddenTimer = null
    }
    if (this.visibilityHandler && typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this.visibilityHandler)
      this.visibilityHandler = null
    }
  }
}

type SharedEntry = {
  client: BotLoadEventClient
  listeners: Set<{ onEvent: BotLoadEventHandler; onStatus?: BotLoadStatusHandler }>
}

const shared = new Map<string, SharedEntry>()

/** 
 * 按 runId 获取共享 SSE 订阅。引用计数归零时关闭连接。
 * 返回 unsubscribe。
 */
export function subscribeBotLoadRunStream(opts: {
  runId: number | string
  url: string
  getToken: () => Promise<string | null>
  onEvent: BotLoadEventHandler
  onStatus?: BotLoadStatusHandler
  fetchImpl?: typeof fetch
}): () => void {
  const key = String(opts.runId)
  let entry = shared.get(key)
  if (!entry) {
    const listeners: SharedEntry['listeners'] = new Set()
    const client = new BotLoadEventClient({
      runId: opts.runId,
      url: opts.url,
      getToken: opts.getToken,
      fetchImpl: opts.fetchImpl,
      onEvent: (frame) => {
        for (const l of listeners) l.onEvent(frame)
      },
      onStatus: (status, detail) => {
        for (const l of listeners) l.onStatus?.(status, detail)
      },
    })
    entry = { client, listeners }
    shared.set(key, entry)
  }

  // 同一个回调可被订阅多次。每个退订函数只拥有自己的记录。
  const subscription = { onEvent: opts.onEvent, onStatus: opts.onStatus }
  entry.listeners.add(subscription)
  if (entry.listeners.size === 1) entry.client.start()
  else opts.onStatus?.(entry.client.getStatus())

  return () => {
    if (shared.get(key) !== entry || !entry.listeners.delete(subscription)) return
    if (entry.listeners.size === 0) {
      shared.delete(key)
      entry.client.stop()
    }
  }
}

/** 测试辅助：清空共享表。 */
export function __resetBotLoadStreamSingletonsForTest() {
  for (const e of shared.values()) e.client.stop()
  shared.clear()
}

/** 测试辅助：当前共享连接数。 */
export function __botLoadStreamSharedCountForTest(): number {
  return shared.size
}