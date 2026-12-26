/** 
 * @file InstanceConsolePageView：服务器统一控制台页的受控视图——页头（状态/标题/元信息/操作/可收起指标条）、
 *       页签栏（WAI-ARIA tabs + 键盘循环 + 溢出渐隐）与概览面板（KPI / TPS 火花线 / 日志预览 / 动态与告警）
 *       接收容器注入的数据与回调；页签内容经 `renderTabPanel` 插槽按页签注入（各页签本体是应用侧取数接线层）。
 * @input lib/instance-types（InstanceInfo）、lib/instance-metrics（InstanceMetricsData）、lib/console-log-types（LogEntry）、
 *        lib/instance-console-tabs（TabKey 与 TAB_ICON/TAB_LABEL_KEY/TAB_GROUP/TAB_CARD_TYPE）、
 *        lib/instance-glow（instanceStatusGlowClass）、lib/threshold（instanceStatusLevel）、lib/clipboard（copyToClipboard）、
 *        views/console/console-kpi-parts（KpiCard/formatNumber/formatUptime）、views/console/metric-segment（顶栏指标段原语）、
 *        views/instances/MetricSourceChips（来源标注）、Button/StatusBadge/Table/DropdownMenu 原语、layout（PageShell）、翻译上下文
 * @output InstanceConsolePageView、InstanceConsolePageViewProps、InstanceConsoleOverviewPanel、
 *         InstanceConsoleOverviewPanelProps、InstanceConsoleInstanceActions、InstanceConsolePlayersSummary、
 *         InstanceConsoleLinkArgs
 * @sync apps/control-plane-web/src/components/console/InstanceConsolePage.tsx、
 *        apps/control-plane-web/src/components/console/InstanceConsolePage.dom.test.tsx
 * @since（组件受控化迁包；原页统一控制台最近打开页签 keep-alive、
 *失败原因横幅搭建中禁启损毁重建TPS 真时序瘦身顶栏、
 *445/448 页签重组与能力门控失败原因复制423 视口自适应与分栏运行态漂移）
 */
import { Activity, Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import {
  AlertTriangle,
  Copy,
  Hammer,
  Loader2,
  MoreHorizontal,
  Play,
  RotateCw,
  Square,
} from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Alert, AlertDescription } from '@jianmanager/ui/components/alert'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { PageShell } from '@jianmanager/ui/components/layout'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { TimeSeriesChart } from '@jianmanager/ui/charts/TimeSeriesChart'
import { InstanceOverviewLatestLogs } from './InstanceOverviewLatestLogs'
import { formatNumber, formatUptime } from '@/components/views/console/console-kpi-parts'
import { MetricDivider, MetricSegment, ProbeMissingChip, VitalBarSegment } from '@/components/views/console/metric-segment'
import { MetricSourceChips } from '@/components/views/instances/MetricSourceChips'
import { copyToClipboard } from '@/lib/shared/clipboard'
import type { LogEntry } from '@/lib/console/console-log-types'
import { instanceStatusGlowClass } from '@/lib/instances/instance-glow'
import { instanceLifecyclePresentation } from '@/lib/instances/instance-lifecycle-status'
import { InstanceLifecyclePanel } from './InstanceLifecyclePanel'
import { TAB_CARD_TYPE, TAB_GROUP, TAB_GROUP_LABEL_KEY, TAB_ICON, TAB_LABEL_KEY } from '@/lib/instances/instance-console-tabs'
import type { TabKey } from '@/lib/instances/instance-console-tabs'
import type { InstanceMetricsData } from '@/lib/instances/instance-metrics'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { instanceStatusLevel } from '@jianmanager/ui/lib/threshold'

/** 路由链接渲染参数：`to` 为应用侧路由路径，包内不认路由实现。 */
export interface InstanceConsoleLinkArgs {
  /** 应用侧路由路径（如 `/tasks`、`/logs?instanceId=1`）。 */
  to: string
  className?: string
  children: ReactNode
}

/** 
 * 在线人数四元组：探针 server-state 与实例指标直探（SLP/Query）合并后的口径。
 *
 * 顶栏指标条与概览 KPI 共用同一份合并结果（故在容器算好注入，不在两处各算一次）；
 * 两个可用性位是447 的诚实标记：缺测时显「不可用」，不得以 0 冒充。
 */
export interface InstanceConsolePlayersSummary {
  /** 在线人数（探针优先，其次直探；缺测给 0，由 `onlineAvailable` 标注）。 */
  online: number
  /** 最大人数（同上）。 */
  maxPlayers: number
  /** 在线数是否可用。 */
  onlineAvailable: boolean
  /** 最大人数是否可用。 */
  maxAvailable: boolean
}

/** 页头写操作的回调集合：动作本体（mutation、权限、二次确认）全部在容器，本视图只上报意图。 */
export interface InstanceConsoleInstanceActions {
  /** 启动（STOPPED / CRASHED 可用）。 */
  start: () => void
  /** 重建（DAMAGED 可用：复用原搭建参数重跑）。 */
  rebuild: () => void
  /** 重启（运行态可用）。 */
  restart: () => void
  /** 停止（运行态可用）。 */
  stop: () => void
  /** 强杀入口：只上报意图，危险操作确认框由容器经 `killConfirmDialog` 注入。 */
  kill: () => void
  recheck?: () => void
}

/** 
 * 控制台页受控视图的 props（注入契约）。
 *
 * 命名约定：会触发取数的状态（`activeTab` / `mountedTabs`）一律归容器；
 * 纯展示态（指标条折叠、窄视口分支、页签溢出）留本视图，不出现在这里。
 */
