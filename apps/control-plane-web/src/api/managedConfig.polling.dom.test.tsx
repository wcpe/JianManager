import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { expect, it, vi } from 'vitest'

import api from '@/api/client'
import { useManagedPushes } from './managedConfig'

vi.mock('@/api/client', () => ({ default: { get: vi.fn() } }))

it('下发列表只在会话推进中轮询，离开页签或进入终态即停', async () => {
  vi.useFakeTimers()
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } })
  const get = vi.mocked(api.get)
  const page = (status: string) => ({ data: { items: [{ id: 1, status }], total: 1, page: 1, pageSize: 20 } })
  get.mockResolvedValueOnce(page('running')).mockResolvedValueOnce(page('running')).mockResolvedValue(page('completed'))
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
  const tick = async (ms: number) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms) }) }
  const hook = renderHook((visible) => useManagedPushes({}, visible), { initialProps: false, wrapper })
  try {
    await tick(6000)
    expect(get).not.toHaveBeenCalled()
    hook.rerender(true)
    await tick(1)
    expect(hook.result.current.data?.items[0].status).toBe('running')
    hook.rerender(false)
    await tick(6000)
    expect(get).toHaveBeenCalledTimes(1)
    hook.rerender(true)
    await tick(1)
    expect(get).toHaveBeenCalledTimes(2)
    await tick(3001)
    expect(hook.result.current.data?.items[0].status).toBe('completed')
    await tick(9000)
    expect(get).toHaveBeenCalledTimes(3)
  } finally {
    hook.unmount()
    client.clear()
    vi.useRealTimers()
  }
})
