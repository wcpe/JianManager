import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { expect, it, vi } from 'vitest'
import api from './client'
import { SIDEBAR_FREE_LAYOUT_KEY, useSaveSidebarFreeLayout } from './sidebarFreeLayout'
import { createEmptyFreeFolder, type SidebarFreeLayout } from '@/lib/console/free-layout'

vi.mock('./client', () => ({ default: { put: vi.fn() } }))

const add = (id: string) => (layout: SidebarFreeLayout) => createEmptyFreeFolder(layout, { id, name: id })
const original = add('已有')({ version: 1, root: [] })

function mount() {
  const client = new QueryClient()
  const { result } = renderHook(() => useSaveSidebarFreeLayout(), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  return { client, result }
}

it('布局未读取成功时，即使直接调用保存也不会发起全量写', async () => {
  const { result } = mount()
  vi.mocked(api.put).mockReset()
  await act(async () => { await expect(result.current.mutateAsync(add('甲'))).rejects.toThrow() })
  expect(api.put).not.toHaveBeenCalled()
})

it.each([false, true])('布局写入按提交顺序串行执行，后续变更基于最近的成功值，首写失败=%s', async (failFirst) => {
  const { client, result } = mount()
  client.setQueryData(SIDEBAR_FREE_LAYOUT_KEY, original)
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  const sent: SidebarFreeLayout[] = []
  vi.mocked(api.put).mockReset().mockImplementation(async (_, value) => {
    sent.push(value as SidebarFreeLayout)
    if (sent.length === 1) {
      await gate
      if (failFirst) throw new Error('首写拒绝')
    }
    return { data: value } as Awaited<ReturnType<typeof api.put>>
  })
  const first = add('甲')(original)
  const second = add('乙')(failFirst ? original : first)
  let writes!: Promise<PromiseSettledResult<unknown>[]>
  act(() => {
    writes = Promise.allSettled([result.current.mutateAsync(add('甲')), result.current.mutateAsync(add('乙'))])
  })
  await waitFor(() => expect(sent.length).toBeGreaterThan(0))
  const inFlight = [...sent]
  release()
  await act(async () => {
    expect((await writes).map((r) => r.status)).toEqual([failFirst ? 'rejected' : 'fulfilled', 'fulfilled'])
  })
  expect(inFlight).toEqual([first])
  expect(sent).toEqual([first, second])
  expect(client.getQueryData(SIDEBAR_FREE_LAYOUT_KEY)).toEqual(second)
})