export interface InstanceConsolePageViewProps {
  /** 实例详情（页头标题/状态/端口/节点归属，以及操作按钮可用态的派生源）。 */
  instance: InstanceInfo
  /** 节点归属展示信息（缺 `name` 时回落「未知节点」文案）。 */
  node?: { name?: string; diskUsage?: number; offline?: boolean }
  rechecking?: boolean
  /** 实例实时指标一拍（页头指标条与概览 KPI 共用）。 */
  metrics?: InstanceMetricsData
  /** 在线人数四元组（页头指标条 vitals 共用同一合并口径）。 */
  players: InstanceConsolePlayersSummary
  /** 关注事项数（vitals 告警段；0 时不渲染该段）。 */
  alertCount?: number
  /** 是否具备 MC 世界语义：只影响页内字段取舍与探针提示，不作页签级门控。 */
  mcSemantics: boolean
  /** 能力画像推导出的可见页签（有序，既是渲染集合也是方向键循环顺序）。 */
  visibleTabs: TabKey[]
  /** 当前激活页签（受控：与容器 `?tab=` 深链解析结果同源）。 */
  activeTab: TabKey
  /** 页签切换上报（容器写回 URL；切换会改变子组件取数，故不上提到本视图）。 */
  onActiveTabChange: (tab: TabKey) => void
  /** 已访问（保活）页签集合：容器在渲染期并入，本视图据此渲染 `<Activity>` 外壳。 */
  mountedTabs: TabKey[]
  /** 搭建中：禁用启动入口并给琥珀状态横幅。 */
  provisioning: boolean
  /** 重建在途：禁用重建按钮且不落红色失败横幅。 */
  rebuilding: boolean
  /** 实例写权限：false 时全部写操作禁用并给 tooltip。 */
  canOperate: boolean
  /** 页头写操作回调集合。 */
  actions: InstanceConsoleInstanceActions
  /** 提示通道：复制回执等文案由本视图算好，交给容器弹 toast（包内不引 sonner）。 */
  onNotify?: (kind: 'success' | 'error', message: string) => void
  /** 渲染路由链接（构造 `/tasks`、查看全部日志等入口）；缺省退化为原生 `<a href>`。 */
  renderLink?: (args: InstanceConsoleLinkArgs) => ReactNode
  /** 运行态漂移横幅：自带接管 mutation 的接线组件，由容器注入。 */
  runtimeDriftBanner?: ReactNode
  /** 强杀二次确认弹窗：含角色门禁与 kill mutation，由容器注入；本视图只负责挂载位置。 */
  killConfirmDialog?: ReactNode
  /** 渲染页签内容：容器按页签注入对应接线层组件（各页签本体自取数）。 */
  renderTabPanel: (tab: TabKey) => ReactNode
}

/** 
 * 服务器统一控制台页的受控视图。
 *
 * 受控边界：**不取数、不发请求、不弹 toast、不触达路由**。
 * - `activeTab` / `mountedTabs` 归容器：前者与 `?tab=` 深链同源且决定子组件取数，后者是 keep-alive 生命周期宿主；
 * - 首屏实例未就绪的早退分支（`serverConsole.noInstance`）留容器——它是实例查询的错误/加载态，不是本视图的呈现；
 * - 纯展示态留本视图：指标条折叠偏好（localStorage）、窄视口分支、页签溢出渐隐与激活项滚动。
 */
