import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { toast } from 'sonner'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import LogsPage from './LogsPage'
import api from '@/api/client'
import { useLogsFederation } from '@/api/logFederation'
import { LiveLogError, subscribeLiveLogs } from '@/api/logLive'

vi.mock('@/api/logLive', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/logLive')>()
  return { ...actual, subscribeLiveLogs: vi.fn() }
})

const item = { event_id: 'follow-1', log_source_id: 'inst:1/stdout', message: '跟随原始行', event_time_utc: '2026-10-22T00:00:00Z' }
const response = { sourceTag: 'federated', items: [item], exhausted: true, view: { view_id: 'evidence-view' }, coverage: { complete: true, targets: [] }, quality: { duplicate_quality: 'exact', stats_quality: 'exact' } }

beforeEach(() => {
  loginMockUser()
  vi.useFakeTimers()
  // These scheduling regressions exercise the explicit old-server polling fallback.
  vi.mocked(subscribeLiveLogs).mockReset()
  vi.mocked(subscribeLiveLogs).mockRejectedValue(new LiveLogError('UNSUPPORTED', 'native tail unsupported by test server'))
  HTMLElement.prototype.hasPointerCapture ??= () => false
  HTMLElement.prototype.setPointerCapture ??= () => {}
  HTMLElement.prototype.releasePointerCapture ??= () => {}
  HTMLElement.prototype.scrollIntoView ??= () => {}
  server.use(
    http.get(API('/nodes'), () => HttpResponse.json([])),
    http.get(API('/instances'), () => HttpResponse.json([])),
    http.get(API('/logs/federation'), () => HttpResponse.json(response)),
    http.get(API('/logs/federation/stats'), () => HttpResponse.json({ points: [], coverage: { complete: true } })),
    http.get(API('/logs/federation/facets'), () => HttpResponse.json({ dimensions: [], coverage: { complete: true } })),
  )
})
afterEach(() => { vi.restoreAllMocks(); vi.useRealTimers() })
async function advance(ms: number) {
  await act(async () => { await vi.advanceTimersByTimeAsync(ms) })
  // MSW 3 在假定时器下会分两轮调度拦截帧和 React Query 通知。
  // 每次推进时钟后都冲刷这些异步轮次。
  for (let i = 0; i < 3; i++) {
    await act(async () => {
      await Promise.resolve()
      await vi.advanceTimersByTimeAsync(0)
    })
  }
}

