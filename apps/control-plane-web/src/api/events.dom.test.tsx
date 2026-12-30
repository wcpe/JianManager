import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useInstanceEvents } from './events'

vi.mock('@/api/client', () => ({ default: { defaults: { baseURL: '/api/v1' } }, ensureFreshToken: async () => 'test' }))
vi.mock('@/stores/auth', () => ({ useAuthStore: { getState: () => ({ accessToken: 'test' }) } }))

function openFeed() {
  const client = new QueryClient()
  const refresh = vi.spyOn(client, 'invalidateQueries')
  const feed = new TransformStream<Uint8Array, Uint8Array>()
  const writer = feed.writable.getWriter()
  const fetchFeed = vi.fn(async () => new Response(feed.readable))
  vi.stubGlobal('fetch', fetchFeed)
  const { unmount } = renderHook(useInstanceEvents, {
    wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  })
  const send = (type: string) => writer.write(new TextEncoder().encode(
    'event: instance\ndata: ' + JSON.stringify({ type, instanceUuid: 'sample' }) + '\n\n',
  ))
  return { send, refresh, unmount, fetchFeed, writer }
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('实例页状态推送', () => {
  it('合并 Worker 突发事件，面板落库后的通知可以再次更新页面', async () => {
    vi.useFakeTimers()
    const { send, refresh, unmount } = openFeed()
    await act(async () => {
      await send('stdout')
      await send('state_change')
      await send('state_change')
      await vi.advanceTimersByTimeAsync(400)
    })
    expect(refresh).toHaveBeenCalledTimes(1)
    await act(async () => {
      await send('instance_refresh')
      await vi.advanceTimersByTimeAsync(400)
    })
    expect(refresh).toHaveBeenCalledTimes(2)
    expect(refresh).toHaveBeenLastCalledWith({ queryKey: ['instances'] })
    unmount()
  })

  it('退出页面后取消排队的刷新和重连', async () => {
    vi.useFakeTimers()
    const { send, refresh, unmount, fetchFeed, writer } = openFeed()
    await act(async () => {
      await send('state_change')
      await writer.close()
    })
    unmount()
    await vi.advanceTimersByTimeAsync(6000)
    expect(refresh).not.toHaveBeenCalled()
    expect(fetchFeed).toHaveBeenCalledOnce()
  })
})
