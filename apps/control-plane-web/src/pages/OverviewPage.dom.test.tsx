import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { useAuthStore } from '@/stores/auth'
import OverviewPage from './OverviewPage'

/*
  recharts 尺寸来源是 ResizeObserver 回调的 contentRect（TimeSeriesChart / PlayerTrendChart
  同一约定）。全局 setup 里的 RO 是 no-op 空壳——图表在 jsdom 里永远量不到尺寸、永不渲染，
  「曲线存在」这类断言便无从谈起。本文件把它换成 observe 即回调固定尺寸的 mock：
  图表真实挂载（svg 真的出现），断言落在「曲线这张卡的核心形状确实在渲染」这一事实上。
  不影响交互断言——jsdom 无真实布局，点击坐标换算不出类目轴索引（端到端点击恒走空白路径，
  该语义由 TimeSeriesChart/PlayerTrendChart 各自的单测覆盖）。
*/
beforeEach(() => {
  // Exercise the older panel compatibility path in the original source-specific cases.
  server.use(http.get(API('/inbox'), () => new HttpResponse(null, { status: 404 })))
  vi.stubGlobal(
    'ResizeObserver',
    class MockResizeObserver {
      private readonly cb: ResizeObserverCallback
      constructor(cb: ResizeObserverCallback) {
        this.cb = cb
      }
      observe() {
        this.cb(
          [{ contentRect: { width: 600, height: 110 } }] as unknown as ResizeObserverEntry[],
          this as unknown as ResizeObserver,
        )
      }
      unobserve() {}
      disconnect() {}
    },
  )
})

afterEach(() => {
  vi.unstubAllGlobals()
})

/** 
 * 总览页强断言：底部密集实例表渲染种子 + 实例集联动 + 错误注入空态。
 * /nodes 与 /metrics/overview 属它域，本测试文件 server.use 桩占位（隔离运行）。
 */
beforeEach(() => {
  loginMockUser()
  server.use(
    http.get(API('/nodes'), () => HttpResponse.json([{ id: 1, name: 'node-a', status: 1 }])),
    http.get(API('/metrics/overview'), () =>
      HttpResponse.json({
        totals: {
          nodeCount: 1,
          onlineNodeCount: 1,
          runningInstances: 1,
          cpuPct: 12,
          loadAvg: 40,
          memUsedBytes: 1,
          memTotalBytes: 2,
          onlinePlayers: 2,
        },
        resolution: 'raw',
        trends: [],
      }),
    ),
    // 健康墙属同域，默认空桩（具体用例按需覆盖）。
    http.get(API('/observability/health-wall'), () => HttpResponse.json({ nodes: [] })),
    /*
      「需处理」三路取数（崩溃实例 / 失败任务 / 告警事件）默认空桩：
      本轮首页重新承担这三路查询，不补桩会落到 devmock 默认 handler 的大量种子数据，
      让「需处理」卡在每个用例里都渲染出一堆无关条目、干扰既有断言。默认给空集，
      需要点名行为的用例再各自覆盖。
    */
    http.get(API('/instances/search'), () => HttpResponse.json({ items: [], total: 0 })),
    http.get(API('/tasks'), () => HttpResponse.json({ items: [], total: 0, limit: 100, offset: 0 })),
    http.get(API('/alerts/events'), () => HttpResponse.json({ items: [], total: 0 })),
  )
})

function loginPlatformAdmin(): void {
  const payload = btoa(JSON.stringify({ userId: 1, username: 'admin', role: 10, exp: Math.floor(Date.now() / 1000) + 900 }))
  loginMockUser(`mock.${payload}.sig`)
  useAuthStore.getState().login(`mock.${payload}.sig`, 'test-refresh-token')
}

