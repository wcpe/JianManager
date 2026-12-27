import { describe, it, expect, beforeEach, vi } from 'vitest'
import { createElement } from 'react'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { useAuthStore } from '@/stores/auth'
import OverviewPage from './OverviewPage'

/*
  X1 / X4 回归：趋势桶点击钻取的时间换算与展示，以及快照浮层的高度约束结构。

  【为什么在这里 mock 图表】
  jsdom 没有真实布局，recharts 的点击无法把像素坐标换算成类目轴索引（activeLabel 恒为
  undefined），拿不到「用户点了哪个桶」。两处图表（玩家 AreaChart / 资源 LineChart）都改成
  一个按钮，点击即把「被点中的桶 ts」交给真实的 onClickTs——之后的状态更新、请求参数、
  面板展示全部走生产代码，只有事件来源是模拟的。

  【要锁死的行为】
  ① 点击已结束的桶 → `/metrics/cluster-snapshot?at=` 是「桶结束前 1ns」，不是桶起点；
     玩家趋势（5m 桶）与资源趋势（raw 桶）两处都要正确；
  ② 桶尚未结束时上界截到当前时间，绝不越界读出未来样本；
  ③ 面板头部显示「桶区间 + 取桶内最后样本」，不把查询上界当选中时刻；
  ④ 浮层同时约束上/下边（高度受容器限制），内容区自己滚动，整页不被撑高。
*/

/**
 * 捕获的图表 props：仅用于把点击事件接到真实的 onClickTs 上。
 * 用 vi.mock 的模块工厂渲染按钮；工厂内不能引用外部变量，故两个 mock 各自闭合实现。
 */
vi.mock('@/components/views/overview/PlayerTrendChart', () => ({
  PlayerTrendChart: ({
    points,
    onClickTs,
  }: {
    points: { ts: string }[]
    onClickTs?: (ts: string | null) => void
  }) =>
    createElement(
      'button',
      {
        type: 'button',
        'data-testid': 'mock-player-chart',
        'data-points': points.length,
        onClick: () => onClickTs?.(points[points.length - 1]?.ts ?? null),
      },
      'mock-player-chart',
    ),
}))

vi.mock('@jianmanager/ui/charts/TimeSeriesChart', () => ({
  TimeSeriesChart: ({
    series,
    onClickTs,
  }: {
    series: { points: { ts: string }[] }[]
    onClickTs?: (ts: string | null) => void
  }) =>
    createElement(
      'button',
      {
        type: 'button',
        'data-testid': 'mock-resource-chart',
        // 数据未到位时 series 为空：把点数暴露到 DOM，便于测试等到取数完成后才点击。
        'data-points': String(series[0]?.points.length ?? 0),
        onClick: () => onClickTs?.(series[0]?.points[0]?.ts ?? null),
      },
      'mock-resource-chart',
    ),
}))

/** 捕获到的 cluster-snapshot 请求的 at 参数（按请求顺序）。 */
const snapshotAts: string[] = []

function loginPlatformAdmin(): void {
  const payload = btoa(JSON.stringify({ userId: 1, username: 'admin', role: 10, exp: Math.floor(Date.now() / 1000) + 900 }))
  loginMockUser(`mock.${payload}.sig`)
  useAuthStore.getState().login(`mock.${payload}.sig`, 'test-refresh-token')
}

/** 最小的观测总览响应（平台管理员可见；KPI/观测区不报错即可）。 */
function observabilityOverview() {
  return {
    sampledAt: '2020-06-01T10:00:00Z',
    health: { nodeCount: 1, onlineNodeCount: 1, staleNodeCount: 0, offlineNodeCount: 0, runningInstanceCount: 1, crashedInstanceCount: 0, stoppedInstanceCount: 0 },
    resources: { cpuPct: 10, loadPct: 5, memoryUsedBytes: 1024, memoryTotalBytes: 2048, freshness: 'fresh' },
    bots: { sharedRuntime: true, notice: 'x', nodeCount: 1, botWorkerRssBytes: null, botWorkerCpuPct: null, workerProcessRssBytes: null, workerProcessCpuPct: null, activeCount: null, connectingCount: null, eventLoopP95Ms: null, unavailable: [] },
    alerts: [],
    tasks: [],
    exceptions: [],
  }
}

