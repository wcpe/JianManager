import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { TooltipProvider } from '@jianmanager/ui/components/tooltip'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { http, HttpResponse } from 'msw'
import { BrowserRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { loginMockUser } from '@/test/auth'
import '@/i18n'
import InstanceConsolePage from './InstanceConsolePage'
import MetricsTabSegment from './MetricsTabSegment'

let client: QueryClient
let requests: URL[]
function trackMetrics({ request }: { request: Request }) {
  const url = new URL(request.url)
  if (/\/instances\/\d+\/metrics$/.test(url.pathname)) requests.push(url)
}

beforeEach(() => {
  loginMockUser()
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  requests = []
  server.events.on('request:start', trackMetrics)
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    unobserve() {}
    disconnect() {}
  })
})
afterEach(() => {
  server.events.removeListener('request:start', trackMetrics)
  client.clear()
  vi.unstubAllGlobals()
})

function mount(ui: React.ReactElement) {
  return render(ui, {
    wrapper: ({ children }) => (
      <BrowserRouter>
        <QueryClientProvider client={client}><TooltipProvider>{children}</TooltipProvider></QueryClientProvider>
      </BrowserRouter>
    ),
  })
}

function refresh() {
  return act(() => client.invalidateQueries({ queryKey: ['instanceMetrics', 11] }))
}

