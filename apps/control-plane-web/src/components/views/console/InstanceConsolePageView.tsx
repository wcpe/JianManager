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
import { Activity, memo, useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import {
  AlertTriangle,
  ChevronDown,
  ChevronUp,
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
import {
  Popover,
  PopoverAnchor,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
} from '@jianmanager/ui/components/popover'
import { PageShell } from '@jianmanager/ui/components/layout'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { TimeSeriesChart } from '@jianmanager/ui/charts/TimeSeriesChart'
import { InstanceOverviewLatestLogs } from './InstanceOverviewLatestLogs'
import { InstancePanelFrame } from './InstancePanelFrame'
import { InstanceMetricCard, type InstanceMetricSeriesMap, type SparklinePoint } from './InstanceMetricCard'
import { InstanceMetricSettingsPanel } from '@/components/views/instances/InstanceMetricSettingsPanel'
import { InstanceTaskSummary, LaunchSummary, type InstanceTaskProps } from './InstanceSummary'
import { InstancePaneLayout, type PaneControls } from './InstancePaneLayout'
import {
  DEFAULT_INSTANCE_METRIC_PREFERENCES,
  toggleInstanceChartMetric,
  type InstanceChartMetricKey,
  type InstanceMetricPreferences,
} from '@/lib/instances/instance-metric-prefs'
import { DEFAULT_INSTANCE_TAB_PREFERENCES } from '@/lib/instances/instance-tab-preferences'
import { formatNumber, formatUptime } from '@/components/views/console/console-kpi-parts'
import { ProbeMissingChip } from '@/components/views/console/metric-segment'
import { MetricSourceChips } from '@/components/views/instances/MetricSourceChips'
import { copyToClipboard } from '@/lib/shared/clipboard'
import type { LogEntry } from '@/lib/console/console-log-types'
import { instanceStatusGlowClass } from '@/lib/instances/instance-glow'
import { isInstanceProcessStopped } from '@/lib/metrics/metrics-source'
import { instanceLifecycleControls, instanceLifecyclePresentation } from '@/lib/instances/instance-lifecycle-status'
import { readLayout, rememberLayout } from '@/lib/instances/instance-layout'
import { useNarrowWorkspace, usePhoneScreen } from '@/lib/hooks/use-narrow-workspace'
import { isInstanceToolTab } from '@/lib/instances/instance-console-tabs'
import type { TabKey } from '@/lib/instances/instance-console-tabs'
import { readInstanceCpu, readTickMetrics, type InstanceMetricsData } from '@/lib/instances/instance-metrics'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { instanceStatusLevel } from '@jianmanager/ui/lib/threshold'

function lastPoint(points?: SparklinePoint[]): number | null {
  if (!points) return null
  for (let index = points.length - 1; index >= 0; index -= 1) {
    const value = points[index]?.value
    if (typeof value === 'number' && Number.isFinite(value)) return value
  }
  return null
}

function formatNetRate(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—'
  if (Math.abs(value) >= 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB/s`
  if (Math.abs(value) >= 1024) return `${Math.round(value / 1024)} KB/s`
  return `${Math.round(value)} B/s`
}

/** 状态栏网络读数用紧凑单位，避免窄卡片中挤压标签；完整单位保留在悬停提示中。 */
function formatNetRateCompact(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—'
  if (Math.abs(value) >= 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)}M`
  if (Math.abs(value) >= 1024) return `${Math.round(value / 1024)}K`
  return `${Math.round(value)}B`
}

/** 状态栏内存读数按 GB 缩写（如 4.1/8G），详情仍保留在悬停提示中。 */
function formatGbNumber(mb: number | null | undefined): string {
  if (mb == null || !Number.isFinite(mb)) return '—'
  const gb = mb / 1024
  return gb >= 10 ? `${Math.round(gb)}` : gb.toFixed(1).replace(/\.0$/, '')
}

function formatGb(mb: number | null | undefined): string {
  const value = formatGbNumber(mb)
  return value === '—' ? value : `${value}G`
}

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
  /** 仅在状态异常时提供到进程诊断的快捷入口。 */
  showProcessStatus?: () => void
}

/** 
 * 控制台页受控视图的 props（注入契约）。
 *
 * 命名约定：会触发取数的状态（`activeTab` / `mountedTabs`）一律归容器；
 * 纯展示态（指标条折叠、窄视口分支、页签溢出）留本视图，不出现在这里。
 */
export interface InstanceConsolePageViewProps extends InstanceTaskProps, PaneControls {
  /** 实例详情（页头标题/状态/端口/节点归属，以及操作按钮可用态的派生源）。 */
  instance: InstanceInfo
  /** 节点归属展示信息（缺 `name` 时回落「未知节点」文案）。 */
  node?: { name?: string; diskUsage?: number; memoryUsage?: number; cpuUsage?: number; offline?: boolean }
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
  /** 用户页签入口偏好：在页签设置悬浮面板中设置固定页签或恢复跟随上次选择。 */
  tabPreferenceMode?: 'follow-last' | 'fixed'
  onFixDefaultTab?: (tab: TabKey) => void
  onFollowLastTab?: () => void
  /** 页签显示顺序偏好；空间不足时由页签栏按实际宽度动态收纳到「更多」。 */
  tabOrder?: TabKey[]
  onTabOrderChange?: (tabOrder: TabKey[]) => void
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
  /** 顶部实时状态卡样式与读数显隐（按用户本地偏好注入）。 */
  metricPreferences?: InstanceMetricPreferences
  onMetricPreferencesChange?: (next: InstanceMetricPreferences) => void
  /** 顶部火花线与概览图表共用的历史点位。 */
  metricSeries?: InstanceMetricSeriesMap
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
  metrics,
  players,
  alertCount = 0,
  task,
  taskState,
  mcSemantics,
  visibleTabs,
  activeTab,
  layoutId,
  sideTabs = [],
  onMoveTab,
  onActiveTabChange,
  tabPreferenceMode = 'follow-last',
  onFixDefaultTab,
  onFollowLastTab,
  tabOrder = DEFAULT_INSTANCE_TAB_PREFERENCES.tabOrder,
  onTabOrderChange,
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
  metricPreferences = DEFAULT_INSTANCE_METRIC_PREFERENCES,
  onMetricPreferencesChange,
  metricSeries,
}: InstanceConsolePageViewProps) {
  const { t } = useTranslation()
  const phone = usePhoneScreen()
  const [metricSettingsOpen, setMetricSettingsOpen] = useState(false)
  // 热缓存中的其他实例也保留在 DOM 中，开关必须只关联当前面板的指标条。
  const metricStripId = useId()
  const stopped = isInstanceProcessStopped(instance.status)
  // 小屏和横持手机优先为操作留空间，手动偏好与桌面分别保存。停机摘要不覆盖运行时偏好。
  const compact = useNarrowWorkspace()
  const mode = compact ? 'compact' : 'desktop'
  const identity = [layoutId, instance.id, mode, stopped].join(':')
  const [statusBarState, setStatusBarState] = useState<{ identity: string; expanded: boolean }>()
  const statusBarExpanded = statusBarState?.identity === identity ? statusBarState.expanded
    : !stopped && (layoutId ? readLayout(layoutId)[mode] ?? !compact : !compact)
  const toggleMetrics = () => {
    setStatusBarState({ identity, expanded: !statusBarExpanded })
    if (layoutId && !stopped) rememberLayout(layoutId, { [mode]: !statusBarExpanded })
  }
  // 页签保活缓存：仅两栏可见页签随父层更新重渲染，已隐藏页签复用上次节点引用，
  // 避免每次切页都把已访问过的重型页签树重新协调一遍导致卡顿。
  const tabPanelCacheRef = useRef(new Map<TabKey, ReactNode>())
  const tabPanelInstanceRef = useRef(instance.id)
  // 实例切换时在渲染期重置缓存：缓存容器本身不参与渲染输出决策，属于保活缓存的基础设施。
  /* eslint-disable react-hooks/refs -- 页签保活缓存需跨渲染持有已访问页签节点，渲染期读写该 ref 不改变本次渲染分支 */
  if (tabPanelInstanceRef.current !== instance.id) {
    tabPanelInstanceRef.current = instance.id
    tabPanelCacheRef.current = new Map()
  }
  /* eslint-enable react-hooks/refs */

  const { pending, start: canStart, restart: canRestart, stop: canStop, kill: canKill } =
    instanceLifecycleControls(instance, node?.offline)
  // 在途任务保留禁用的启动入口和任务中心提示，避免用户误以为操作已消失。
  const showStart = canStart || (provisioning && !pending)
  const canRebuild = instance.status === 'DAMAGED' && !instance.importState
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
  const operationFailure = /^(?:停止|重启|强制停止|操作)失败/.test(startFailReason ?? '')
  const runningNotice = !operationFailure && instance.status === 'RUNNING' && lifecycle.kind === 'notice'
  const failureLabel = instance.importState === 'failed' ? t('importServer.incomplete')
    : operationFailure ? t('instances.lifecycle.lastOperationFailed')
    : runningNotice ? t('instanceOps.runningNotice') : t('serverConsole.lastStartFailed')
  const richMetricsAvailable = metrics?.probeAvailable ?? false
  const cpu = readInstanceCpu(metrics)
  const { tps, msptMillis, tpsLow, msptHigh } = readTickMetrics(metrics)
  const { netRx, netTx } = metricPreferences.visible
  const rx = lastPoint(metricSeries?.netRx)
  const tx = lastPoint(metricSeries?.netTx)
  const networkReading = (format: typeof formatNetRateCompact, space = '') => [
    netRx && `↓${space}${format(rx)}`,
    netTx && `↑${space}${format(tx)}`,
  ].filter(Boolean).join(' ')
  // 探针缺失芯片只在 MC 世界语义实例出现——非 MC 实例本不该有 ServerProbe，提示只会误导。
  const showProbeChip = mcSemantics && !richMetricsAvailable

  const linkTo = (args: InstanceConsoleLinkArgs) =>
    renderLink ? renderLink(args) : <a href={args.to} className={args.className}>{args.children}</a>

  const pressures = [
    [t('opsDetail.disk'), node?.diskUsage],
    [t('opsDetail.ram'), node?.memoryUsage],
    ['CPU', node?.cpuUsage],
  ] as const
  const warnings = pressures.flatMap(([name, usage]) =>
    usage != null && usage >= 0.9 ? [name + ' ' + (usage * 100).toFixed(1) + '%'] : [])
  const secondary = sideTabs[0]
  const activeTabIsTool = isInstanceToolTab(activeTab) || !!secondary
  const inlineIdentity = !stopped && !showLifecycleBanner
  const visible = metricPreferences.visible
  const memory = metrics?.memoryMb
  const brief = [
    visible.online && instance.type !== 'generic' && [t('serverConsole.online'), players.onlineAvailable ? String(players.online) + (players.maxAvailable ? '/' + players.maxPlayers : '') : '—'],
    visible.cpu && ['CPU', cpu == null ? '—' : Math.round(cpu) + '%'],
    visible.memory && [t('serverConsole.memory'), memory == null || memory < 0 ? '—' : memory < 1024 ? Math.round(memory) + 'M' : formatGb(memory)],
    visible.tps && mcSemantics && ['TPS', tps === null ? '—' : tps.toFixed(1)],
    visible.mspt && mcSemantics && ['MSPT', msptMillis === null ? '—' : msptMillis.toFixed(0) + 'ms'],
    (netRx || netTx) && [t('opsDetail.nodeNetwork'), networkReading(formatNetRateCompact)],
  ].filter((entry): entry is string[] => !!entry)
  const badge = (
    <StatusBadge
      level={pending ? 'warning' : instanceStatusLevel(instance.status)}
      label={pending ? t('instances.lifecycle.unconfirmed') : t(`instances.${instance.status.toLowerCase()}`, instance.status)}
      pulse={instance.status === 'STARTING' || instance.status === 'STOPPING'}
    />
  )
  const toggleLabel = stopped
    ? t(statusBarExpanded ? 'instanceOps.collapse' : 'instanceOps.expand')
    : t(statusBarExpanded ? 'serverConsole.collapseMetrics' : 'serverConsole.expandMetrics')


  return (
    // 普通详情页签继续按自然高度排列；终端、文件配置等工具页签由 Workspace 提供固定视口，
    // 页签内部自行收口滚动，避免输出内容把整页撑出可视区域。
    // 阶段 6 页面迁移：外壳改用布局层 PageShell 的 tool 变体（gap-0 p-0）。
    // data-page 由 PageShell spread 透传，e2e 的就绪信号依赖它。
    <PageShell variant="tool" data-page="instance-console" className="text-[13px] text-foreground">
      <div
        className={cn(
          'flex min-w-0 flex-col gap-1.5',
          // 手机上的底部工作区导航是 fixed 浮层，内容页签需要预留它的高度。
          // 工具页（终端/文件）有自己的固定视口与内部滚动，不能再压缩可用高度。
          !activeTabIsTool && 'pb-[calc(4.75rem+max(env(safe-area-inset-bottom),0.5rem))] sm:pb-0',
          // 工具页必须把剩余视口高度传给页签面板。没有这一级的 min-h-0 + flex-1，
          // 终端输出的虚拟列表会按全部日志高度撑开外层（远程实测超过 50,000px），
          // 输出区自身就没有滚动余量，底部命令栏也会被路由壳裁掉。
          activeTabIsTool && 'min-h-0 flex-1 overflow-hidden',
          activeTab === 'monitor' && !secondary && 'jm-monitor-viewport',
        )}
      >
        {startFailReason && (
          <div
            role="alert"
            className={cn(
              'flex max-h-[22dvh] shrink-0 items-start gap-2 overflow-auto rounded-md border px-3 py-2 text-xs [overflow-wrap:anywhere]',
              runningNotice ? 'border-status-warning/40 bg-status-warning/10 text-status-warning'
                : 'border-status-danger/40 bg-status-danger/10 text-status-danger',
            )}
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
        {/* 身份、进度和缩略读数占用稳定行高，过渡状态不能把终端向下顶。 */}
        <Popover open={metricSettingsOpen} onOpenChange={setMetricSettingsOpen}>
          <PopoverAnchor asChild>
            <Card
              data-testid="instance-status-bar"
              onContextMenu={(event) => {
                event.preventDefault()
                setMetricSettingsOpen(true)
              }}
              className={cn('@container min-w-0 flex-none gap-0 px-2.5 py-1.5 sm:px-3', instanceStatusGlowClass(instance.status))}
            >
              <div data-testid={!stopped ? 'instance-runtime-summary' : undefined}
                className={cn('min-w-0', inlineIdentity && '@5xl:flex @5xl:items-center @5xl:gap-3')}>
              <div className={cn('flex min-w-0 items-center gap-2 max-sm:min-h-10 max-sm:gap-1', inlineIdentity && '@5xl:contents')}>
                {!phone && badge}
                <h1 title={instance.name} className={cn('min-w-0 flex-1 text-base font-semibold tracking-tight lg:text-lg', inlineIdentity && '@5xl:max-w-[20%] @5xl:flex-none @5xl:text-base', 'truncate max-sm:line-clamp-2 max-sm:whitespace-normal max-sm:leading-5 max-sm:[overflow-wrap:anywhere]')}>
                  {instance.name}
                </h1>
                {alertCount > 0 && (
                  <button
                    type="button" className="flex h-8 shrink-0 items-center gap-1 text-xs text-status-warning hover:underline"
                    onClick={() => onActiveTabChange('overview')}
                    title={t('serverConsole.alertsCount', { count: alertCount })}
                    aria-label={t('serverConsole.alertsCount', { count: alertCount })}
                  >
                    <AlertTriangle className="size-3.5" />
                    <span className="max-lg:hidden">{t('serverConsole.alertsCount', { count: alertCount })}</span>
                    <span aria-hidden className="lg:hidden">{alertCount}</span>
                  </button>
                )}
                <div data-testid="instance-operate-actions" className="order-last ml-auto flex h-9 shrink-0 items-center gap-1 self-center max-sm:[&_button]:min-h-9 max-sm:[&_button]:min-w-9">
                  {showStart && (
                    <Button size="sm" className="h-7 gap-1 px-2 text-xs" aria-label={t('instances.start')} disabled={provisioning || !canOperate} data-testid="instance-operate-start" title={!canOperate ? t('permissions.operateDenied') : provisioning ? t('instances.provisioningBlocked') : t('instances.start')} onClick={actions.start}>
                      <Play className="size-3.5" />
                      <span className="hidden sm:inline">{t('instances.start')}</span>
                    </Button>
                  )}
                  {canRebuild && (
                    <Button size="sm" variant="ghost" className="h-7 gap-1 px-2 text-xs text-muted-foreground hover:bg-muted hover:text-foreground" aria-label={t('serverConsole.rebuild')} disabled={rebuilding || !canOperate} data-testid="instance-operate-rebuild" title={!canOperate ? t('permissions.operateDenied') : rebuilding ? t('serverConsole.rebuilding') : t('serverConsole.rebuild')} onClick={actions.rebuild}>
                      <Hammer className="size-3.5" />
                      <span className="hidden sm:inline">{t('serverConsole.rebuild')}</span>
                    </Button>
                  )}
                  {(canKill || canRebuild || showStart) && (
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button
                          size="sm"
                          variant="ghost"
                          aria-label={t('serverConsole.instanceOperations', '实例操作')}
                          title={t('serverConsole.instanceOperations', '实例操作')}
                          data-testid="instance-operate-menu"
                          className="h-7 gap-1 rounded-md bg-muted/50 px-2 text-xs font-normal text-foreground/75 hover:bg-muted hover:text-foreground data-[state=open]:bg-muted data-[state=open]:text-foreground"
                        >
                          <MoreHorizontal className="size-3.5" />
                          <span className="max-sm:hidden">{t('serverConsole.instanceOperations', '实例操作')}</span>
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end" className="w-44">
                        {showStart && (
                          <DropdownMenuItem disabled={provisioning || !canOperate} onClick={actions.start} data-testid="instance-operate-start-menu">
                            <Play className="size-3.5" />
                            {t('instances.start')}
                          </DropdownMenuItem>
                        )}
                        {canRebuild && (
                          <DropdownMenuItem disabled={rebuilding || !canOperate} onClick={actions.rebuild} data-testid="instance-operate-rebuild-menu">
                            <Hammer className="size-3.5" />
                            {t('serverConsole.rebuild')}
                          </DropdownMenuItem>
                        )}
                        {canRestart && (
                          <DropdownMenuItem disabled={!canOperate} onClick={actions.restart} data-testid="instance-operate-restart">
                            <RotateCw className="size-3.5" />
                            {t('serverConsole.restart')}
                          </DropdownMenuItem>
                        )}
                        {canStop && (
                          <DropdownMenuItem disabled={!canOperate} onClick={actions.stop} data-testid="instance-operate-stop">
                            <Square className="size-3.5" />
                            {t('serverConsole.stop')}
                          </DropdownMenuItem>
                        )}
                        {canKill && (
                          <DropdownMenuItem
                            disabled={!canOperate}
                            className="text-status-danger focus:text-status-danger"
                            onClick={actions.kill}
                            data-testid="instance-operate-kill"
                          >
                            <AlertTriangle className="size-3.5" />
                            {t('serverConsole.kill')}
                          </DropdownMenuItem>
                        )}
                        <DropdownMenuItem onClick={() => setMetricSettingsOpen(true)}>
                          <MoreHorizontal className="size-3.5" />
                          {t('serverConsole.metricStyleSettings', '指标样式设置')}
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  )}
                  <Button
                    type="button" size="sm" variant="outline"
                    aria-expanded={statusBarExpanded} aria-controls={metricStripId}
                    aria-label={toggleLabel} title={toggleLabel} data-testid="instance-metric-toggle"
                    className="h-8 gap-1.5 px-2 text-xs"
                    onClick={toggleMetrics}
                  >
                    {statusBarExpanded ? <ChevronUp className="size-4" /> : <ChevronDown className="size-4" />}
                    <span className="hidden sm:inline">{toggleLabel}</span>
                  </Button>
                </div>
              </div>
              {node && (node.offline || warnings.length > 0) && (
                <div aria-live="polite" data-testid="instance-node-warning"
                  className="flex flex-wrap items-center gap-x-2 rounded-md bg-status-warning/10 px-2 py-1 text-xs font-medium text-status-warning">
                  {node.offline ? t('opsDetail.nodeOffline') : t('opsDetail.nodeWarning', { details: warnings.join(' · ') })}
                </div>
              )}
              <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 text-xs">
                <div className="flex h-8 min-w-0 flex-1 items-center gap-1.5 whitespace-nowrap text-muted-foreground @3xl:flex-none">
                  {phone && badge}
                  <span className="max-w-32 truncate" title={node?.name}>{node?.name ?? t('console.unknownNode', { id: instance.nodeId })}</span>
                  <span className="font-mono tabular-nums">:{instance.serverPort || '—'}</span>
                  {statusBarExpanded && !stopped && (
                    <span className="shrink-0 font-mono tabular-nums" title={t('instanceOps.pid')}>
                      PID {instance.pid && instance.pid > 0 ? instance.pid : '—'}
                    </span>
                  )}
                  {!stopped && !showLifecycleBanner && (
                    <>
                      <span className="tabular-nums max-[479px]:hidden">{formatUptime(metrics?.uptimeSeconds)}</span>
                      <span className="hidden @lg:contents">
                        <MetricSourceChips metrics={metrics ?? {}} compact className="shrink-0 border-transparent bg-muted/50 px-1.5 py-0 text-[10px]" />
                        {showProbeChip && <ProbeMissingChip />}
                      </span>
                    </>
                  )}
                  {actions.showProcessStatus && (pending || instance.lifecycle?.circuitReason) && (
                    <button
                      type="button" className="min-w-0 truncate text-status-warning underline underline-offset-2"
                      title={instance.lifecycle?.circuitReason || instance.lifecycle?.pendingReason}
                      onClick={actions.showProcessStatus}
                    >
                      {t(instance.lifecycle?.circuitReason ? 'instances.lifecycle.restartSuspended' : 'instances.lifecycle.viewStatus')}
                    </button>
                  )}
                </div>
                <div hidden={statusBarExpanded && !showLifecycleBanner} className={cn(
                  'order-3 h-8 w-full min-w-0 items-center @3xl:order-2 @3xl:w-auto @3xl:flex-1',
                  statusBarExpanded && !showLifecycleBanner ? 'hidden' : 'flex',
                )}>
                  {showLifecycleBanner ? (
                    <div data-testid="instance-lifecycle-banner" data-lifecycle-kind={lifecycle.kind} role="status"
                      title={lifecycleDetail} className="flex min-w-0 items-center gap-1 text-status-warning">
                      <Loader2 className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" />
                      <span className="shrink-0 font-medium">{lifecycleLabel}</span>
                      <span className="truncate">{lifecycleDetail}</span>
                    </div>
                  ) : stopped ? <LaunchSummary instance={instance} compact /> : (
                    <div
                      data-testid="instance-compact-metrics" aria-label={t('instanceOps.compact')}
                      className="flex w-full min-w-0 items-center gap-3 overflow-x-auto whitespace-nowrap tabular-nums [scrollbar-width:none] max-sm:gap-2"
                    >
                      {brief.length ? brief.map(([label, value], index) => (
                        <span key={label} className={cn('inline-flex shrink-0 items-baseline gap-1 text-muted-foreground',
                          index >= 3 && 'max-[359px]:hidden', index >= 4 && 'max-[479px]:hidden', index >= 5 && 'max-[579px]:hidden',
                        )}>
                          {label}<strong className="font-mono font-semibold text-foreground">{value}</strong>
                        </span>
                      )) : <span className="text-muted-foreground">{t('instanceOps.noLive')}</span>}
                    </div>
                  )}
                </div>
                <div className="order-2 ml-auto flex max-w-[44%] shrink-0 justify-end @3xl:order-3 @3xl:max-w-[24%]">
                  <InstanceTaskSummary task={task} taskState={taskState} link={linkTo} />
                </div>
              </div>
              </div>
              <div
                id={metricStripId}
                hidden={!statusBarExpanded}
                className="mt-1 max-h-[min(32dvh,20rem)] space-y-2 overflow-y-auto overscroll-contain border-t pt-1.5"
              >
                {showLifecycleBanner && <p className="break-words text-xs text-status-warning">{lifecycleDetail}</p>}
                {stopped ? <LaunchSummary instance={instance} /> : (
                <div
                  data-testid="instance-metric-strip"
                  title={t('serverConsole.metricRightClickHint', '右键设置样式')}
                  className="grid w-full min-w-0 grid-cols-2 items-stretch gap-1.5 sm:grid-cols-3 @min-[760px]:grid-cols-[repeat(auto-fit,minmax(112px,1fr))] [@media(max-height:640px)]:flex [@media(max-height:640px)]:overflow-x-auto [@media(max-height:640px)]:[&>*]:min-w-28"
                >
                  {metricPreferences.visible.tps && mcSemantics && (
                    <InstanceMetricCard
                      metric="tps"
                      label={t('serverConsole.tps')}
                      value={tps !== null ? tps.toFixed(1) : t('metrics.unavailable')}
                      points={metricSeries?.tps}
                      style={metricPreferences.style}
                      color="var(--chart-1)"
                      tone={tpsLow ? 'warn' : undefined}
                      testId="instance-metric-card-tps"
                      className="xl:min-w-0 xl:flex-1"
                    />
                  )}
                  {metricPreferences.visible.mspt && mcSemantics && (
                    <InstanceMetricCard
                      metric="mspt"
                      label={t('serverConsole.mspt')}
                      value={msptMillis !== null ? `${msptMillis.toFixed(0)}ms` : t('metrics.unavailable')}
                      points={metricSeries?.mspt}
                      style={metricPreferences.style}
                      color="var(--chart-2)"
                      tone={msptHigh ? 'danger' : undefined}
                      testId="instance-metric-card-mspt"
                      className="xl:min-w-0 xl:flex-1"
                    />
                  )}
                  {metricPreferences.visible.online && (
                    <InstanceMetricCard
                      metric="online"
                      label={t('serverConsole.online')}
                      value={players.onlineAvailable ? `${players.online}/${players.maxAvailable ? players.maxPlayers : '—'}` : t('metrics.unavailable')}
                      points={metricSeries?.online}
                      style={metricPreferences.style}
                      color="var(--chart-3)"
                      testId="instance-metric-card-online"
                      className="xl:min-w-0 xl:flex-1"
                    />
                  )}
                  {metricPreferences.visible.cpu && (
                    <InstanceMetricCard
                      metric="cpu"
                      label={t('serverConsole.cpu')}
                      value={cpu == null ? t('metrics.unavailable') : `${Math.round(cpu)}%`}
                      points={metricSeries?.cpu}
                      style={metricPreferences.style}
                      color="var(--chart-4)"
                      tone={cpu != null && cpu > 85 ? 'warn' : undefined}
                      testId="instance-metric-card-cpu"
                      className="xl:min-w-0 xl:flex-1"
                    />
                  )}
                  {metricPreferences.visible.memory && (
                    <InstanceMetricCard
                      metric="memory"
                      label={t('serverConsole.memory')}
                      value={memory == null || memory < 0 ? t('metrics.unavailable') : (metrics?.heapMaxMb ?? 0) > 0 ? `${formatGbNumber(metrics?.memoryMb)}/${formatGb(metrics?.heapMaxMb)}` : `${formatNumber(metrics?.memoryMb, 0)}M`}
                      points={metricSeries?.memory}
                      style={metricPreferences.style}
                      color="var(--chart-5)"
                      testId="instance-metric-card-memory"
                      className="xl:min-w-0 xl:flex-1"
                    />
                  )}
                  {(netRx || netTx) && (
                    <InstanceMetricCard
                      metric="network"
                      label={t('opsDetail.nodeNetwork')}
                      value={networkReading(formatNetRateCompact)}
                      hint={`${t('opsDetail.nodeNetwork')} ${networkReading(formatNetRate, ' ')}`}
                      points={netRx ? metricSeries?.netRx : metricSeries?.netTx}
                      style={metricPreferences.style}
                      color="var(--chart-2)"
                      testId="instance-metric-card-network"
                    />
                  )}
                </div>
                )}
              </div>
            </Card>
          </PopoverAnchor>
          <PopoverContent
            align="end"
            side="bottom"
            sideOffset={6}
            collisionPadding={12}
            className="max-h-[min(78vh,580px)] w-[min(460px,calc(100vw-24px))] overflow-y-auto p-3"
          >
            <PopoverHeader className="mb-3 gap-0.5 pr-6">
              <PopoverTitle className="text-sm">{t('instanceMetricSettings.dialogTitle', '实例指标样式')}</PopoverTitle>
              <PopoverDescription className="text-[11px] leading-relaxed">
                {t('instanceMetricSettings.popoverDescription', '调整即时生效，可直接观察上方状态栏；点击空白处关闭。')}
              </PopoverDescription>
            </PopoverHeader>
            <InstanceMetricSettingsPanel
              value={metricPreferences}
              onChange={(next) => onMetricPreferencesChange?.(next)}
              idPrefix="instance-metric-popover"
              className="space-y-3"
            />
          </PopoverContent>
        </Popover>

        <InstancePaneLayout
          layoutId={layoutId}
          sideTabs={sideTabs}
          onMoveTab={onMoveTab}
          visibleTabs={visibleTabs}
          activeTab={activeTab}
          onActiveTabChange={onActiveTabChange}
          tabOrder={tabOrder}
          onTabOrderChange={onTabOrderChange}
          tabPreferenceMode={tabPreferenceMode}
          onFixDefaultTab={onFixDefaultTab}
          onFollowLastTab={onFollowLastTab}
        >

        {/* 页签 keep-alive：访问过的页签全部保持挂载，非活跃者 Activity 隐藏——
            DOM/本地状态（终端缓冲、文件树展开态、未保存草稿）保留，轮询自动暂停。
            保活集合由容器持有（它会改变子组件取数）；本视图只渲染外壳，内容经 renderTabPanel 注入。
：仅渲染画像可见 Tab（实例加载后画像可能收窄，须过滤掉残留的旧 mounted 项）。 */}
        {/* eslint-disable react-hooks/refs -- 页签保活缓存按需在渲染期写入并复用上次节点引用，属 keep-alive 的刻意实现 */}
        {mountedTabs.filter((tab) => visibleTabs.includes(tab)).map((tab) => {
          const active = tab === activeTab || tab === secondary
          const cache = tabPanelCacheRef.current
          if (active || !cache.has(tab)) cache.set(tab, renderTabPanel(tab))
          const cardLikeTab = isInstanceToolTab(tab)
          const isResourceTab = tab === 'resource'
          return (
            <Activity key={tab} mode={active ? 'visible' : 'hidden'}>
              {/* 自然高度页面不再把页签锁进视口；终端、文件、监控等卡片型页签保留
                  稳定最小高度并隐藏外溢，让卡片内部的输出区/文件树自行滚动。
                  概览、玩家、备份等纵向页签按内容自然撑高，由 Workspace 整页滚动。
                  文件配置与终端共用剩余视口，避免按固定偏移推算高度。 */}
              <div
                id={`instance-tabpanel-${tab}`}
                role="tabpanel"
                aria-labelledby={`instance-tab-${tab}`}
                data-testid={isResourceTab ? 'instance-resource-panel' : undefined}
                className={cn(
                  'flex min-w-0 flex-col',
                  secondary && 'row-start-2',
                  secondary && !cardLikeTab && 'rounded-md border bg-card',
                  secondary && (tab === secondary ? 'col-start-2' : 'col-start-1'),
                  secondary && !cardLikeTab && 'p-2',
                  active ? (cardLikeTab ? 'min-h-0 flex-1' : 'min-h-0') : 'hidden',
                  // 监控分区按内容自然排版，整个页签共享一个滚动区。
                  tab === 'monitor' || (secondary && !cardLikeTab)
                    ? 'overflow-y-auto overscroll-y-contain'
                    : isResourceTab || cardLikeTab ? 'overflow-hidden' : 'overflow-visible',
                )}
              >
                {cache.get(tab)}
              </div>
            </Activity>
          )
        })}
        {/* eslint-enable react-hooks/refs */}
        </InstancePaneLayout>
      </div>


      {/* 强杀二次确认：与实例列表页同款 DangerConfirm，组管理员及以上可确认。 */}
      {killConfirmDialog}
    </PageShell>
  )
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
  logHours?: 1 | 24
  onLogHoursChange?: (hours: 1 | 24) => void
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
  /** 概览趋势图可额外叠加的历史序列与显示偏好。 */
  metricSeries?: InstanceMetricSeriesMap
  metricPreferences?: InstanceMetricPreferences
  onMetricPreferencesChange?: (next: InstanceMetricPreferences) => void
}

/** 
 * 概览页签面板（447·448）。
 *
 * 纯展示 + 派生计算：KPI 卡、TPS/MSPT 历史曲线（包层 TimeSeriesChart，带 tooltip 与十字轴时间点钻取）、
 * 日志预览表与右栏「动态与告警」流。所有数据、时序点位与日志都由容器注入——本面板不取数。
 */
export const InstanceConsoleOverviewPanel = memo(function InstanceConsoleOverviewPanel({
  instanceId,
  metrics,
  logs,
  logHours,
  onLogHoursChange,
  logsLoading,
  logsIncomplete,
  logsError,
  probeConnected,
  mcSemantics,
  tpsPoints,
  msptPoints,
  activityFeed,
  renderLink,
  metricSeries,
  metricPreferences = DEFAULT_INSTANCE_METRIC_PREFERENCES,
  onMetricPreferencesChange,
}: InstanceConsoleOverviewPanelProps) {
  const { t } = useTranslation()
  const hasProbe = metrics?.probeAvailable ?? false
  // 代理和通用进程默认展示 CPU。图例只允许切换当前实例适用的序列。
  const selection = metricPreferences.chartVisible
  const chartVisible = !mcSemantics && !selection.cpu && !selection.memory ? { ...selection, cpu: true } : selection
  const items: { key: InstanceChartMetricKey; name: string; points: SparklinePoint[]; color: string }[] = [
    { key: 'tps', name: t('serverConsole.tps'), points: tpsPoints, color: 'var(--chart-1)' },
    { key: 'mspt', name: t('serverConsole.mspt'), points: msptPoints, color: 'var(--chart-2)' },
    { key: 'online', name: t('serverConsole.onlinePlayersChart'), points: metricSeries?.online ?? [], color: 'var(--chart-3)' },
    { key: 'cpu', name: t('serverConsole.cpuChart'), points: metricSeries?.cpu ?? [], color: 'var(--chart-4)' },
    { key: 'memory', name: t('serverConsole.memoryChart'), points: metricSeries?.memory ?? [], color: 'var(--chart-5)' },
  ]
  const available = mcSemantics ? items : items.filter(({ key }) => key === 'cpu' || key === 'memory')
  const overviewChartSeries = available
    .filter((item) => chartVisible[item.key] && item.points.some((point) => point.value != null))
    .map((item, index) => ({ ...item, axis: index === 0 ? 'left' as const : 'right' as const }))
  const toggleSeries = (key: InstanceChartMetricKey) => {
    if (chartVisible[key] && !available.some((item) => item.key !== key && chartVisible[item.key])) return
    onMetricPreferencesChange?.(toggleInstanceChartMetric({ ...metricPreferences, chartVisible }, key))
  }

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
    // 概览按内容自然撑开，不再用 flex-1/绝对定位把右栏锁在首屏剩余高度内：
    // 动态与告警、最近日志有多少展示多少，由外层页签滚动承载，避免内部再截断。
    <div className="@container/overview flex min-w-0 flex-col gap-3">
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

      {/* 仅按实际可用宽度分栏，概览在双栏或窄屏下保持单列，
          避免图表、日志和动态栏被压成不可读的窄列。 */}
      <div data-testid="instance-overview-layout" className="grid min-w-0 items-start gap-2 @min-[940px]/overview:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)] @min-[940px]/overview:gap-3">
        <div className="flex min-w-0 flex-col gap-3">
          <InstancePanelFrame
            title={mcSemantics ? `${t('serverConsole.tps')} / ${t('serverConsole.mspt')}` : t('instanceOps.resourceTrend')}
            className="min-h-[140px]"
          >
              <div className="px-2 py-2">
                <div className="mb-2 flex flex-wrap items-center gap-1.5">
                  {available.map((item) => {
                    const active = chartVisible[item.key]
                    return (
                      <button
                        key={item.key}
                        type="button"
                        aria-pressed={active}
                        data-testid={`overview-series-toggle-${item.key}`}
                        onClick={() => toggleSeries(item.key)}
                        className={cn(
                          'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] transition-colors max-sm:min-h-8',
                          active ? 'border-primary/40 bg-primary/10 text-primary' : 'border-border text-muted-foreground hover:bg-muted/50',
                        )}
                      >
                        <span aria-hidden className={cn('size-1.5 rounded-full', active ? 'bg-current' : 'bg-muted-foreground/30')} />
                        {item.name}
                      </button>
                    )
                  })}
                </div>
                <div ref={chartBoxRef} className="h-[180px] min-h-[160px] sm:h-[220px]">
                  <TimeSeriesChart
                    series={overviewChartSeries}
                    yDomain={overviewChartSeries[0]?.key === 'tps' ? [0, 20] : [0, 'auto']}
                    height={chartHeight}
                    emptyHint={!mcSemantics || hasProbe ? t('serverConsole.noSeriesYet') : t('serverConsole.probeUnavailable')}
                    valueFormatter={(v, name) => {
                      if (name === t('serverConsole.mspt')) return `${v.toFixed(1)} ms`
                      if (name === t('serverConsole.cpuChart', 'CPU 占用')) return `${v.toFixed(1)}%`
                      if (name === t('serverConsole.memoryChart', '内存占用')) return `${v.toFixed(1)}%`
                      return name ? v.toFixed(1) : String(Number(v.toFixed(3)))
                    }}
                  />
                </div>
              </div>
          </InstancePanelFrame>
          <InstanceOverviewLatestLogs
            logs={logs}
            hours={logHours}
            onHoursChange={onLogHoursChange}
            isLoading={logsLoading}
            isIncomplete={logsIncomplete}
            isError={logsError}
            renderLink={(args) => {
              const link = { ...args, to: `/logs?instanceId=${instanceId}` }
              return renderLink ? renderLink(link) : <a href={link.to} className={link.className}>{link.children}</a>
            }}
          />

        </div>

        {/* 右栏 38%：动态与告警按内容自然撑高，不再绝对填充到左栏高度——
            较长的事件流与崩溃证据完整展示，由页签外层统一滚动。 */}
        <div className="min-w-0">
          <InstancePanelFrame
            title={t('serverConsole.activityFeed')}
            actions={<span className="text-[11px] text-muted-foreground">{t('serverConsole.activityFeedHint')}</span>}
            className="min-w-0"
          >
            {activityFeed}
          </InstancePanelFrame>
        </div>
      </div>
    </div>
  )
})
