import { describe, expect, it, vi } from 'vitest'
import { BotLoadEventClient } from './bot-load-session-event-client'

describe('压力会话事件流的页面可见性', () => {
  it('隐藏超过阈值时取消待重试的连接，恢复时只连接一次', async () => {
    vi.useFakeTimers()
    let hidden = false
    const fetchImpl = vi.fn<() => Promise<Response>>()
      .mockResolvedValueOnce(new Response(null, { status: 503 }))
      .mockResolvedValueOnce(new Response(new ReadableStream()))
    const client = new BotLoadEventClient({
      runId: 1, url: '/x', getToken: async () => 't', fetchImpl, onEvent: () => {},
      hiddenDisconnectMs: 50, backoffMs: [100], isDocumentHidden: () => hidden,
    })
    try {
      client.start()
      await vi.advanceTimersByTimeAsync(0)
      expect(client.getStatus()).toBe('reconnecting')
      hidden = true
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(150)
      expect(client.getStatus()).toBe('idle')
      expect(fetchImpl).toHaveBeenCalledTimes(1)

      hidden = false
      document.dispatchEvent(new Event('visibilitychange'))
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(200)
      expect(client.getStatus()).toBe('open')
      expect(fetchImpl).toHaveBeenCalledTimes(2)
    } finally {
      client.stop()
      vi.useRealTimers()
    }
  })

  it.each([200, 404])('终态后隐藏和重新显示不会改变状态或再次发起请求，响应 %i', async (status) => {
    vi.useFakeTimers()
    let hidden = false
    const fetchImpl = vi.fn(async () => new Response('event: complete\ndata: {}\n\n', { status }))
    const client = new BotLoadEventClient({
      runId: 2, url: '/x', getToken: async () => 't', fetchImpl, onEvent: () => {},
      isDocumentHidden: () => hidden,
    })
    try {
      client.start()
      await vi.advanceTimersByTimeAsync(0)
      const finalStatus = status === 200 ? 'closed' : 'error'
      expect(client.getStatus()).toBe(finalStatus)
      hidden = true
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(65_000)
      hidden = false
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(0)
      expect(client.getStatus()).toBe(finalStatus)
      expect(fetchImpl).toHaveBeenCalledTimes(1)
    } finally {
      client.stop()
      vi.useRealTimers()
    }
  })
})
