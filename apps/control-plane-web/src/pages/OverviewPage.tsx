// 视图已回迁应用侧（迁包已撤销）；本层只做取数、两处受控状态（时间窗 / 归因 Tooltip）与两处接线（健康墙、链接）。
import { useInbox } from '@/api/inbox'
import { isAxiosError } from 'axios'
import type { AttentionEntry } from '@/lib/console/attention'
import { useDeferredValue, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { useNodes } from '@/api/nodes'
import { useMetricOverview, usePlatformObservabilityOverview, useResourceAttribution, usePlayerTrend, useSLO } from '@/api/metrics'
import { useSearchInstances } from '@/api/instances'
import { useTasks } from '@/api/tasks'
import { useAlertEvents } from '@/api/alerts'
import { HealthWall } from '@/components/nodes/HealthWall'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { buildAttentionEntries, type AttentionSourceKind } from '@/lib/console/attention'
import { STAT_POPOVER_MAX_ROWS } from '@/components/views/console/ClusterBadges'
import { useTranslation } from 'react-i18next'
import type { MetricRange } from '@jianmanager/ui'
import { OverviewPageView } from '@/components/views/overview/OverviewPageView'
import type { GaugeSelection } from '@/components/views/overview/GaugeAttributionTooltip'

/** 
 * 概览页容器：六个查询、平台观测区权限判定、两处受控状态与三处接线都在这里决定，
 * 仪表盘、三张聚合卡、三张平台卡、趋势图与密集实例表交共享视图。
 *
 * 受控状态归属：`range` 与 `activeGauge` 归容器——前者是全部指标查询的查询键，后者既决定
 * 是否发起归因请求（`enabled`）又决定该请求的排序口径（`activeGauge?.gauge === 'memory' ? 'memory' : 'cpu'`），
 * 两者都属取数口径；实例表的虚拟窗口、Tooltip 的键盘交互则是纯 UI 状态，留包内视图。
 * 保留同路径默认导出，路由表（`ROUTE_CHUNKS['/']`）与既有用例无需改动。
 */
export default function OverviewPage() {
  const [range, setRange] = useState<MetricRange>('24h')
  const navigate = useNavigate()
  // 已展开的归因 Tooltip；null=全部收起（此时归因查询不发起）。
  const [activeGauge, setActiveGauge] = useState<GaugeSelection>(null)
  const isPlatformAdmin = useAuthStore((state) => state.role === 10)
  // 平台观测区与权限树对齐（node.read / monitor.read 或超管）
  const hasPerm = usePermissionsStore((s) => s.hasPerm)
  const canSeePlatformObs = isPlatformAdmin || hasPerm('monitor.read') || hasPerm('node.read')
  const client = useQueryClient()
  const [refreshing, setRefreshing] = useState(false)
  const { data: nodes, refetch: refetchNodes } = useNodes()
  /** 
   * 实例数据分两路取，各自只拿需要的量：
   *
   * - 异常卡片只要 CRASHED 的前 5 条，交给服务端按状态过滤——原先是先拉全集再本地筛，
   *   千级规模下等于为一张 5 行的卡片付约 1MB 的代价
   * - 底部密集表保留「可看全部」的能力，但改为滚动按需分页：首屏只取一页，滚到底再取下一页，
   *   不再一次性拉全量（`useInfiniteInstanceSearch` 就是为 1000+ 实例的滚动浏览设计的）
   */
  const { data: overview, isLoading: overviewLoading, isError: overviewError, refetch: refetchOverview } = useMetricOverview(range)
  /* 
    【首页不再自带实例列表】原先这里还跑着 `useInfiniteInstanceSearch`（不限量无限滚动）
    并在页底铺全量实例表——它与「服务器」页的完整版本重复，且是本页渲染量的大头
    （约 783 个元素、单次主线程阻塞约 360ms）。移除后整页元素数与阻塞都随之下降；
    要看实例去「服务器」页，那里有搜索、筛选、分组与批量操作。
  */
  // 【为什么用 useDeferredValue】本页渲染约 783 个元素，而 `useMetricOverview` 每 10 秒轮询一次
  // （见 api/metrics.ts），每次更新都会让整页重渲染——实测单次主线程阻塞约 360ms，
  // 且 30 秒观测里稳定复现 4 次（间隔精确 10s）。用户点击侧栏时与之叠加，阻塞可达 900ms，
  // 体感就是「点什么都卡」。
  // 把数据更新降级为可中断的低优先级渲染后：本次（用旧值）渲染先同步走完、结果相同因而
  // 几乎不产生工作；真正带新值的那次渲染由 React 在空闲时切片执行，用户操作可以插队。
  // 实时性不变（仍是 10 秒粒度），只是不再抢主线程。
  //
  // 降级留在容器（而非视图内再降级一次）：轮询来自这里，旧值/新值的分发点也就该在这里。
  const deferredOverview = useDeferredValue(overview)
  const attribution = useResourceAttribution(activeGauge !== null, activeGauge?.gauge === 'memory' ? 'memory' : 'cpu')
  const platformObservability = usePlatformObservabilityOverview(canSeePlatformObs)
  /* 
    【首页补两个区块】
    - 玩家在线趋势：游戏服首页最该回答「现在多少人在玩、高峰在哪」，而这条数据早就有了，
      首页却一直没有。
    - 玩家 Top5：哪几台服在承载玩家，便于快速定位热点与做容量决策。

    两者都走现成接口（/metrics/players/trend、/metrics/instances/ranking），不新造契约。
    趋势自带 peakValue / dailyAvg / hourlyDist，无需前端二次聚合。
  */
  const playerTrend = usePlayerTrend({ range, tz: Intl.DateTimeFormat().resolvedOptions().timeZone })
  /* 
    可用性 SLO：不单独占卡，并入趋势卡头部一行。
    它属于「长期健康」指标而非日常盯盘指标，但顺手看到又有价值（用户选择塞进现有卡片）。
    目标经 target 参数下发；口径与监控页同一接口，避免两处各算一套。
  */
  const slo = useSLO({ scope: 'platform', range })
  // 玩家 Top 服务器（第二行右侧）：与「服务器」页的实例列表不同，这里只回答「哪几台服在承载玩家」。

  // Only older control planes without an inbox fall back to the independent sources.
  const todo = useInbox('todo', { size: 5 })
  const legacy = isAxiosError(todo.error) && todo.error.response?.status === 404
  const { data: crashedPage, isLoading: crashedLoading, isError: crashedError, refetch: refetchCrashed } = useSearchInstances({ status: 'CRASHED', pageSize: STAT_POPOVER_MAX_ROWS }, legacy)
  const { data: taskPage, isLoading: tasksLoading, isError: tasksError, refetch: refetchTasks } = useTasks({}, legacy)
  const { data: alertPage, isLoading: alertsLoading, isError: alertsError, refetch: refetchAlerts } = useAlertEvents({ resolved: false, pageSize: STAT_POPOVER_MAX_ROWS }, { enabled: legacy })
  /*
    【崩溃时刻匹配的专项查询】展示窗口（上方 8 条混合事件）几乎永远装不下某个崩溃实例
    对应的 instance_crash 事件——它们散布在完整事件流里。若只用展示窗口做匹配，「持续 X」
    在生产上恒不显示。故额外发一条 triggerType 过滤的专项查询：崩溃告警与崩溃实例一一对应，
    200 条足以覆盖；代价是每次首页加载多一个轻量查询，换来「持续 X」真的工作。
  */
  const { data: crashEventPage, refetch: refetchEvents } = useAlertEvents({ resolved: false, triggerType: 'instance_crash', pageSize: 200 }, { enabled: legacy })
  const { t } = useTranslation()

  const crashedItems = crashedPage?.items ?? []
  const failedTasks = (taskPage?.items ?? []).filter((tk) => tk.state === 'failed')
  const alertEvents = alertPage?.items ?? []
  const nodeNames = new Map((nodes ?? []).map((n) => [n.id, n.name]))

  // 「需处理」未处理总数：用服务端 total 而非已加载条数（加载窗口只有 8，真实未处理可能更多）。
  // 任务用前端过滤后的长度近似（tasks 信封的 total 是全状态总数，无法直接当失败数）。
  const unified: AttentionEntry[] = (todo.data?.items ?? []).map(item => ({
    key: item.key, rank: item.priority, at: item.at, href: item.href,
    kind: item.label === 'instance_crash' ? 'instance' : item.kind === 'alert' ? 'alert' : 'task',
    title: t(['inbox.names.' + item.label, 'inbox.names.task']),
    detail: [item.environment, item.targets?.map(id => '#' + id).join(', ')].filter(Boolean).join(' · '),
    statusLabel: t('inbox.states.' + item.state), statusLevel: item.priority === 0 ? 'danger' : 'warning',
  }))
  const attentionEntries = !legacy ? unified : buildAttentionEntries({ crashedItems, failedTasks, alertEvents, crashEvents: crashEventPage?.items, nodeNames, t })
  const attentionTotal = !legacy ? todo.data?.pending ?? 0 : (crashedPage?.total ?? crashedItems.length) + failedTasks.length + (alertPage?.total ?? alertEvents.length)
  const attentionLoading = !legacy ? todo.isPending : crashedLoading || tasksLoading || alertsLoading
  /*
    「需处理」的失败要区分「全败」与「部分失败」：
    - 三路全败 → 整卡错误态（`attentionError`），因为没有可信数据可展示；
    - 只有一路/两路失败 → 保留已成功的条目，同时把失败来源显式传给视图，让它显示
      「局部未加载」提示，而不是在剩下两路为空时误报「一切正常」。
      这条曾经是个真缺陷：任一路 500、其余两路空 → 首页宣布「一切正常」。
  */
  const attentionFailedSources: AttentionSourceKind[] = []
  if (crashedError) attentionFailedSources.push('instance')
  if (tasksError) attentionFailedSources.push('task')
  if (alertsError) attentionFailedSources.push('alert')
  const attentionError = legacy ? attentionFailedSources.length === 3 : todo.isError

  // 只刷新当前首页使用的查询，不唤起隐藏或无权限的区块。
  async function refreshDashboard() {
    if (refreshing) return
    setRefreshing(true)
    try {
      const reads: Promise<{ isError: boolean }>[] = [
        refetchOverview(), refetchNodes(), playerTrend.refetch(), slo.refetch(),
        ...(legacy ? [refetchCrashed(), refetchTasks(), refetchAlerts(), refetchEvents()] : [todo.refetch()]),
      ]
      if (canSeePlatformObs) reads.push(platformObservability.refetch())
      if (activeGauge) reads.push(attribution.refetch())
      const results = await Promise.allSettled([
        ...reads,
        ...(canSeePlatformObs ? [client.refetchQueries({ queryKey: ['healthWall'], type: 'active' }, { throwOnError: true })] : []),
      ])
      if (results.some(r => r.status === 'rejected' || r.value?.isError)) {
        toast.warning(t('dashboard.reading.partial'))
      } else {
        toast.success(t('dashboard.reading.refreshed'))
      }
    } finally {
      setRefreshing(false)
    }
  }

  return (
    <OverviewPageView
      range={range}
      onRangeChange={setRange}
      overview={deferredOverview}
      overviewLoading={overviewLoading}
      overviewError={overviewError}
      refreshing={refreshing}
      onRetryOverview={() => void refreshDashboard()}
      onRetryAttribution={() => void attribution.refetch()}
      nodeTotal={nodes?.length}
      activeGauge={activeGauge}
      onActiveGaugeChange={setActiveGauge}
      attribution={attribution.data}
      attributionLoading={attribution.isLoading}
      attributionError={attribution.isError}
      canSeePlatformObs={canSeePlatformObs}
      platformOverview={platformObservability.data}
      platformOverviewLoading={platformObservability.isLoading}
      platformOverviewError={platformObservability.isError}
      // 健康墙本体是应用侧接线层（自持取数 + 排序状态），故按块注入；权限门禁与视图同一开关。
      renderHealthWall={() => <HealthWall enabled={canSeePlatformObs} />}
      playerTrend={playerTrend.data}
      playerTrendLoading={playerTrend.isLoading}
      playerTrendError={playerTrend.isError}
      // 「需处理」点名清单：异常优先重排的核心区块；点击经 navigate 跳去修。
      attentionEntries={attentionEntries}
      attentionTotal={attentionTotal}
      attentionLoading={attentionLoading}
      attentionError={attentionError}
      attentionFailedSources={legacy ? attentionFailedSources : []}
      onOpenAttention={(entry) => {
        if (entry.href) navigate(entry.href)
      }}
      // 统计卡下钻：视图只报目标路径（如 `/instances?status=CRASHED`），导航在这里统一执行。
      onOpenStat={(target) => {
        navigate(target)
      }}
      // 趋势图「时刻拆解」是否可用：拆解接口跨节点/跨实例聚合，平台管理员限定（与 ProcessTop 同口径）。
      isPlatformAdmin={isPlatformAdmin}
      slo={slo.data}
      // 包内不认识 react-router：下钻链接（异常项 / 任务项 / 归因 Tooltip / 「查看全部」）统一经插槽渲染。
      renderLink={({ href, className, testId, children }) => (
        <Link to={href} className={className} data-testid={testId}>
          {children}
        </Link>
      )}
      // AI 助手已是独立路由 /assistant：跳转就是普通导航，不再有模式偏好。
      onSwitchToAssistant={() => {
        navigate('/assistant')
      }}
    />
  )
}