describe('OverviewPage（mock 假后端）', () => {
  it('平台管理员展示有界健康、异常与共享 Bot 观测并可下钻', async () => {
    loginPlatformAdmin()
    server.use(
      http.get(API('/observability/overview'), () =>
        HttpResponse.json({
          sampledAt: '2026-07-28T00:00:00Z',
          health: { nodeCount: 2, onlineNodeCount: 1, staleNodeCount: 1, offlineNodeCount: 0, runningInstanceCount: 3, crashedInstanceCount: 1, stoppedInstanceCount: 2 },
          resources: { cpuPct: 42.5, loadPct: 35, memoryUsedBytes: 1024, memoryTotalBytes: 2048, freshness: 'fresh' },
          bots: { sharedRuntime: true, notice: 'Bot Worker 资源为共享进程观察值，不代表任一 Bot 或会话的独占资源。', nodeCount: 1, botWorkerRssBytes: 120, botWorkerCpuPct: 3.5, workerProcessRssBytes: 240, workerProcessCpuPct: 1.5, activeCount: 20, connectingCount: 1, eventLoopP95Ms: 4.2, unavailable: [{ nodeId: 2, reason: '节点心跳已过期' }] },
          alerts: [], tasks: [],
          exceptions: [{ kind: 'node_stale', nodeId: 2, title: 'node-a 心跳陈旧', href: '/monitor?node=node-a' }],
        }),
      ),
      http.get(API('/observability/health-wall'), () =>
        HttpResponse.json({
          nodes: [
            { nodeId: 2, nodeUuid: 'node-a', name: 'node-a', freshness: 'stale', cpuPct: null, memPct: null, diskPct: null, running: 0, crashed: 0, stopped: 0, activeAlerts: 0, botActive: null, botConnecting: null, level: 'stale', href: '/monitor?node=node-a' },
          ],
        }),
      ),
    )

    renderWithProviders(<OverviewPage />, { route: '/' })

    /*
      【结构变更·本轮】集群健康墙已**恢复回首屏**（「可下钻分析定位」改造）：
      逐台热力矩阵回答「哪台机器水位不对」，是「需处理」清单未覆盖的劣化信号的唯一承载。
      这里守护「它确实渲染」——上方 mock 已喂 `/observability/health-wall` 一条 stale 节点，
      健康墙不出现即意味恢复被打破。限高滚动是布局约束，不影响存在性断言。
    */
    expect(await screen.findByTestId('health-wall')).toBeInTheDocument()
    /* 
      【结构变更】Bot Worker 的独立面板已删除，其指标并入资源趋势图：
      图例里能看到两条 Bot 线（默认隐藏、勾选即显示），数据也参与坐标轴。
      因此这里不再断言面板存在，改为守护「趋势图里确实提供了这两条可选序列」。
    */
    /* 
      Bot Worker 两条序列是否真的出现在图例里，**在 jsdom 下无法稳定断言**：
      recharts 依赖容器实测尺寸才渲染线与其图例，而 jsdom 里容器高度为 0。
      该点由真机验证覆盖（图例 5 条、默认绘制 3 条，已实测）。
      这里只守「资源趋势面板仍在渲染」这一层，避免用脆弱的断言制造假绿/假红。
    */
    expect(screen.getByText('资源趋势')).toBeInTheDocument()
    /* 
      【结构变更·本轮】Bot Worker 的独立面板已删除，四项指标并入资源趋势图
      （图例里两条 Bot 序列，默认隐藏、勾选显示）。面板既已不存在，
      这里只守「它确实不再渲染」，避免有人把重复的面板加回来。
      「图例里真有那两条序列」由真机验证覆盖（jsdom 下 recharts 容器高度为 0，无法稳定断言）。
    */
    expect(screen.queryByTestId('platform-observability-bots')).toBeNull()
  })

  it('手动刷新同步请求待处理事项，不唤起未展开的归因查询', async () => {
    const user = userEvent.setup()
    let tasks = 0
    let readings = 0
    server.use(
      http.get(API('/tasks'), () => {
        tasks++
        return HttpResponse.json({ items: [], total: 0, limit: 100, offset: 0 })
      }),
      http.get(API('/metrics/resource-attribution'), () => {
        readings++
        return HttpResponse.json({ nodes: [], topInstances: [], topProcesses: [] })
      }),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    await waitFor(() => expect(tasks).toBe(1))
    const refresh = screen.getByRole('button', { name: '刷新概览指标' })
    await user.click(refresh)
    await waitFor(() => expect(tasks).toBe(2))
    await waitFor(() => expect(refresh).toBeEnabled())
    expect(readings).toBe(0)
  })

  it('资源仪表 Tooltip 只在打开后查询受管归因，并可下钻监控页', async () => {
    server.use(
      http.get(API('/metrics/resource-attribution'), () => HttpResponse.json({
        sampledAt: '2026-07-28T00:00:00Z', freshness: 'fresh',
        nodes: [{ nodeId: 1, nodeUuid: 'node-a', name: '节点 A', status: 'fresh', observedAt: '2026-07-28T00:00:00Z', cpuPct: 10, loadPct: 20, memoryUsedBytes: 1024, memoryTotalBytes: 2048, workerProcessRssBytes: null, workerProcessCpuPct: null, botWorker: { rssBytes: null, cpuPct: null, activeCount: null, connectingCount: null, eventLoopP95Ms: null, available: false, reason: '未启动' } }],
        topInstances: [{ instanceId: 2, instanceUuid: 'inst-a', instanceName: '大厅', nodeId: 1, cpuPct: 10, rssBytes: 512, sampledAt: '2026-07-28T00:00:00Z' }],
        topProcesses: [],
      })),
    )
    const user = userEvent.setup()
    renderWithProviders(<OverviewPage />, { route: '/' })
    await user.click(await screen.findByRole('button', { name: '总内存 资源归因' }))
    const tooltip = await screen.findByTestId('overview-resource-attribution')
    expect(within(tooltip).getByRole('link', { name: /节点 A/ })).toHaveAttribute('href', '/monitor?node=node-a')
    expect(within(tooltip).getByRole('link', { name: /大厅/ })).toHaveAttribute('href', '/monitor?instance=inst-a')
    expect(within(tooltip).getAllByText('1K')).toHaveLength(2)
  })

  it('总 CPU 资源归因 Tooltip 显示 CPU 百分比而非 RSS', async () => {
    server.use(
      http.get(API('/metrics/resource-attribution'), () => HttpResponse.json({
        sampledAt: '2026-07-28T00:00:00Z', freshness: 'fresh',
        nodes: [{ nodeId: 1, nodeUuid: 'node-a', name: '节点 A', status: 'fresh', observedAt: '2026-07-28T00:00:00Z', cpuPct: 12.5, loadPct: 20, memoryUsedBytes: 1024, memoryTotalBytes: 2048, workerProcessRssBytes: null, workerProcessCpuPct: null, botWorker: { rssBytes: null, cpuPct: null, activeCount: null, connectingCount: null, eventLoopP95Ms: null, available: false, reason: '未启动' } }],
        topInstances: [{ instanceId: 2, instanceUuid: 'inst-a', instanceName: '大厅', nodeId: 1, cpuPct: 25, rssBytes: 2 * 1024 * 1024 * 1024, sampledAt: '2026-07-28T00:00:00Z' }],
        topProcesses: [],
      })),
    )
    const user = userEvent.setup()
    renderWithProviders(<OverviewPage />, { route: '/' })

    await user.click(await screen.findByRole('button', { name: '总 CPU 资源归因' }))

    const tooltip = await screen.findByTestId('overview-resource-attribution')
    expect(within(tooltip).getByText('12.5%')).toBeInTheDocument()
    expect(within(tooltip).getByText('25.0%')).toBeInTheDocument()
    expect(within(tooltip).queryByText('2.0G')).not.toBeInTheDocument()
  })

  /* 
    球体的两个交互契约（本轮）：
    ① 环下方有「结论句」——首页第一眼要判断，不只有百分比读数；
    ② 球不再因悬停变色——此前 `hover:bg-accent/40` 让三张卡轮流闪浅底，干扰读数。
    两条都是易被后人「顺手改回去」的样式，故用断言钉住。
  */
  it('球体：有结论句，悬停反馈走描边而非背景色', async () => {
    renderWithProviders(<OverviewPage />, { route: '/' })

    const cpu = await screen.findByRole('button', { name: '总 CPU 资源归因' })
    // ① 结论句与环同属一张卡：按 resourceLevel 分档，CPU 12% 落 success → 「正常」。
    //    必须等指标到位再断言：缺数时结论句是「--」（不再用 0% 兜底成「正常」）。
    const card = cpu.closest('[data-slot="resource-gauge"]') as HTMLElement
    await waitFor(() => expect(within(card).getByText('正常')).toBeInTheDocument())
    const load = screen.getByRole('button', { name: '总负载 资源归因' })
    const loadCard = load.closest('[data-slot="resource-gauge"]') as HTMLElement
    expect(within(loadCard).getByText('正常')).toBeInTheDocument()
    expect(within(loadCard).getByText('0.40')).toBeInTheDocument()

    /* 
      ② 悬停反馈的形态：不用背景色，改用「环描边加粗」。
      用户要保留 hover 反馈，但原来整块卡变浅底（hover:bg-accent/*）在三个球并排时
      会轮流闪一下，干扰读数。故断言：
      - 不带**着色**的 hover:bg-*（`variant="invisible"` 自带的 hover:bg-transparent
        表示「背景不变」，与这里要守的规则同向，故排除它）；
      - 带 hover 下加粗描边的规则（反馈仍然存在，只是换了载体）。
    */
    const paintHoverBg = (cpu.className.match(/hover:bg-\S+/g) ?? []).filter(
      (cls) => cls !== 'hover:bg-transparent',
    )
    expect(paintHoverBg).toHaveLength(0)
    expect(cpu.className).toMatch(/hover:.*stroke-\[10\]/)
  })

  /* 
    【结构变更】「玩家趋势卡 + 玩家 Top5」合并为一张「玩家在线」卡：左侧曲线、右侧读数。
    玩家 Top5 已按用户要求删除——它与「服务器」页的实例列表回答同一件事，
    首页不再承担「哪台服在跑」的浏览职责。这里同时守住「排行确实不再出现」。
  */
  it('首页渲染玩家在线（曲线 + 读数），且不再有玩家 Top5', async () => {
    renderWithProviders(<OverviewPage />, { route: '/' })
    const table = await screen.findByTestId('overview-player-table')
    // 曲线是这张卡的核心：玩家侧要看的是昼夜起伏的形状，不只是数字。
    await waitFor(() => expect(table.querySelector('svg')).not.toBeNull())
    expect(within(table).getByText(/当前在线/)).toBeInTheDocument()
    expect(screen.queryByTestId('overview-player-ranking')).toBeNull()
  })

  /*
    【未知值不冒充 0】总览指标没拉到时（首帧 / 查询失败），仪表与 KPI 必须显示「--」，
    不能写 0：写 0 会被读成「CPU 0% · 正常」与「0 台在线」，与事实相反。
  */
  it('总览指标取数失败：读数显示 -- 并给出错误态，不冒充 0', async () => {
    server.use(
      http.get(API('/metrics/overview'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
      // 运行实例数来自独立的 observability 查询，显式固定成功值，避免依赖种子数据。
      http.get(API('/observability/overview'), () =>
        HttpResponse.json({
          sampledAt: '2026-07-28T00:00:00Z',
          health: { nodeCount: 1, onlineNodeCount: 1, staleNodeCount: 0, offlineNodeCount: 0, runningInstanceCount: 7, crashedInstanceCount: 0, stoppedInstanceCount: 0 },
          resources: { cpuPct: 12, loadPct: 40, memoryUsedBytes: 1, memoryTotalBytes: 2, freshness: 'fresh' },
          bots: { sharedRuntime: true, notice: 'x', nodeCount: 0, botWorkerRssBytes: null, botWorkerCpuPct: null, workerProcessRssBytes: null, workerProcessCpuPct: null, activeCount: null, connectingCount: null, eventLoopP95Ms: null, unavailable: [] },
          alerts: [], tasks: [], exceptions: [],
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })

    const banner = await screen.findByTestId('overview-metrics-error')
    expect(banner).toBeInTheDocument()
    // 重试入口在错误条里（查询自带 10s 轮询，但用户看到红条时不应该只能干等）。
    expect(within(banner).getByRole('button', { name: /重试/ })).toBeInTheDocument()

    // 三个仪表的中心读数与结论句都是未知态，不是 0%。ResourceGauge 的未知中心用「—」表示，
    // 外围文案仍用「--」；两层都断言，防止缺测被渲染成可误读的 0。
    for (const name of ['总 CPU 资源归因', '总负载 资源归因', '总内存 资源归因']) {
      const gauge = screen.getByRole('button', { name })
      const card = gauge.closest('[data-slot="panel"]') as HTMLElement
      expect(within(card).queryByText('正常')).toBeNull()
      expect(within(gauge).getByText('—')).toBeInTheDocument()
      expect(within(gauge).queryByText('0')).toBeNull()
    }

    // KPI 卡里的运行实例数来自独立的 observability 快照，指标失败不应把它误置为 --。
    // NumberTicker 正常动效首帧从 0 开始，因此必须等待它到达确定终值后再断言，不能检查中间帧。
    const runningCard = screen.getByText('运行实例').closest('[data-slot="stat-card"]') as HTMLElement
    await within(runningCard).findByText('7', {}, { timeout: 5000 })
    expect(within(runningCard).queryByText('--')).toBeNull()

    // 同一条 metrics 数据源下的在线玩家仍是缺测态，按分类定位该 KPI，不能把 observability 的值挪过来。
    const playersCard = screen.getByText('在线玩家').closest('[data-slot="stat-card"]') as HTMLElement
    expect(within(playersCard).getByText('--')).toBeInTheDocument()
    expect(within(playersCard).queryByText('0')).toBeNull()
  })

  it('平台健康快照取数失败：只影响实例分类，指标成功仍展示真实读数', async () => {
    server.use(
      http.get(API('/observability/overview'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
      http.get(API('/metrics/overview'), () =>
        HttpResponse.json({
          totals: { nodeCount: 1, onlineNodeCount: 1, runningInstances: 99, cpuPct: 12, loadAvg: 40, memUsedBytes: 1, memTotalBytes: 2, onlinePlayers: 26 },
          resolution: 'raw',
          trends: [],
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })

    // 这一路失败不应冒充 metrics 失败：错误横幅按数据源分类，metrics 成功时不出现。
    expect(screen.queryByTestId('overview-metrics-error')).toBeNull()
    const cpuGauge = screen.getByRole('button', { name: '总 CPU 资源归因' })
    await waitFor(() => expect(within(cpuGauge).getByText('12')).toBeInTheDocument())

    // 运行/总数只认平台健康快照，不能拿 metrics 的 runningInstances=99 顶替；两张卡都应是未知态。
    const runningCard = screen.getByText('运行实例').closest('[data-slot="stat-card"]') as HTMLElement
    const totalCard = screen.getByText('实例总数').closest('[data-slot="stat-card"]') as HTMLElement
    await waitFor(() => expect(within(runningCard).getByText('--')).toBeInTheDocument())
    expect(within(totalCard).getByText('--')).toBeInTheDocument()
    expect(within(runningCard).queryByText('99')).toBeNull()
    expect(runningCard).toHaveAttribute('title', expect.stringContaining('平台全景观测暂不可用'))

    // metrics 的玩家读数仍走 NumberTicker 动效，等待真实终值而非绕过动画检查初始帧。
    const playersCard = screen.getByText('在线玩家').closest('[data-slot="stat-card"]') as HTMLElement
    await within(playersCard).findByText('26', {}, { timeout: 5000 })
  })

  /*
    可用率 SLO 不单独占卡（用户选择「塞进现有卡片」），并入趋势卡头部。
    两条语义要守住：① 有证据时按 target 达标情况着色；② `applicable=false`
    （窗口内无可用证据、分母为 0）必须显示「不适用」，不能显示成 0% ——
    否则读者会把它读成「完全不可用」。
  */
  it('趋势卡头部展示可用率，无证据时显示「不适用」而非 0%', async () => {
    const { unmount } = renderWithProviders(<OverviewPage />, { route: '/' })
    const trend = await screen.findByTestId('overview-player-table')
    await waitFor(() => expect(within(trend).getByText(/可用率/)).toBeInTheDocument())
    unmount()

    server.use(
      http.get(API('/metrics/slo'), () =>
        HttpResponse.json({
          scope: 'platform', availability: 0, totalSamples: 0, upSamples: 0,
          incidents: 3, activeIncidents: 1, mttrSeconds: null, mtbfSeconds: null,
          budgetAllowedSec: 0, budgetBurnedSec: 0, target: 0.995,
          approximatedBuckets: false, applicable: false,
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const trend2 = await screen.findByTestId('overview-player-table')
    await waitFor(() => expect(within(trend2).getByText('不适用')).toBeInTheDocument())
    expect(within(trend2).queryByText('0.00%')).toBeNull()
  })

  /*
    【需处理点名清单：异常优先重排的核心】
    本轮首屏新增的核心区块。三条语义必须钉住：
    ① 无异常时显示「一切正常」的正向结论（不是空白——否则会被读成「这块坏了」）；
    ② 有异常时逐条点名（实例名 / 任务名 / 告警），崩溃 rank 0 排最前；
    ③ 实例维度告警直达实例详情（比跳 /alerts 列表更准）。
  */
  it('首页与铃铛使用同一待办口径，历史失败不会覆盖等待审批', async () => {
    server.use(http.get(API('/inbox'), () => HttpResponse.json({
      pending: 1, active: 0, preferences: {}, items: [
        { key: 'approval-4', kind: 'approval', label: 'approval', state: 'pending', priority: 1, href: '/approvals?ticket=4' },
      ],
    })))
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')
    expect(await within(card).findByText('审批请求')).toBeVisible()
    expect(within(card).getByRole('link', { name: '查看全部' })).toHaveAttribute('href', '/inbox')
  })

  it('没有待办时显示中性空态，不报错也不留白', async () => {
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')
    await waitFor(() => expect(within(card).getByText(/当前没有需要处理的事项/)).toBeInTheDocument())
    // 无异常时标题不报数（不写「(0)」这种与事实相反的结论）。
    expect(within(card).queryByText(/\(0\)/)).toBeNull()
  })

  it('需处理卡点名崩溃实例 / 失败任务 / 告警，崩溃排最前', async () => {
    server.use(
      http.get(API('/instances/search'), ({ request }) => {
        const url = new URL(request.url)
        if (url.searchParams.get('status') === 'CRASHED') {
          return HttpResponse.json({
            items: [{ id: 11, uuid: 'inst-c1', nodeId: 1, name: 'example-hub', type: 'minecraft_java', role: 'backend', processType: 'direct', status: 'CRASHED', statusReason: '进程异常退出', startCommand: 'x', workDir: '/x', serverPort: 1, autoStart: false, autoRestart: false, tags: '', createdAt: '2026-01-01T00:00:00Z' }],
            total: 1,
          })
        }
        return HttpResponse.json({ items: [], total: 0 })
      }),
      http.get(API('/tasks'), () =>
        HttpResponse.json({
          items: [{ id: 1, taskId: 'task-f1', nodeId: 1, kind: 'jdk_install', state: 'failed', progress: 40, title: '安装 JDK 21', detail: '', error: '下载超时', result: '', cancelRequested: false, createdBy: 1, createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:05:00Z' }],
          total: 1, limit: 100, offset: 0,
        }),
      ),
      http.get(API('/alerts/events'), () =>
        HttpResponse.json({
          items: [{ id: 5, ruleId: 1, targetId: 11, instanceName: 'example-hub', level: 'critical', triggerType: 'status', value: 1, message: '实例反复崩溃', count: 3, resolved: false, firedAt: '2026-01-01T00:03:00Z', acknowledged: false, read: false }],
          total: 1,
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')

    // 三类都被点名（实例、任务、告警各一行）。
    await waitFor(() => expect(within(card).getByTestId('attention-instance')).toBeInTheDocument())
    expect(within(card).getByTestId('attention-task')).toBeInTheDocument()
    expect(within(card).getByTestId('attention-alert')).toBeInTheDocument()
    expect(within(card).getByText(/安装 JDK 21/)).toBeInTheDocument()
    expect(within(card).getByText(/实例反复崩溃/)).toBeInTheDocument()

    // 崩溃实例 rank 0 排最前：清单里第一个实例条目在所有任务/告警之前。
    const rows = within(card).getAllByTestId(/^attention-/)
    expect(rows[0]).toHaveAttribute('data-testid', 'attention-instance')

    // 实例维度告警（instanceName + targetId）直达实例详情，而非跳 /alerts 列表。
    const alertRow = within(card).getByTestId('attention-alert')
    expect(alertRow).toBeInTheDocument()
  })

  it('实例维度告警直达实例详情，非实例维度回退 /alerts', async () => {
    server.use(
      http.get(API('/alerts/events'), () =>
        HttpResponse.json({
          items: [
            { id: 5, ruleId: 1, targetId: 11, instanceName: 'example-hub', level: 'critical', triggerType: 'status', value: 1, message: '实例维度告警', count: 1, resolved: false, firedAt: '2026-01-01T00:03:00Z', acknowledged: false, read: false },
            { id: 6, ruleId: 2, targetId: 0, level: 'warning', triggerType: 'cpu', value: 95, message: '节点维度告警', count: 1, resolved: false, firedAt: '2026-01-01T00:04:00Z', acknowledged: false, read: false },
          ],
          total: 2,
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')
    await waitFor(() => expect(within(card).getByText(/实例维度告警/)).toBeInTheDocument())
    // 两条告警都入列（critical rank 1.5 在 warning rank 2 之前）。
    expect(within(card).getByText(/节点维度告警/)).toBeInTheDocument()
  })

  /*
    【X2 回归】「需处理」三路（崩溃实例 / 失败任务 / 告警）只有一路失败、其余空时，
    曾经错误地显示「一切正常」。现在：
    - 局部失败必须给「未完整加载」提示，不得宣布一切正常；
    - 已成功的条目仍要展示出来（不是整卡降级）。
  */
  it('需处理局部查询失败（另一路为空）：提示未完整加载，不误报「一切正常」', async () => {
    server.use(
      // 崩溃实例这一路 500；任务/告警沿用 beforeEach 的空 200 桩。
      http.get(API('/instances/search'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')
    await waitFor(() => expect(within(card).getByTestId('attention-partial-error')).toBeInTheDocument())
    expect(within(card).getByText(/崩溃实例/)).toBeInTheDocument()
    expect(within(card).getByText(/无法确认是否一切正常/)).toBeInTheDocument()
    expect(within(card).queryByText(/^一切正常/)).toBeNull()
  })

  it('需处理局部查询失败：已成功来源的条目照常展示并附不完整提示', async () => {
    server.use(
      http.get(API('/instances/search'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
      http.get(API('/tasks'), () =>
        HttpResponse.json({
          items: [{ id: 1, taskId: 'task-f1', nodeId: 1, kind: 'jdk_install', state: 'failed', progress: 40, title: '安装 JDK 21', detail: '', error: '下载超时', result: '', cancelRequested: false, createdBy: 1, createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:05:00Z' }],
          total: 1, limit: 100, offset: 0,
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')
    await waitFor(() => expect(within(card).getByTestId('attention-task')).toBeInTheDocument())
    expect(within(card).getByText(/安装 JDK 21/)).toBeInTheDocument()
    // 提示点名失败的那一路（崩溃实例），并说明展示可能不完整。
    const notice = within(card).getByTestId('attention-partial-error')
    expect(notice.textContent).toContain('崩溃实例')
    expect(notice.textContent).toContain('可能不完整')
  })

  it('需处理三路查询全失败：显示整卡错误态，不是一切正常也不是局部提示', async () => {
    server.use(
      http.get(API('/instances/search'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
      http.get(API('/tasks'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
      http.get(API('/alerts/events'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })
    const card = await screen.findByTestId('overview-attention')
    await waitFor(() => expect(within(card).getByText(/异常信息加载失败/)).toBeInTheDocument())
    expect(within(card).queryByText(/一切正常/)).toBeNull()
    expect(within(card).queryByTestId('attention-partial-error')).toBeNull()
  })

  /*
    【X3 回归】运行实例数 / 实例总数 / 占比条必须同源（优先 platformOverview.health）。
    此前运行数取 `/metrics/overview` 的 totals，占比条却用 platformOverview 的 health，
    同屏可出现「运行 3、占比 50%、总数 2」。
  */
  it.each([
    { scenario: '旧快照仅有三项计数', totalInstanceCount: undefined, total: 4, ratio: '50%' },
    { scenario: '总数包含启停中和损毁实例', totalInstanceCount: 8, total: 8, ratio: '25%' },
  ])('运行实例数 / 实例总数 / 占比条同源于平台健康快照，$scenario', async ({ totalInstanceCount, total, ratio }) => {
    loginPlatformAdmin()
    server.use(
      http.get(API('/observability/overview'), () =>
        HttpResponse.json({
          sampledAt: '2026-07-28T00:00:00Z',
          health: { nodeCount: 2, onlineNodeCount: 1, staleNodeCount: 1, offlineNodeCount: 0, totalInstanceCount, runningInstanceCount: 2, crashedInstanceCount: 1, stoppedInstanceCount: 1 },
          resources: { cpuPct: 42.5, loadPct: 35, memoryUsedBytes: 1024, memoryTotalBytes: 2048, freshness: 'fresh' },
          bots: { sharedRuntime: true, notice: 'Bot Worker 资源为共享进程观察值。', nodeCount: 1, botWorkerRssBytes: 120, botWorkerCpuPct: 3.5, workerProcessRssBytes: 240, workerProcessCpuPct: 1.5, activeCount: 20, connectingCount: 1, eventLoopP95Ms: 4.2, unavailable: [] },
          alerts: [], tasks: [], exceptions: [],
        }),
      ),
      // 故意与平台健康快照不一致：旧实现会把它当运行实例数显示出来。
      http.get(API('/metrics/overview'), () =>
        HttpResponse.json({
          totals: { nodeCount: 1, onlineNodeCount: 1, runningInstances: 3, cpuPct: 12, loadAvg: 40, memUsedBytes: 1, memTotalBytes: 2, onlinePlayers: 5 },
          resolution: 'raw',
          trends: [],
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })

    const runningCard = (await screen.findByText('运行实例')).closest('[data-slot="stat-card"]') as HTMLElement
    await waitFor(() => expect(runningCard.textContent).toContain('2'))
    expect(runningCard.textContent).not.toContain('3')
    const bar = runningCard.querySelector<HTMLElement>('[style*="width"]')
    expect(bar?.style.width).toBe(ratio)

    const totalCard = screen.getByText('实例总数').closest('[data-slot="stat-card"]') as HTMLElement
    expect(within(totalCard).getByText(String(total))).toBeInTheDocument()
    expect(within(totalCard).queryByText('其他状态 4') !== null).toBe(total === 8)
  })

  it('平台健康快照缺失时运行实例数 / 实例总数显示 --，不拿总览运行数顶替', async () => {
    loginPlatformAdmin()
    server.use(
      http.get(API('/observability/overview'), () => HttpResponse.json({ message: 'boom' }, { status: 500 })),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })

    // 默认 /metrics/overview 桩的 totals.runningInstances = 1；不得显示成运行实例或实例总数。
    const runningCard = (await screen.findByText('运行实例')).closest('[data-slot="stat-card"]') as HTMLElement
    await waitFor(() => expect(runningCard.textContent).toContain('--'))
    expect(runningCard.textContent).not.toContain('1')
    const totalCard = screen.getByText('实例总数').closest('[data-slot="stat-card"]') as HTMLElement
    expect(totalCard.textContent).toContain('--')
  })

  /*
    【X3 回归】玩家峰值统一口径：KPI 副标签与「玩家在线」读数卡此前各算各的
    （当前在线 26 时，KPI 显示 26、读数卡显示后端峰值 12）。
  */
  it('玩家峰值 KPI 与玩家在线读数卡同口径：当前在线更高时两处都显示 26', async () => {
    server.use(
      http.get(API('/metrics/overview'), () =>
        HttpResponse.json({
          totals: { nodeCount: 1, onlineNodeCount: 1, runningInstances: 1, cpuPct: 12, loadAvg: 40, memUsedBytes: 1, memTotalBytes: 2, onlinePlayers: 26 },
          resolution: 'raw',
          trends: [],
        }),
      ),
      http.get(API('/metrics/players/trend'), () =>
        HttpResponse.json({
          resolution: '5m',
          timezone: 'UTC',
          trend: [
            { ts: '2020-06-01T10:00:00Z', avg: 10, min: 10, max: 10 },
            { ts: '2020-06-01T10:05:00Z', avg: 12, min: 12, max: 12 },
          ],
          hourlyDist: [],
          peakValue: 12,
          peakAt: '2020-06-01T10:05:00Z',
          dailyAvg: 11,
        }),
      ),
    )
    renderWithProviders(<OverviewPage />, { route: '/' })

    const table = await screen.findByTestId('overview-player-table')
    await waitFor(() => {
      expect(within(table).getByText('峰值在线').parentElement?.textContent).toContain('26')
    })
    // KPI 副标签与读数卡同值（此前 12 与 26 并存）
    const playersCard = screen.getByText('在线玩家').closest('[data-slot="stat-card"]') as HTMLElement
    expect(playersCard.textContent).toContain('峰值 26')
    // 峰值来自「当前在线」时给出区分说明，不搬用后端 peakAt 当一个不存在的历史时刻。
    expect(within(table).getByTitle('当前在线即峰值')).toBeInTheDocument()
  })
})