/** 直接构造一个「桶」为 5 分钟的玩家趋势响应（点按时间升序）。 */
function playerTrendResponse(tsList: string[], resolution = '5m') {
  return {
    resolution,
    timezone: 'UTC',
    trend: tsList.map((ts) => ({ ts, avg: 12, min: 12, max: 12 })),
    hourlyDist: [],
    peakValue: 12,
    peakAt: tsList[tsList.length - 1] ?? null,
    dailyAvg: 12,
  }
}

/** 直接构造一个「桶」为 raw（1 分钟）的总览响应（单个指标序列即可触发资源图点击）。 */
function overviewResponse(tsList: string[], resolution = 'raw') {
  return {
    totals: { nodeCount: 1, onlineNodeCount: 1, runningInstances: 1, cpuPct: 10, loadAvg: 5, memUsedBytes: 1, memTotalBytes: 2, onlinePlayers: 3 },
    resolution,
    trends: [
      { metricKey: 'node_cpu_pct', unit: '%', points: tsList.map((ts) => ({ ts, avg: 30, min: 30, max: 30 })) },
    ],
  }
}

/** 36 个节点的快照响应（复现 1440×900、36 节点时浮层内容很长把整页撑高的现场）。 */
function snapshotResponseWithNodes(count: number) {
  return {
    at: '2020-06-01T10:05:00Z',
    nodes: Array.from({ length: count }, (_, i) => ({
      nodeUuid: `node-${i}`,
      nodeName: `节点 ${i}`,
      cpuPct: 10 + i,
      loadPct: 1,
      memUsedBytes: 1024,
      memTotalBytes: 2048,
      sampledAt: '2020-06-01T10:04:00Z',
    })),
    topProcesses: [],
    burningAlerts: [],
    playerInstances: [],
  }
}

beforeEach(() => {
  snapshotAts.length = 0
  loginPlatformAdmin()
  server.use(
    http.get(API('/nodes'), () => HttpResponse.json([{ id: 1, name: 'node-a', status: 1 }])),
    http.get(API('/metrics/overview'), () => HttpResponse.json(overviewResponse(['2020-06-01T10:00:00Z', '2020-06-01T10:01:00Z']))),
    http.get(API('/metrics/players/trend'), () =>
      HttpResponse.json(playerTrendResponse(['2020-06-01T10:00:00Z', '2020-06-01T10:05:00Z'])),
    ),
    http.get(API('/observability/overview'), () => HttpResponse.json(observabilityOverview())),
    http.get(API('/observability/health-wall'), () => HttpResponse.json({ nodes: [] })),
    http.get(API('/instances/search'), () => HttpResponse.json({ items: [], total: 0 })),
    http.get(API('/tasks'), () => HttpResponse.json({ items: [], total: 0, limit: 100, offset: 0 })),
    http.get(API('/alerts/events'), () => HttpResponse.json({ items: [], total: 0 })),
    http.get(API('/metrics/cluster-snapshot'), ({ request }) => {
      snapshotAts.push(new URL(request.url).searchParams.get('at') ?? '')
      return HttpResponse.json(snapshotResponseWithNodes(0))
    }),
  )
})

/** 等图表 mock 就位并点击它。 */
async function clickPlayerChart() {
  // 首屏异步加载图表模块，且趋势数据可能晚于容器就绪。只点击已有采样点的图表。
  const chart = await screen.findByTestId('mock-player-chart', {}, { timeout: 5000 })
  await waitFor(() => expect(Number(chart.getAttribute('data-points'))).toBeGreaterThan(0))
  fireEvent.click(chart)
}

