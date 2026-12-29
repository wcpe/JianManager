import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { usePlayerEvents } from './players'

vi.mock('@/api/client', () => ({
  default: { defaults: { baseURL: '/api/v1' } },
  ensureFreshToken: async () => 'jmut_test_player_events',
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: { getState: () => ({ accessToken: 'jmut_test_player_events' }) },
}))

function playerStream() {
  let stream!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({
    start(controller) { stream = controller },
  })
  return {
    response: { ok: true, body },
    init(name: string, connected = true, rosterIncomplete = false) {
      const snapshot = { connected, rosterIncomplete, players: name ? [{ name, server: 'lobby' }] : [] }
      stream.enqueue(new TextEncoder().encode('event: init\ndata: ' + JSON.stringify(snapshot) + '\n\n'))
    },
    roster(name: string) {
      const snapshot = { connected: true, players: [{ name, server: 'lobby' }] }
      stream.enqueue(new TextEncoder().encode('event: roster\ndata: ' + JSON.stringify(snapshot) + '\n\n'))
    },
    player(event: { type: string; rosterReset?: boolean; playerName?: string; server?: string }) {
      stream.enqueue(new TextEncoder().encode('event: player\ndata: ' + JSON.stringify(event) + '\n\n'))
    },
    close: () => stream.close(),
  }
}

describe('玩家事件订阅', () => {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(() => {
    cleanup()
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  it('错过连接帧后由心跳恢复在线标记，保留已到达的玩家和事件', async () => {
    const stream = playerStream()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(stream.response))
    const hook = renderHook(() => usePlayerEvents(1))
    await act(async () => stream.init('', false))
    await act(async () => stream.player({ type: 'player_join', playerName: 'Alice', server: 'lobby' }))
    const { roster, events } = hook.result.current
    expect(roster).toEqual([{ name: 'Alice', server: 'lobby' }])
    expect(events).toHaveLength(1)
    await act(async () => stream.player({ type: 'heartbeat' }))
    expect(hook.result.current.connected).toBe(true)
    expect(hook.result.current.roster).toBe(roster)
    expect(hook.result.current.events).toBe(events)
    const current = hook.result.current
    await act(async () => stream.player({ type: 'heartbeat' }))
    expect(hook.result.current).toBe(current)
    hook.unmount()
    stream.close()
  })

  it('心跳恢复和重订阅保留名单不完整状态，仅完整快照结束降级且保留事件历史', async () => {
    const stream = playerStream()
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(stream.response))
    const hook = renderHook(() => usePlayerEvents(1))
    await act(async () => stream.init('', false))
    await act(async () => stream.player({ type: 'heartbeat' }))
    expect(hook.result.current).toMatchObject({ connected: true, rosterIncomplete: true, roster: [] })
    await act(async () => stream.init('Alex', true, true))
    expect(hook.result.current.rosterIncomplete).toBe(true)
    await act(async () => stream.player({ type: 'connected' }))
    expect(hook.result.current.rosterIncomplete).toBe(true)
    const history = hook.result.current.events
    await act(async () => stream.roster('Alice'))
    expect(hook.result.current.rosterIncomplete).toBe(false)
    expect(hook.result.current.roster[0]?.name).toBe('Alice')
    expect(hook.result.current.events).toBe(history)
    await act(async () => stream.player({ type: 'heartbeat', rosterReset: true }))
    expect(hook.result.current).toMatchObject({ roster: [], connected: true, rosterIncomplete: true })
    expect(hook.result.current.events).toBe(history)
    hook.unmount()
    stream.close()
  })

  it('服务端正常结束流时显示断线并重连，离开页面后停止重连', async () => {
    const first = playerStream()
    const next = playerStream()
    const request = vi.fn().mockResolvedValueOnce(first.response).mockResolvedValueOnce(next.response)
    vi.stubGlobal('fetch', request)
    const hook = renderHook(() => usePlayerEvents(1))
    await act(async () => first.init('Alice'))
    expect(hook.result.current.connected).toBe(true)
    await act(async () => first.close())
    expect(hook.result.current.connected).toBe(false)
    expect(hook.result.current.roster).toEqual([])
    await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
    expect(request).toHaveBeenCalledTimes(2)
    await act(async () => next.init('Bob'))
    expect(hook.result.current.roster).toEqual([{ name: 'Bob', server: 'lobby' }])
    await act(async () => next.close())
    hook.unmount()
    await vi.advanceTimersByTimeAsync(10000)
    expect(request).toHaveBeenCalledTimes(2)
  })

  it('切换实例后已取消订阅的迟到快照不会覆盖当前名册', async () => {
    const old = playerStream()
    const next = playerStream()
    const request = vi.fn().mockResolvedValueOnce(old.response).mockResolvedValueOnce(next.response)
    vi.stubGlobal('fetch', request)
    const hook = renderHook((id) => usePlayerEvents(id), { initialProps: 1 })
    await act(async () => old.init('Alice'))
    hook.rerender(2)
    await act(async () => next.init('Bob'))
    expect(request.mock.calls[0][1].signal.aborted).toBe(true)
    await act(async () => old.init('Late'))
    expect(hook.result.current.roster).toEqual([{ name: 'Bob', server: 'lobby' }])
    hook.unmount()
    await act(async () => { old.close(); next.close() })
    expect(vi.getTimerCount()).toBe(0)
  })
})