export function InstanceConsolePageView({
  instance,
  node,
  rechecking,
  metrics,
  players,
  alertCount = 0,
  mcSemantics,
  visibleTabs,
  activeTab,
  onActiveTabChange,
  mountedTabs,
  provisioning,
  rebuilding,
  canOperate,
  actions,
  onNotify,
  renderLink,
  runtimeDriftBanner,
  killConfirmDialog,
  renderTabPanel,
}: InstanceConsolePageViewProps) {
  const { t } = useTranslation()

  // Tab 栏：激活项滚进视野 + 仅在真溢出时加边缘渐隐。
  const tabRefs = useRef(new Map<TabKey, HTMLButtonElement>())
  // Tab 栏容器由 `<nav>` 改为 Card（渲染为 div），故 ref 类型随之收窄为 HTMLDivElement。
  const navRef = useRef<HTMLDivElement>(null)
  const [navOverflowing, setNavOverflowing] = useState(false)
  useEffect(() => {
    const el = navRef.current
    if (!el) return
    const sync = () => setNavOverflowing(el.scrollWidth > el.clientWidth + 4)
    sync()
    window.addEventListener('resize', sync)
    return () => window.removeEventListener('resize', sync)
  }, [])
  useEffect(() => {
    // matchMedia/scrollIntoView 均带存在性守卫：jsdom 未实现，测试环境不应炸。
    const reduceMotion =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    tabRefs.current.get(activeTab)?.scrollIntoView?.({
      inline: 'nearest',
      block: 'nearest',
      behavior: reduceMotion ? 'auto' : 'smooth',
    })
  }, [activeTab])
  const isNarrow = useIsNarrowViewport()
  // roving tabindex 简化版：方向键移动焦点并激活（Tab 数量少，激活随焦点走最直觉）。
  const activateSiblingTab = (current: TabKey, delta: 1 | -1) => {
    const index = visibleTabs.indexOf(current)
    const next = visibleTabs[(index + delta + visibleTabs.length) % visibleTabs.length]
    // 取模后下标必在界内（visibleTabs 为空时整个取值为 NaN，属不可达）；判空仅为收窄类型。
    if (next === undefined) return
    tabRefs.current.get(next)?.focus()
    onActiveTabChange(next)
  }
  const activateEdgeTab = (edge: 'first' | 'last') => {
    // 首/末 tab：空集合时取不到，属不可达分支（键盘事件只可能来自已渲染的 tab 按钮）。
    const key = edge === 'first' ? visibleTabs.at(0) : visibleTabs.at(-1)
    if (key === undefined) return
    tabRefs.current.get(key)?.focus()
    onActiveTabChange(key)
  }

  const pending = Boolean(instance.lifecycle?.pendingReason || instance.lifecycle?.inFlight
    || instance.lifecycle?.workerOffline || (instance.lifecycle && node?.offline))
  const canStart = !pending && (instance.status === 'STOPPED' || instance.status === 'CRASHED')
  // STOPPING 不纳入 canControl：状态表只允许 STOPPING→STOPPED/CRASHED，
  // 此时点重启/停止会被后端判 INVALID_TRANSITION 并报错。停止中只能等待（或强杀）。
  const canControl = instance.status === 'RUNNING' || instance.status === 'STARTING'
  // 强杀对 STOPPING 仍然可用：它走的是“直接终止进程”而非状态转移。
  const canKill = canControl || instance.status === 'STOPPING'
  const hasRuntimeActions = canControl || canKill
  const isDamaged = instance.status === 'DAMAGED'
  // 失败原因横幅：只看 statusReason 非空、不看 status——Worker 心跳会把 CRASHED
  // 冲回 STOPPED，若以状态为前置条件横幅会随之消失；再次启动时 CP transition 清空 reason，
  // 横幅纯受查询数据驱动消失，不留本地状态。
  // 搭建中的 statusReason 是进行时状态而非失败：不落红色失败横幅，走下方琥珀状态横幅。
  const lifecycle = instanceLifecyclePresentation(instance, { provisioning })
  const showLifecycleBanner = !provisioning && !rebuilding && lifecycle.transitioning
  const lifecycleLabel = t(lifecycle.labelKey, { defaultValue: lifecycle.labelFallback })
  const lifecycleDetail = lifecycle.detailKey ? t(lifecycle.detailKey, { defaultValue: lifecycle.detail }) : lifecycle.detail
  const startFailReason = provisioning || rebuilding || showLifecycleBanner || instance.lifecycle?.circuitReason === instance.statusReason
    ? undefined : lifecycle.detail.trim()
  const failureLabel = startFailReason && /^(?:停止|重启|强制停止|操作)失败/.test(startFailReason)
    ? t('instances.lifecycle.lastOperationFailed') : t('serverConsole.lastStartFailed')
  // <md 主操作（可用性增强）：按状态给唯一带文字的主按钮，其余收进「更多」菜单。
  const primaryAction = canStart
    ? { label: t('instances.start'), icon: Play, disabled: provisioning || !canOperate, title: !canOperate ? t('permissions.operateDenied') : provisioning ? t('instances.provisioningBlocked') : undefined, onClick: actions.start }
    : isDamaged
      ? { label: t('serverConsole.rebuild'), icon: Hammer, disabled: rebuilding || !canOperate, title: !canOperate ? t('permissions.operateDenied') : rebuilding ? t('serverConsole.rebuilding') : undefined, onClick: actions.rebuild }
      : canControl && !pending
        ? { label: t('serverConsole.restart'), icon: RotateCw, disabled: !canOperate, title: !canOperate ? t('permissions.operateDenied') : undefined, onClick: actions.restart }
        : null

  const richMetricsAvailable = metrics?.probeAvailable ?? false
  // 探针缺失芯片只在 MC 世界语义实例出现——非 MC 实例本不该有 ServerProbe，提示只会误导。
  const showProbeChip = mcSemantics && !richMetricsAvailable

  const linkTo = (args: InstanceConsoleLinkArgs) =>
    renderLink ? renderLink(args) : <a href={args.to} className={args.className}>{args.children}</a>

  return (
    // 视口自适应骨架：根与内层都是 flex 列，横幅/顶栏/Tab 栏 flex-none、
    // Tab 内容区 flex-1 min-h-0——滚动收口到页内卡片，顶栏常驻可见、底部不留白。
    //
    // 阶段 6 页面迁移：外壳改用布局层 PageShell 的 tool 变体（gap-0 p-0）。
    // 实例路由在 Workspace 里走 isFixedViewportRoute 分支、外层已带 p-3，
    // 页内若再叠加 PageShell 默认的 px-[25px] py-[22px]，间距会翻倍。
    // data-page 由 PageShell spread 透传，e2e 的就绪信号依赖它。
    <PageShell variant="tool" data-page="instance-console" className="text-[13px] text-foreground">
      <div className="flex min-h-0 flex-1 flex-col gap-2">
        {!isDamaged && !provisioning && !rebuilding && (instance.processType === 'daemon' || instance.lifecycle || lifecycle.transitioning) && (
          <InstanceLifecyclePanel instance={instance} offline={node?.offline} onRecheck={actions.recheck} disabled={!canOperate || rechecking} />
        )}
        {showLifecycleBanner && (
          <div data-testid="instance-lifecycle-banner" data-lifecycle-kind={lifecycle.kind} role="status" className="flex shrink-0 items-start gap-2 rounded-md border border-status-warning/40 bg-status-warning/10 px-3 py-2 text-xs text-status-warning">
            <Loader2 className="mt-0.5 size-3.5 shrink-0 animate-spin motion-reduce:animate-none" aria-hidden />
            <div className="min-w-0">
              <p className="font-semibold">{lifecycleLabel}</p>
              <p className="mt-0.5 whitespace-pre-wrap break-words">{lifecycleDetail}</p>
            </div>
          </div>
        )}
        {startFailReason && (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-md border border-status-danger/40 bg-status-danger/10 px-3 py-2 text-xs text-status-danger"
          >
            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
            <div className="min-w-0 flex-1">
              <p className="font-semibold">{failureLabel}</p>
              {/* 原因全文可读：不 truncate / line-clamp，长错误换行展示。 */}
              <p className="mt-0.5 whitespace-pre-wrap break-words">{startFailReason}</p>
            </div>
            {/*失败原因常是一段带路径/堆栈的长文本，要贴去搜索或问人——
                原先只能拖选。复制走 copyToClipboard（含 HTTP 非安全上下文兜底），回执经 onNotify 上报。 */}
            <Button
              type="button"
              variant="invisible"
              size="auto"
              onClick={() => {
                void copyToClipboard(`${failureLabel}: ${startFailReason}`).then((ok) => {
                  if (ok) onNotify?.('success', t('common.copied'))
                  else onNotify?.('error', t('common.copyFailed'))
                })
              }}
              aria-label={t('serverConsole.copyFailReason')}
              className="mt-0.5 flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-xs font-normal hover:bg-status-danger/15"
            >
              <Copy className="size-3" />
              {t('common.copy')}
            </Button>
          </div>
        )}
        {/* 搭建中状态横幅：琥珀而非红（是进行时不是失败），随 provision 任务终态清 reason 自动消失。 */}
        {provisioning && (
          <div
            role="status"
            className="flex items-start gap-2 rounded-md border border-status-warning/40 bg-status-warning/10 px-3 py-2 text-xs text-status-warning"
          >
            <Loader2 className="mt-0.5 size-3.5 shrink-0 animate-spin" />
            <div className="min-w-0">
              <p className="font-semibold">{t('instances.provisioningTitle')}</p>
              <p className="mt-0.5 whitespace-pre-wrap break-words">{instance.statusReason}</p>
              {linkTo({
                to: '/tasks',
                className: 'mt-0.5 inline-block font-medium underline underline-offset-2',
                children: t('instances.provisioningGoTasks'),
              })}
            </div>
          </div>
        )}
        {/* 运行态漂移告警：工作目录下存在未纳管的活进程——面板可能显示已停止而磁盘在跑，
            直接「启动」会双开（后端预检拦，但用户要先看到才有机会接管）。漂移字段由心跳写入，
            接管成功后后端清零 → 本条随查询刷新自动消失，不留本地状态。 */}
        {runtimeDriftBanner}
        {/* 瘦身顶栏：标题只留实例名（原「服务器控制台 /」前缀与无信息副标题已删），
            节点/端口/运行时长压成一行内联元信息，指标从 7 格 MetaCell 网格改为可收起的 pill 条。 */}
        {/* 顶栏卡片：Card 渲染为 div。原 <header> 位于 <main> 之内（DashboardPage 的
            `[data-slot="console-main"]`），按 HTML-AAM 映射为 generic 而非 banner landmark，
            换成 div 不丢 landmark 语义。`instanceStatusGlowClass` 是状态光晕业务特性，
            必须以 className 透传（Card 只当容器，光晕是装饰），backdrop-blur-sm 亦保留。 */}
        <Card className={cn('flex-none gap-0 px-3 py-2 backdrop-blur-sm', instanceStatusGlowClass(instance.status))}>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
            <div className="flex min-w-0 items-center gap-2">
              <StatusBadge
                level={pending ? 'warning' : instanceStatusLevel(instance.status)}
                label={pending ? t('instances.lifecycle.unconfirmed') : t(`instances.${instance.status.toLowerCase()}`, instance.status)}
                pulse={instance.status === 'STARTING' || instance.status === 'STOPPING'}
              />
              <h1 className="truncate text-base font-semibold tracking-tight lg:text-lg">{instance.name}</h1>
              <div className="hidden min-w-0 items-center gap-1.5 border-l pl-2 text-xs text-muted-foreground md:flex">
                <span className="truncate">{node?.name ?? t('console.unknownNode', { id: instance.nodeId })}</span>
                <span aria-hidden>·</span>
                <span className="font-mono">:{instance.serverPort || '—'}</span>
                {/* 运行时长/uuid 是次级信息：单行页眉宽度预算紧张，宽屏以下逐级让位
                    （2100px 以下藏 uuid——单行模式零冗余的 70px 安全余量来源、lg 以下藏运行时长），tooltip 与概览仍可查。 */}
                <span aria-hidden className="hidden lg:inline">·</span>
                <span className="hidden whitespace-nowrap lg:inline">{t('serverConsole.uptime')} <em className="font-mono not-italic text-foreground">{formatUptime(metrics?.uptimeSeconds)}</em></span>
                <span aria-hidden className="hidden min-[2100px]:inline">·</span>
                <span className="hidden font-mono min-[2100px]:inline">{instance.uuid.slice(0, 8)}</span>
              </div>
            </div>
            {/* vitals 带（页眉信息架构主体）：TPS/MSPT/在线/告警为数字段，CPU/内存/磁盘
                带拇指宽迷你条——占比一眼可见，是原概览 KPI 卡行的顶栏等价物。
                布局经五档宽度实测迭代定型：宽度数学证明单行（身份+vitals+芯片+按钮
                约 1600px）只在 1800px 级超宽屏成立——默认 vitals 整行均摊（order-4 w-full），
                芯片提入行1填充身份簇旁空白；1800+ 切换单行（vitals 内联中段居中）。
                中间宽度（1024-1535）单行强行维持会导致簇内逐项烂换行的教训：
                布局切换必须是整行级的 order/w 变换，不是 flex-wrap 的听天由命。 */}
          <div className="order-4 flex w-full flex-wrap items-center gap-x-2.5 gap-y-1 lg:justify-between lg:gap-x-4 min-[1900px]:order-2 min-[1900px]:w-auto min-[1900px]:min-w-0 min-[1900px]:flex-1 min-[1900px]:justify-center">
            {mcSemantics && (
              <span className="inline-flex items-center gap-x-2.5">
                {richMetricsAvailable ? (
                  <>
                    <MetricSegment label={t('serverConsole.tps')} value={formatNumber(metrics?.tps, 1)} tone={metrics?.tps != null && metrics.tps < 18 ? 'warn' : undefined} dot />
                    <MetricDivider />
                    <MetricSegment label={t('serverConsole.mspt')} value={`${formatNumber(metrics?.msptMillis, 0)}ms`} tone={metrics?.msptMillis != null && metrics.msptMillis > 50 ? 'danger' : undefined} dot />
                  </>
                ) : (
                  <>
                    <MetricSegment label={t('serverConsole.tps')} value={t('metrics.unavailable')} />
                    <MetricDivider />
                    <MetricSegment label={t('serverConsole.mspt')} value={t('metrics.unavailable')} />
                  </>
                )}
              </span>
            )}
            <MetricSegment
              label={t('serverConsole.online')}
              value={players.onlineAvailable ? `${players.online}/${players.maxAvailable ? players.maxPlayers : '—'}` : t('metrics.unavailable')}
            />
            <span className="inline-flex items-center gap-x-2.5 lg:gap-x-4">
              <VitalBarSegment label={t('serverConsole.cpu')} value={`${Math.round(metrics?.cpuPercent ?? 0)}%`} percent={metrics?.cpuPercent ?? 0} tone={(metrics?.cpuPercent ?? 0) > 85 ? 'warn' : undefined} />
              <MetricDivider />
              <VitalBarSegment
                label={t('serverConsole.memory')}
                value={(metrics?.heapMaxMb ?? 0) > 0 ? `${formatNumber(metrics?.memoryMb, 0)}/${formatNumber(metrics?.heapMaxMb, 0)}M` : `${formatNumber(metrics?.memoryMb, 0)}M`}
                percent={(metrics?.heapMaxMb ?? 0) > 0 ? ((metrics?.memoryMb ?? 0) / metrics!.heapMaxMb) * 100 : -1}
              />
              <MetricDivider />
              <VitalBarSegment label={t('serverConsole.diskNode')} value={`${Math.round(node?.diskUsage ?? 0)}%`} percent={node?.diskUsage ?? 0} tone={(node?.diskUsage ?? 0) > 85 ? 'warn' : undefined} />
            </span>
            {alertCount > 0 && (
              <MetricSegment label={t('serverConsole.alerts')} value={String(alertCount)} tone="danger" />
            )}
            {/* 元信息在窄屏没进标题行，补一条 pill 兜住（md 以下） */}
            <span className="rounded-full border bg-muted/70 px-2 py-0.5 text-[11px] text-muted-foreground md:hidden">
              {node?.name ?? t('console.unknownNode', { id: instance.nodeId })} · <span className="font-mono">:{instance.serverPort || '—'}</span>
            </span>
          </div>
          {/* 来源/探针芯片：响应式归属——宽屏以下挂在行1身份簇右侧（填充行1中段
              空白，语义上也属可用性元信息）；超宽单行模式回到 vitals 之后。 */}
          <span className="order-2 ml-auto flex items-center gap-1.5 min-[1900px]:order-3 min-[1900px]:ml-0">
            <MetricSourceChips metrics={metrics ?? {}} />
            {showProbeChip && <ProbeMissingChip />}
          </span>
            {/* 桌面：五钮平铺（原样）。 */}
            {!isNarrow && (
            <div className="order-3 flex flex-wrap items-center gap-1.5 min-[1900px]:order-4 min-[1900px]:ml-auto">
              {canStart && (
                // 禁用按钮带 disabled:pointer-events-none，tooltip 由外层 span 承载。
                <span title={!canOperate ? t('permissions.operateDenied') : provisioning ? t('instances.provisioningBlocked') : undefined}>
                  <Button size="sm" disabled={provisioning || !canOperate} data-testid="instance-operate-start" title={t('instances.start')} onClick={actions.start}>
                    <Play className="size-3.5" />
                    <span className="hidden 2xl:inline">{t('instances.start')}</span>
                  </Button>
                </span>
              )}
              {isDamaged && (
                // 损毁实例：显「重建」复用参数重跑搭建；重建在途禁用（tooltip 提示）。
                <span title={!canOperate ? t('permissions.operateDenied') : rebuilding ? t('serverConsole.rebuilding') : undefined}>
                  <Button size="sm" disabled={rebuilding || !canOperate} data-testid="instance-operate-rebuild" title={t('serverConsole.rebuild')} onClick={actions.rebuild}>
                    <Hammer className="size-3.5" />
                    <span className="hidden 2xl:inline">{t('serverConsole.rebuild')}</span>
                  </Button>
                </span>
              )}
              {canControl && !pending && (
                <Button size="sm" variant="outline" disabled={!canOperate} data-testid="instance-operate-restart" title={!canOperate ? t('permissions.operateDenied') : t('serverConsole.restart')} onClick={actions.restart}>
                  <RotateCw className="size-3.5" />
                  <span className="hidden 2xl:inline">{t('serverConsole.restart')}</span>
                </Button>
              )}
              {canControl && (
                <Button size="sm" variant="outline" disabled={!canOperate} data-testid="instance-operate-stop" title={!canOperate ? t('permissions.operateDenied') : t('serverConsole.stop')} onClick={actions.stop}>
                  <Square className="size-3.5" />
                  <span className="hidden 2xl:inline">{t('serverConsole.stop')}</span>
                </Button>
              )}
              {canKill && (
                <Button size="sm" variant="destructive" disabled={!canOperate} data-testid="instance-operate-kill" title={!canOperate ? t('permissions.operateDenied') : t('serverConsole.kill')} onClick={actions.kill}>
                  <AlertTriangle className="size-3.5" />
                  <span className="hidden 2xl:inline">{t('serverConsole.kill')}</span>
                </Button>
              )}
            </div>
            )}
            {/* 窄屏：主操作 + 「更多」菜单，顶栏不再被四五个按钮挤成三行。 */}
            {isNarrow && (
            <div className="order-3 ml-auto flex items-center gap-1.5 min-[1900px]:order-4">
              {primaryAction && (
                <span title={primaryAction.title}>
                  <Button
                    size="sm"
                    disabled={primaryAction.disabled}
                    data-testid={canStart ? 'instance-operate-start' : isDamaged ? 'instance-operate-rebuild' : undefined}
                    onClick={primaryAction.onClick}
                  >
                    <primaryAction.icon className="size-3.5" />
                    {primaryAction.label}
                  </Button>
                </span>
              )}
              {hasRuntimeActions && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button size="sm" variant="outline" aria-label={t('serverConsole.moreActions')} title={t('serverConsole.moreActions')}>
                    <MoreHorizontal className="size-4" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  {canControl && !pending && (
                    <DropdownMenuItem disabled={!canOperate} onClick={actions.restart}>
                      <RotateCw className="size-3.5" />
                      {t('serverConsole.restart')}
                    </DropdownMenuItem>
                  )}
                  {canControl && (
                    <DropdownMenuItem disabled={!canOperate} onClick={actions.stop}>
                      <Square className="size-3.5" />
                      {t('serverConsole.stop')}
                    </DropdownMenuItem>
                  )}
                  {canKill && (
                    <DropdownMenuItem
                      disabled={!canOperate}
                      className="text-status-danger focus:text-status-danger"
                      onClick={actions.kill}
                    >
                      <AlertTriangle className="size-3.5" />
                      {t('serverConsole.kill')}
                    </DropdownMenuItem>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
              )}
            </div>
            )}
          </div>

        </Card>

        {/* WAI-ARIA tabs（可用性增强）：方向键循环 + roving tabindex + aria-selected；
            溢出时两侧渐隐提示可横滚，激活项由 effect 自动滚进视野。
            原 `<nav>` 显式带 `role="tablist"`（已覆盖其 navigation landmark 语义），故直接换成
            Card 不丢语义；ref / 键盘处理 / 溢出测量都留在同一节点上。
            补 `flex-row` 覆盖 Card 自带的 `flex-col`（原为横向按钮条）；
            内边距沿用原 `px-2 pt-1.5`，用 `py-0` 抵掉 Card 默认的 `py-4`。 */}
        <Card
          ref={navRef}
          role="tablist"
          aria-label={t('serverConsole.instanceTabs')}
          onKeyDown={(event) => {
            if (event.key === 'ArrowRight') {
              event.preventDefault()
              activateSiblingTab(activeTab, 1)
            } else if (event.key === 'ArrowLeft') {
              event.preventDefault()
              activateSiblingTab(activeTab, -1)
            } else if (event.key === 'Home') {
              event.preventDefault()
              activateEdgeTab('first')
            } else if (event.key === 'End') {
              event.preventDefault()
              activateEdgeTab('last')
            }
          }}
          className={cn(
            'flex-none flex-row gap-1 overflow-x-auto px-2 py-0 pt-1.5 backdrop-blur-sm',
            navOverflowing && '[mask-image:linear-gradient(to_right,transparent,black_16px,black_calc(100%-16px),transparent)]',
          )}
        >
          {visibleTabs.map((key, tabIndex) => {
            const Icon = TAB_ICON[key]
            // 分组小标签：可见集合中职能分组切换处渲染——能力收窄时标签自动落在组内
            // 第一个可见页签上；非首组带分隔线。aria-hidden：标签是纯视觉寻路辅助，
            // 页签自身的 aria 语义（role=tab + aria-selected）不依赖它。
            const group = TAB_GROUP[key]
            const groupStarts = tabIndex === 0 || TAB_GROUP[visibleTabs[tabIndex - 1] as TabKey] !== group
            return (
              <Fragment key={key}>
                {groupStarts && (
                  <span aria-hidden data-tab-group={group} className="flex shrink-0 items-center gap-1">
                    {tabIndex > 0 && <span className="my-1.5 w-px self-stretch bg-border" />}
                    <span className="pl-1 pr-0.5 text-[11px] font-medium uppercase tracking-wider text-muted-foreground/80">
                      {t(TAB_GROUP_LABEL_KEY[group])}
                    </span>
                  </span>
                )}
                <button
                  ref={(el) => {
                    if (el) tabRefs.current.set(key, el)
                    else tabRefs.current.delete(key)
                  }}
                  id={`instance-tab-${key}`}
                  role="tab"
                  type="button"
                  aria-selected={activeTab === key}
                  aria-controls={`instance-tabpanel-${key}`}
                  tabIndex={activeTab === key ? 0 : -1}
                  onClick={() => onActiveTabChange(key)}
                  className={cn(
                    'inline-flex shrink-0 items-center gap-1.5 rounded-t-[var(--radius-sm)] border-b-2 px-2.5 py-1.5 text-xs font-medium transition-colors lg:text-[13px]',
                    activeTab === key
                      ? 'border-primary text-primary'
                      : 'border-transparent text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                  )}
                >
                  <Icon className="size-3.5 shrink-0" />
                  {t(TAB_LABEL_KEY[key])}
                </button>
              </Fragment>
            )
          })}
        </Card>

        {/* 页签 keep-alive：访问过的页签全部保持挂载，非活跃者 Activity 隐藏——
            DOM/本地状态（终端缓冲、文件树展开态、未保存草稿）保留，轮询自动暂停。
            保活集合由容器持有（它会改变子组件取数）；本视图只渲染外壳，内容经 renderTabPanel 注入。
：仅渲染画像可见 Tab（实例加载后画像可能收窄，须过滤掉残留的旧 mounted 项）。 */}
        {mountedTabs.filter((tab) => visibleTabs.includes(tab)).map((tab) => (
          <Activity key={tab} mode={tab === activeTab ? 'visible' : 'hidden'}>
            {/* 每个页签自身是 flex 列容器：吃满内容区剩余高度。
                卡片型页签（终端/文件/监控…）内部自己滚，故此层 hidden；
                纵向堆叠型页签（概览/环境变量/玩家/备份）在此层滚。 */}
            <div
              id={`instance-tabpanel-${tab}`}
              role="tabpanel"
              aria-labelledby={`instance-tab-${tab}`}
              className={cn(
              'flex min-h-0 flex-col',
              tab === activeTab ? 'flex-1' : 'hidden',
              TAB_CARD_TYPE[tab] ? 'overflow-hidden' : 'overflow-auto',
            )}>
            {renderTabPanel(tab)}
            </div>
          </Activity>
        ))}
      </div>

      {/* 强杀二次确认：与实例列表页同款 DangerConfirm，组管理员及以上可确认。 */}
      {killConfirmDialog}
    </PageShell>
  )
}

/** 
 * 窄视口检测（顶栏按钮收敛用）。
 *
 * 用 JS 状态而不是 `md:hidden` CSS：隐藏式双渲染会让两组按钮同时进可访问树，
 * 屏幕阅读器会读到重复的「启动/强杀」；真渲染分支在桌面端完全不挂载移动组。
 * matchMedia 缺失（jsdom/老 WebView）回退桌面布局。
 */
function useIsNarrowViewport(): boolean {
  const [narrow, setNarrow] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(max-width: 767px)').matches
      : false,
  )
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mql = window.matchMedia('(max-width: 767px)')
    const sync = () => setNarrow(mql.matches)
    sync()
    mql.addEventListener?.('change', sync)
    return () => mql.removeEventListener?.('change', sync)
  }, [])
  return narrow
}