describe('趋势桶钻取时间换算（X1）', () => {
  it('玩家趋势（5m 桶）：请求 at = 桶结束前 1ns，而不是桶起点', async () => {
    renderWithProviders(<OverviewPage />, { route: '/' })
    await clickPlayerChart()

    await waitFor(() => expect(snapshotAts).toHaveLength(1))
    // 最后一个点是 10:05 的 5 分钟桶 → 上界 10:09:59.999999999Z
    expect(snapshotAts[0]).toBe('2020-06-01T10:09:59.999999999Z')
    expect(snapshotAts[0]).not.toBe('2020-06-01T10:05:00.000Z')

    const panel = await screen.findByTestId('overview-snapshot-panel')
    // 面板头部显示「桶区间 + 取桶内最后样本」，不把查询上界当成选中时刻。
    const label = within(panel).getByTestId('snapshot-at-label')
    expect(label).toHaveAttribute('data-at', '2020-06-01T10:09:59.999999999Z')
    expect(label.textContent).toContain(new Date('2020-06-01T10:05:00Z').toLocaleString())
    expect(within(panel).getByTestId('snapshot-bucket-hint').textContent).toContain('取该桶内最后一条样本')
  })

  it('资源趋势（raw 桶）：请求 at = 1 分钟桶结束前 1ns', async () => {
    server.use(
      http.get(API('/metrics/overview'), () =>
        HttpResponse.json(overviewResponse(['2020-06-01T10:00:00Z', '2020-06-01T10:01:00Z'], 'raw')),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const chart = await screen.findByTestId('mock-resource-chart')
    // 资源图容器先于数据渲染（series 空）：等 /metrics/overview 取数到位再点，才点得到桶。
    await waitFor(() => expect(chart.getAttribute('data-points')).toBe('2'))
    fireEvent.click(chart)

    await waitFor(() => expect(snapshotAts).toHaveLength(1))
    expect(snapshotAts[0]).toBe('2020-06-01T10:00:59.999999999Z')

    const label = await screen.findByTestId('snapshot-at-label')
    expect(label).toHaveAttribute('data-at', '2020-06-01T10:00:59.999999999Z')
    expect(label.textContent).toContain(new Date('2020-06-01T10:00:00Z').toLocaleString())
    expect(screen.getByTestId('snapshot-bucket-hint').textContent).toContain('取该桶内最后一条样本')
  })

  it('桶尚未结束：上界截到当前时间，不把未来样本读出来', async () => {
    const fixedNow = Date.parse('2020-06-01T10:05:30.500Z')
    server.use(
      http.get(API('/metrics/players/trend'), () =>
        HttpResponse.json(playerTrendResponse(['2020-06-01T10:04:00Z', '2020-06-01T10:05:00Z'], 'raw')),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })

    // 先等图表数据就位，再固定 Date.now 并点击——把「现在」钉在桶进行中
    // （10:05:30.500Z，raw 桶在 10:06:00 结束）。
    const chart = await screen.findByTestId('mock-player-chart')
    const nowSpy = vi.spyOn(Date, 'now').mockReturnValue(fixedNow)
    fireEvent.click(chart)
    nowSpy.mockRestore()

    await waitFor(() => expect(snapshotAts).toHaveLength(1))
    // 10:05 的 raw 桶尚未结束 → 上界 = 当前时间，而不是 10:05:59.999999999Z（更不是下一桶）
    expect(snapshotAts[0]).toBe('2020-06-01T10:05:30.500Z')
    expect(Date.parse(snapshotAts[0])).toBeLessThanOrEqual(fixedNow)
  })
})

describe('快照浮层高度约束（X4）', () => {
  it('36 个节点时：浮层同时约束上下边，列表在面板内滚动而不是把整页撑高', async () => {
    server.use(
      http.get(API('/metrics/cluster-snapshot'), ({ request }) => {
        snapshotAts.push(new URL(request.url).searchParams.get('at') ?? '')
        return HttpResponse.json(snapshotResponseWithNodes(36))
      }),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    await clickPlayerChart()

    const overlay = await screen.findByTestId('overview-snapshot-overlay')
    /*
      绝对定位父级必须有**确定高度**，子元素的 max-h-full 才有参照：
      top-2 + bottom-2 把浮层夹在趋势图容器内；若只有 top-2（旧实现），
      父级高度是 auto → max-h-full 解析为 none → 36 个节点把浮层/整页撑到约 1626px。
    */
    expect(overlay.className).toMatch(/(^|\s)top-2(\s|$)/)
    expect(overlay.className).toMatch(/(^|\s)bottom-2(\s|$)/)

    const panel = screen.getByTestId('overview-snapshot-panel')
    expect(panel.className).toContain('max-h-full')
    expect(panel.className).toContain('flex-col')
    expect(panel.className).toContain('overflow-hidden')

    const scroller = screen.getByTestId('overview-snapshot-scroll')
    expect(scroller.className).toContain('min-h-0')
    expect(scroller.className).toContain('flex-1')
    expect(scroller.className).toContain('overflow-y-auto')

    // 36 个节点全部渲染在滚动内容区内（可访问，但不会把外框撑高）。
    await waitFor(() => expect(within(scroller).getAllByRole('listitem')).toHaveLength(36))
  })
})