describe('跟随完成后调度与输入去抖', () => {
  it('首屏只有一个Search，连续输入复用250ms debounce', async () => {
    const keywords: string[] = []
    server.use(http.get(API('/logs/federation'), ({ request }) => {
      const params = new URL(request.url).searchParams
      if (params.get('keyword') !== 'independent-proof') {
        expect(params.get('view')).toBe('node_instance')
        expect(params.get('source')).toBe('instance')
      }
      keywords.push(params.get('keyword') ?? '')
      return HttpResponse.json(response)
    }))
    renderWithProviders(<LogsPage />)
    await advance(300)
    expect(keywords).toEqual([''])
    expect(screen.getByRole('tab', { name: '实例日志' })).toHaveAttribute('aria-selected', 'true')
    fireEvent.change(screen.getByPlaceholderText('搜索日志内容…'), { target: { value: 'a' } })
    await advance(100)
    fireEvent.change(screen.getByPlaceholderText('搜索日志内容…'), { target: { value: 'ab' } })
    await advance(100)
    fireEvent.change(screen.getByPlaceholderText('搜索日志内容…'), { target: { value: '  abc  ' } })
    await advance(249)
    expect(keywords).toEqual([''])
    await advance(100)
    await advance(0)
    expect(keywords).toEqual(['', 'abc'])
  })

  it('字段探索只发送有明确起止时间的查询，全部时间仍可浏览原始日志', async () => {
    const get = vi.spyOn(api, 'get')
    const fields = () => get.mock.calls.filter(([path]) => path === '/logs/federation/fields')
    server.use(
      http.get(API('/logs/federation'), ({ request }) => {
        const bounded = new URL(request.url).searchParams.has('from')
        return HttpResponse.json({ ...response, view: { view_id: bounded ? 'bounded' : 'all-time' } })
      }),
      http.get(API('/logs/federation/fields'), () => HttpResponse.json({ ...response, fields: ['level'], explore_applied: true })),
    )
    renderWithProviders(<LogsPage />)
    await advance(300)
    expect(fields()).toHaveLength(1)
    expect(fields()[0][1]?.params).toMatchObject({ viewId: 'bounded', from: expect.any(String), to: expect.any(String) })
    const select = screen.getByTestId('logs-range-select')
    fireEvent.pointerDown(select, { button: 0, ctrlKey: false })
    fireEvent.click(select)
    await advance(50)
    fireEvent.click(screen.getByRole('option', { name: '全部时间', exact: true }))
    await advance(300)
    const aggregates = get.mock.calls.filter(([path]) => path === '/logs/federation/facets')
    expect(aggregates.at(-1)?.[1]?.params).toMatchObject({ viewId: 'all-time' })
    expect(fields()).toHaveLength(1)
    expect(screen.getByText(item.message)).toBeVisible()
  })

  it('全部时间下切换follow不取消其它scope观察者，且不发经典表请求', async () => {
    const toastError = vi.spyOn(toast, 'error')
    const get = vi.spyOn(api, 'get')
    const releases: (() => void)[] = []
    server.use(
      http.get(API('/logs/federation'), async ({ request }) => {
        const params = new URL(request.url).searchParams
        if (params.get('keyword') === 'independent-proof') {
          await new Promise<void>((done) => releases.push(done))
        }
        return HttpResponse.json(response)
      }),
      http.get(API('/logs/federation/tail'), () => HttpResponse.json({ ...response, view: undefined })),
    )
    function IndependentProbe() { useLogsFederation({ keyword: 'independent-proof' }); return null }
    const view = renderWithProviders(<><LogsPage /><IndependentProbe /></>)
    try {
      await advance(300)
      const select = screen.getByTestId('logs-range-select')
      fireEvent.pointerDown(select, { button: 0, ctrlKey: false }); fireEvent.click(select)
      await advance(50)
      fireEvent.click(screen.getByRole('option', { name: '全部时间', exact: true }))
      await advance(200)
      fireEvent.click(screen.getByTestId('logs-live-toggle'))
      await advance(300)
      const independent = get.mock.calls.find(([path, config]) => path === '/logs/federation' && config?.params?.keyword === 'independent-proof')
      expect(independent?.[1]?.signal?.aborted).toBe(false)
      await advance(35000)
      fireEvent.click(screen.getByTestId('logs-live-toggle'))
      await advance(100)
      expect(independent?.[1]?.signal?.aborted).toBe(false)
      expect(get.mock.calls.some(([path, config]) => path === '/logs/federation' && config?.params?.limit === 100 && config.params.from === undefined && config.params.to === undefined)).toBe(true)
      expect(get.mock.calls.some(([path]) => path === '/logs' || path === '/logs/legacy')).toBe(false)
      expect(toastError).not.toHaveBeenCalled()
    } finally {
      view.unmount()
      releases.forEach((release) => release())
    }
  })

  it('慢follow跨多个桶仍单在飞，完成后3s才再取', async () => {
    let calls = 0
    let inFlight = 0
    let maximum = 0
    const releases: (() => void)[] = []
    server.use(http.get(API('/logs/federation/tail'), async () => {
      calls++; inFlight++; maximum = Math.max(maximum, inFlight)
      await new Promise<void>((resolve) => releases.push(resolve))
      inFlight--
      return HttpResponse.json({ ...response, view: undefined })
    }))
    const view = renderWithProviders(<LogsPage />)
    await advance(300)
    fireEvent.click(screen.getByTestId('logs-live-toggle'))
    await advance(300)
    expect(calls).toBe(1)
    await advance(15000)
    expect(calls).toBe(1)
    expect(maximum).toBe(1)
    await act(async () => releases[0]())
    await advance(50)
    await advance(2800)
    expect(calls).toBe(1)
    await advance(500)
    expect(calls).toBe(2)
    expect(maximum).toBe(1)
    view.unmount()
    await act(async () => releases[1]())
  })
})