/** lg（1024px）以下视口判定：概览网格在该断点以下堆叠，图表高度需要封顶。 */
function useBelowLg(): boolean {
  // matchMedia 缺失（jsdom/老 WebView）回退 false（视作宽屏，图表不封顶）——与 useIsNarrowViewport 同一守卫约定。
  const [below, setBelow] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(max-width: 1023px)').matches
      : false,
  )
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mql = window.matchMedia('(max-width: 1023px)')
    const onChange = () => setBelow(mql.matches)
    onChange()
    mql.addEventListener('change', onChange)
    return () => mql.removeEventListener('change', onChange)
  }, [])
  return below
}

/** ResizeObserver 实测元素高度的轻量 hook：初始 floor 值，实测后取 max(floor, 实测-余量)。 */
function useMeasuredHeight(floor: number): [(el: HTMLElement | null) => void, number] {
  const [height, setHeight] = useState(floor)
  const observerRef = useRef<ResizeObserver | null>(null)
  const ref = useCallback((el: HTMLElement | null) => {
    observerRef.current?.disconnect()
    observerRef.current = null
    if (!el) return
    const measure = () => {
      // 扣掉容器自身 padding（px-2 py-2 = 16px 纵向），下限 floor。
      const next = Math.max(floor, Math.floor(el.clientHeight - 16))
      setHeight((prev) => (prev === next ? prev : next))
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    observerRef.current = observer
  }, [floor])
  return [ref, height]
}

/** 概览面板的注入契约（数据由容器取数后传入；本面板不取数、不弹 toast）。 */
export interface InstanceConsoleOverviewPanelProps {
  /** 实例 id（日志预览「查看全部」深链的 `?instanceId=` 参数）。 */
  instanceId: number
  /** 实例实时指标一拍（探针可用性判定与图表空态口径用）。 */
  metrics?: InstanceMetricsData
  /** 最近日志快照；视图按时间倒序且最多显示30条。 */
  logs: LogEntry[]
  logsLoading?: boolean
  logsIncomplete?: boolean
  logsError?: boolean
  /** 探针连接态（探针横幅与动态流行共用）。 */
  probeConnected: boolean
  /** 是否具备 MC 世界语义：只决定本面板内字段取舍，不作页签级门控。 */
  mcSemantics: boolean
  /** TPS 时序点位（带时间戳与缺测 null 断点；容器取数后注入，空数组=暂无序列）。 */
  tpsPoints: { ts: string; value: number | null }[]
  /** MSPT 时序点位（同 TPS 契约）。 */
  msptPoints: { ts: string; value: number | null }[]
  /** 动态与告警流（自带崩溃诊断接线的组件，容器注入）。 */
  activityFeed?: ReactNode
  /** 渲染「查看全部日志」路由链接；缺省退化为原生 `<a href>`。 */
  renderLink?: (args: InstanceConsoleLinkArgs) => ReactNode
}

/** 
 * 概览页签面板（447·448）。
 *
 * 纯展示 + 派生计算：KPI 卡、TPS/MSPT 历史曲线（包层 TimeSeriesChart，带 tooltip 与十字轴时间点钻取）、
 * 日志预览表与右栏「动态与告警」流。所有数据、时序点位与日志都由容器注入——本面板不取数。
 */
export function InstanceConsoleOverviewPanel({
  instanceId,
  metrics,
  logs,
  logsLoading,
  logsIncomplete,
  logsError,
  probeConnected,
  mcSemantics,
  tpsPoints,
  msptPoints,
  activityFeed,
  renderLink,
}: InstanceConsoleOverviewPanelProps) {
  const { t } = useTranslation()
  const hasProbe = metrics?.probeAvailable ?? false

  // 图表高度跟随卡片拉伸：ResizeObserver 实测容器高（扣 padding 近似），下限 150。
  // 固定高在 1080p 下只画出 150px 迷你图、卡片其余全空——垂直填充的关键一环。
  const [chartBoxRef, measuredChartHeight] = useMeasuredHeight(150)
  // 堆叠模式（lg 以下网格竖排）封顶 360：堆叠时网格纵向撑得很高，不封会出现
  // 一张 700px+ 巨图占满整个窄屏视口、下方内容全部推远的反效果。
  const belowLg = useBelowLg()
  const chartHeight = belowLg ? Math.min(measuredChartHeight, 360) : measuredChartHeight

  // KPI 卡行已上提为顶栏常显 vitals 带（迷你条等价物）——概览不再重复渲染，
  // 第一屏直接就是趋势/日志/动态等监控内容。
  return (
    // flex-1：内容不足一屏时面板仍撑满页签可视高——垂直空间利用率是 1080p
    // 下「页面显小」的首因（实测内容仅到视口 46%，下半屏全白）；超出则正常滚动。
    // 传导链：tabpanel(flex-1) → 容器包装(flex-1) → 本层(flex-1) → 网格(flex-1) → 图表卡(flex-1)。
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      {/* 探针缺失横幅是世界语义专属：非 MC 实例（proxy/generic/beacon）本不该有
          ServerProbe，横幅只会误导；与顶栏 showProbeChip 的 mcSemantics 门控保持一致。

          语义覆盖为 note（Alert 默认 role="alert"）：本页已有明确的角色分工——
          「上次启动失败」独占 alert（需立刻打断）、「搭建中」独占 status（进行时播报）。
          这条是「数据可信度的常驻说明」，既非紧急告警也非进行中，用 note 才不抢那两个角色
          （与 bot-load/session/DisclaimerBanner 的既有约定一致）。 */}
      {mcSemantics && !probeConnected && (
        <Alert variant="warning" role="note" className="py-2">
          <AlertDescription className="text-xs">{t('serverConsole.probeUnavailable')}</AlertDescription>
        </Alert>
      )}

      {/* 双栏在 lg（1024px）即生效：xl 才分栏会让常见笔记本宽度下整页竖排长条，
          左栏约占五分之三宽度，在 1024px 视口仍有约 500px 图表宽度，可读性不受影响。 */}
      <div className="grid min-w-0 flex-1 gap-3 lg:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-3">
          <InstanceOverviewLatestLogs
            logs={logs}
            isLoading={logsLoading}
            isIncomplete={logsIncomplete}
            isError={logsError}
            renderLink={(args) => {
              const link = { ...args, to: `/logs?instanceId=${instanceId}` }
              return renderLink ? renderLink(link) : <a href={link.to} className={link.className}>{link.children}</a>
            }}
          />
          <Card className="min-h-[140px] flex-1 gap-0 py-0">
            <h2 className="flex-none border-b px-3 py-2 text-sm font-semibold">{mcSemantics ? `${t('serverConsole.tps')} / ${t('serverConsole.mspt')}` : t('serverConsole.nonMcTitle')}</h2>
            {!mcSemantics ? (
              <div className="flex min-h-0 flex-1 items-center justify-center px-3 text-center text-xs text-muted-foreground">
                {t('serverConsole.nonMcHint')}
              </div>
            ) : (
              // 手写折条换成包层 TimeSeriesChart：tooltip 全精度时刻+各序列精确值、十字纵线
              // 吸附真实采样时刻。历史序列是真实留存数据——即使探针当前断开也照画（时间轴
              // 本身标明了数据止点）；只有「探针从未接入」才落空态，故不按 hasProbe 提前分支。
              // 注：点击钉住时间点能力由共享图表组件提供。
              <div ref={chartBoxRef} className="min-h-[150px] flex-1 px-2 py-2">
                <TimeSeriesChart
                  series={[
                    { key: 'tps', name: t('serverConsole.tps'), points: tpsPoints },
                    { key: 'mspt', name: t('serverConsole.mspt'), points: msptPoints, color: 'var(--chart-2)', axis: 'right' },
                  ]}
                  height={chartHeight}
                  emptyHint={hasProbe ? t('serverConsole.noSeriesYet') : t('serverConsole.probeUnavailable')}
                  valueFormatter={(v, name) => (name === t('serverConsole.mspt') ? `${v.toFixed(1)} ms` : v.toFixed(1))}
                />
              </div>
            )}
          </Card>

        </div>

        {/* 右栏 38%：三卡合流——最近事件 + 关注事项 + 崩溃诊断同一条时间线。
            分栏模式下卡片绝对填充栅格格（absolute 子元素不参与行高计算），
            行动态时间线再长也只在自己的栏内滚动，不再把整行撑高拉长整页；
            行高由左栏（日志+图表）自然高度决定。窄屏堆叠模式走正常文档流。 */}
        <div className="lg:relative">
          <Card className="min-h-0 py-0 lg:absolute lg:inset-0">
            <div className="flex flex-none items-center justify-between gap-2 border-b px-3 py-2">
              <h2 className="text-sm font-semibold">{t('serverConsole.activityFeed')}</h2>
              <span className="text-[11px] text-muted-foreground">{t('serverConsole.activityFeedHint')}</span>
            </div>
            {activityFeed}
          </Card>
        </div>
      </div>
    </div>
  )
}
