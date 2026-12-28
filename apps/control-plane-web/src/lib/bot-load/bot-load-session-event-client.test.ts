import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import {
  parseSseBuffer,
  BotLoadEventClient,
  subscribeBotLoadRunStream,
  __resetBotLoadStreamSingletonsForTest,
  __botLoadStreamSharedCountForTest,
} from './bot-load-session-event-client'

describe('parseSseBuffer', () => {
  it('解析 event/id/data 多行 data', () => {
    const raw = 'id: 1\nevent: counts\ndata: {"a":1}\n\nid: 2\nevent: metric\ndata: line1\ndata: line2\n\npartial'
    const { frames, rest } = parseSseBuffer(raw)
    expect(frames).toHaveLength(2)
    expect(frames[0]).toEqual({ event: 'counts', id: '1', data: '{"a":1}', retry: undefined })
    expect(frames[1]).toEqual({ event: 'metric', id: '2', data: 'line1\nline2', retry: undefined })
    expect(rest).toBe('partial')
  })

  it('忽略注释与空块', () => {
    const { frames } = parseSseBuffer(': keep-alive\n\nevent: warning\ndata: {"code":"X"}\n\n')
    expect(frames).toHaveLength(1)
    expect(frames[0]!.event).toBe('warning')
  })
})

describe('BotLoadEventClient / 共享订阅', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    __resetBotLoadStreamSingletonsForTest()
    vi.useRealTimers()
  })

  it('引用计数归零时关闭共享连接', () => {
    const frames: string[] = []
    const unsub1 = subscribeBotLoadRunStream({
      runId: 1,
      url: '/api/v1/bots/stress-sessions/1/stream',
      getToken: async () => 'tok',
      onEvent: (f) => frames.push(f.event),
      fetchImpl: async () =>
        new Response('', { status: 503, headers: { 'Content-Type': 'text/event-stream' } }),
    })
    const unsub2 = subscribeBotLoadRunStream({
      runId: 1,
      url: '/api/v1/bots/stress-sessions/1/stream',
      getToken: async () => 'tok',
      onEvent: () => {},
      fetchImpl: async () =>
        new Response('', { status: 503, headers: { 'Content-Type': 'text/event-stream' } }),
    })
    expect(__botLoadStreamSharedCountForTest()).toBe(1)
    unsub1()
    expect(__botLoadStreamSharedCountForTest()).toBe(1)
    unsub2()
    expect(__botLoadStreamSharedCountForTest()).toBe(0)
  })

  it('404 永久关闭不重连', async () => {
    const statuses: string[] = []
    const fetchImpl = vi.fn(async () => new Response('nf', { status: 404 }))
    const client = new BotLoadEventClient({
      runId: 9,
      url: '/x',
      getToken: async () => 't',
      onEvent: () => {},
      onStatus: (s) => statuses.push(s),
      autoReconnect: true,
      fetchImpl,
    })
    client.start()
    await vi.advanceTimersByTimeAsync(15_000)
    expect(statuses).toEqual(['connecting', 'error'])
    expect(fetchImpl).toHaveBeenCalledTimes(1)
    expect(client.getStatus()).toBe('error')
    client.stop()
  })

  it('重复取消旧订阅不应减少其他订阅或新会话的引用计数', () => {
    const options = { runId: 3, url: '/x', getToken: async () => 't', onEvent: () => {} }
    const first = subscribeBotLoadRunStream(options)
    const second = subscribeBotLoadRunStream(options)
    first()
    first()
    expect(__botLoadStreamSharedCountForTest()).toBe(1)
    second()
    expect(__botLoadStreamSharedCountForTest()).toBe(0)
    const third = subscribeBotLoadRunStream(options)
    first()
    expect(__botLoadStreamSharedCountForTest()).toBe(1)
    third()
    expect(__botLoadStreamSharedCountForTest()).toBe(0)
  })

  it('旧请求迟到的 404 不得关闭已经连接的新一代事件流', async () => {
    let reply!: (value: Response) => void
    const first = new Promise<Response>((resolve) => { reply = resolve })
    const fetchImpl = vi.fn<() => Promise<Response>>()
      .mockReturnValueOnce(first)
      .mockResolvedValueOnce(new Response(new ReadableStream()))
    const client = new BotLoadEventClient({ runId: 5, url: '/x', getToken: async () => 't', onEvent: () => {}, fetchImpl })
    try {
      client.start()
      await vi.advanceTimersByTimeAsync(0)
      expect(fetchImpl).toHaveBeenCalledTimes(1)
      client.start()
      await vi.advanceTimersByTimeAsync(0)
      expect(client.getStatus()).toBe('open')
      reply(new Response(null, { status: 404 }))
      await vi.advanceTimersByTimeAsync(0)
      expect(client.getStatus()).toBe('open')
    } finally {
      client.stop()
    }
  })

  it('停止后迟到的流不能派发事件或恢复重连', async () => {
    const onEvent = vi.fn()
    let reply!: (value: Response) => void
    const pending = new Promise<Response>((resolve) => { reply = resolve })
    const fetchImpl = vi.fn(() => pending)
    const client = new BotLoadEventClient({ runId: 7, url: '/x', getToken: async () => 't', onEvent, fetchImpl })
    client.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(fetchImpl).toHaveBeenCalledTimes(1)
    client.stop()
    reply(new Response('id: 77\nevent: counts\ndata: {}\n\n'))
    await vi.advanceTimersByTimeAsync(30_000)
    expect(onEvent).not.toHaveBeenCalled()
    expect(client.getLastEventId()).toBeNull()
    expect(client.getStatus()).toBe('closed')
    expect(fetchImpl).toHaveBeenCalledTimes(1)
  })

  it('帧回调取消时不再交付同一批次的后续帧', async () => {
    const seen: string[] = []
    const client = new BotLoadEventClient({
      runId: 8,
      url: '/x',
      getToken: async () => 't',
      onEvent: (frame) => {
        seen.push(frame.data)
        client.stop()
      },
      fetchImpl: async () => new Response('id: 1\ndata: one\n\nid: 2\ndata: two\n\n'),
    })
    client.start()
    await vi.advanceTimersByTimeAsync(0)
    expect(seen).toEqual(['one'])
    expect(client.getLastEventId()).toBe('1')
    expect(client.getStatus()).toBe('closed')
  })
})