describe('实例指标页区域接线', () => {
  it('页头与趋势共用一份采样，离开趋势分区后只取普通指标且不污染默认缓存', async () => {
    window.history.pushState({}, '', '/instances/11')
    mount(<InstanceConsolePage instanceId={11} />)
    const tab = await screen.findByRole('tab', { name: '监控' })
    await waitFor(() => expect(requests.map((url) => url.search)).toEqual(['']))
    expect(screen.queryByTestId('observed-region-panel')).toBeNull()
    fireEvent.click(tab)
    expect(await screen.findByTestId('observed-region-panel')).toBeVisible()
    expect(screen.getByTestId('monitor-kpi-strip')).toBeInTheDocument()
    expect(screen.getByTestId('monitor-section-metrics')).toBeInTheDocument()
    await waitFor(() => expect(document.querySelector('[data-metric-sources]')).not.toBeNull())
    // 首次概览一条普通采样，打开趋势后仅增加一条带区域的采样。
    expect(requests.map((url) => url.search)).toEqual(['', '?observedRegions=true'])
    expect(client.getQueryData(['instanceMetrics', 11])).not.toHaveProperty('observedRegions')
    requests = []
    await refresh()
    expect(requests.map((url) => url.search)).toEqual(['?observedRegions=true'])
    fireEvent.click(screen.getByRole('tab', { name: '服务端状态' }))
    await waitFor(() => expect(screen.queryByTestId('observed-region-panel')).toBeNull())
    requests = []
    await refresh()
    expect(requests.map((url) => url.search)).toEqual([''])
    expect(client.getQueryData(['instanceMetrics', 11])).not.toHaveProperty('observedRegions')
    fireEvent.click(screen.getByRole('tab', { name: '概览' }))
    await waitFor(() => expect(requests.some((url) => url.search === '')).toBe(true))
    requests = []
    await refresh()
    expect(requests.map((url) => url.search)).toEqual([''])
  })

  it('已识别后过期、断连切轻量、重新连接和请求错误均清理失效读数', async () => {
    mount(<MetricsTabSegment instanceId={11} />)
    const rows = await screen.findAllByTestId('observed-region-row')
    expect(rows).toHaveLength(2)
    const world = screen.getAllByTestId('observed-region-world')[0]!
    for (const line of [rows[0]!, world]) {
      const counts = within(line).getAllByRole('cell').slice(4, 8)
      expect(counts.map((cell) => cell.lastChild?.textContent)).toEqual(['8', '106', '234', '1185'])
    }
    fireEvent.click(within(rows[0]!).getByRole('button', { name: /详情/ }))
    const dialog = within(screen.getByRole('dialog'))
    for (const [field, value] of [['玩家', '8'], ['实体', '106'], ['已加载区块', '234'], ['样本数', '1185']] as const) {
      expect(dialog.getByText(field).nextElementSibling?.textContent).toBe(value)
    }
    let status = 'stale'
    server.use(http.get(API('/instances/11/metrics'), () => status === 'error'
      ? HttpResponse.json({}, { status: 503 })
      : HttpResponse.json({
          probeAvailable: status !== 'unavailable', tps: 19, msptMillis: 21, cpuPercent: 3,
          observedRegionsFreshness: status, observedRegionsAvailable: status === 'fresh',
          observedRegions: [], observedRegionWorlds: [], observedRegionsTruncated: false, observedRegionsCollectedAtMs: null,
        })))
    await refresh()
    expect(await screen.findByTestId('observed-region-stale')).toBeInTheDocument()
    expect(screen.queryByTestId('observed-region-row')).toBeNull()
    status = 'unavailable'
    await refresh()
    expect(await screen.findByTestId('metrics-fallback')).toBeVisible()
    expect(screen.getByTestId('observed-region-unavailable')).toBeVisible()
    status = 'fresh'
    await refresh()
    expect(await screen.findByTestId('observed-region-empty')).toBeVisible()
    status = 'error'
    await refresh()
    expect(await screen.findByTestId('observed-region-unavailable')).toBeVisible()
    expect(screen.queryByTestId('observed-region-empty')).toBeNull()
    status = 'not_folia'
    await refresh()
    await waitFor(() => expect(screen.queryByTestId('observed-region-panel')).toBeNull())
    status = 'unavailable'
    await refresh()
    expect(await screen.findByTestId('metrics-fallback')).toBeVisible()
    expect(screen.queryByText(/Folia/)).toBeNull()
  })

  it.each(['uptime', 'jvm', 'pid', 'startedAt'])('同服重启复用区域键，按 %s 清掉旧详情，不额外拉取全量状态', async (source) => {
    const serverState = vi.fn(() => HttpResponse.json({}))
    server.use(http.get(API('/instances/11/server-state'), serverState))
    const start = 1766188800000
    const updateJvm = (startTimeMs: number) => client.setQueryData(['server-state', 11], {
      instanceId: 11, connected: true, available: true, state: { jvm: { startTimeMs } },
    })
    updateJvm(start)
    mount(<MetricsTabSegment instanceId={11} />)
    const rows = await screen.findAllByTestId('observed-region-row')
    const instance = client.getQueryData<object>(['instances', 11])!
    const detail = { ...instance, pid: 410, startedAt: new Date(start).toISOString() }
    const key = ['instanceMetrics', 11, 'observedRegions']
    const metrics = client.getQueryData<{ observedRegions: { lastSeenMs: number }[] }>(key)!
    const tick = (offset: number, uptimeSeconds: number) => client.setQueryData(key, {
      ...metrics, uptimeSeconds,
      observedRegions: metrics.observedRegions.map((row) => ({ ...row, lastSeenMs: row.lastSeenMs + offset })),
    })
    await act(async () => {
      client.setQueryData(['instances', 11], detail)
      tick(0, source === 'uptime' ? 300 : 0)
    })
    fireEvent.click(within(rows[0]!).getByRole('button', { name: /详情/ }))
    await act(async () => { tick(10_000, 0) })
    // 零值是老推送没有上报时长，不能误报重启，也不能覆盖上一次有效值。
    expect(await screen.findByRole('img', { name: /TPS/ })).toBeVisible()
    await act(async () => {
      if (source === 'jvm') updateJvm(start + 30_000)
      if (source === 'pid') client.setQueryData(['instances', 11], { ...detail, pid: 411 })
      if (source === 'startedAt') client.setQueryData(['instances', 11], { ...detail, startedAt: new Date(start + 30_000).toISOString() })
      tick(20_000, source === 'uptime' ? 3 : 0)
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    fireEvent.click(within(screen.getAllByTestId('observed-region-row')[0]!).getByRole('button', { name: /详情/ }))
    expect(screen.queryByRole('img')).toBeNull()
    expect(serverState).not.toHaveBeenCalled()
  })

  it('切服时立即丢弃另一实例占位；非 Folia、停止和无探针画像都无区域 UI', async () => {
    const { rerender } = mount(<MetricsTabSegment instanceId={11} />)
    expect(await screen.findByTestId('observed-region-panel')).toBeVisible()
    rerender(<MetricsTabSegment instanceId={1} />)
    expect(screen.queryByTestId('observed-region-panel')).toBeNull()
    await waitFor(() => expect(document.querySelector('[data-metric-sources]')).not.toBeNull())
    expect(screen.queryByText(/Folia/)).toBeNull()
    for (const id of [3, 10, 30]) {
      rerender(<MetricsTabSegment instanceId={id} />)
      await waitFor(() => expect(client.getQueryData(['instances', id])).toBeDefined())
      expect(screen.queryByText(/Folia/)).toBeNull()
    }
    expect(requests.filter((url) => url.search).map((url) => url.pathname)).toEqual([
      '/api/v1/instances/11/metrics', '/api/v1/instances/1/metrics',
    ])
  })
})
