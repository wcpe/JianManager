// 展示主体已回迁应用侧（迁包已撤销）：页头（状态/标题/操作/指标条）、页签栏与概览面板都在包内；
// 本层保留路由参数解析、取数分发、keep-alive 生命周期宿主与各页签子组件的接线。
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Card } from '@jianmanager/ui/components/card'
import { Button } from '@jianmanager/ui/components/button'
import { cn } from '@jianmanager/ui'
import { Check } from 'lucide-react'

import { useInstance, useInstanceEnv, useKillInstance, useRecheckInstance, useRebuildInstance, useRestartInstance, useStartInstance, useStopInstance, useUpdateInstance, isProvisioningInstance, isRebuildingInstance } from '@/api/instances'
import { useInstanceTask } from '@/api/tasks'
import { useOnlinePlayers } from '@/api/players'
import { useNodeJDKs } from '@/api/jdks'
import { usePermissionsStore } from '@/stores/permissions'
import { useAuthStore } from '@/stores/auth'
import { runtimeDriftOf } from '@/lib/runtime-assets/runtime-drift'
import { InstancePlayerTrail } from './InstancePlayerTrail'
import InstanceImpact from './InstanceImpact'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { useInstanceMetrics, useMetricSeries, type InstanceMetricsData, type MetricSeriesResponse } from '@/api/metrics'
import { useLogsFederation } from '@/api/logFederation'
import { useInstanceQuota } from '@/api/quota'
import { useBinaryVersion } from '@/api/binaryVersion'
import { useConfigSurface } from '@/api/configSurface'
import type { ConfigSurfaceItem } from '@/lib/config-explorer/config-surface'
import { useProbeUpdateStatus } from '@/api/probe'
import type { LogEntry } from '@/api/logs'
import { useNodes } from '@/api/nodes'
import { buildWatchItems } from '@/components/views/console/console-kpi-parts'
import { InstanceConsoleOverviewPanel, InstanceConsolePageView } from '@/components/views/console/InstanceConsolePageView'
import { InstanceLifecyclePanel } from '@/components/views/console/InstanceLifecyclePanel'
import type { InstanceConsoleLinkArgs } from '@/components/views/console/InstanceConsolePageView'
import {
  InstanceSettingsHeading,
  InstanceSettingsNotice,
  InstanceSettingsWorkspace,
  SettingsBlockTitle,
  SettingsCheckRow,
  SettingsMetricCard,
  SettingsStatusChip,
  SettingsStepRow,
} from '@/components/views/console/InstanceSettingsWorkspace'
import {
  readInstanceSettingsSection,
  settingsSectionVisible,
  type InstanceSettingsSectionKey,
} from '@/lib/instances/instance-settings-sections'
import {
  classifyProbeStatus,
  formatInstanceUptime,
  instanceStatusReason,
  summarizeConfigSurface,
} from '@/lib/instances/instance-settings-summary'
import { useNarrowWorkspace } from '@/lib/hooks/use-narrow-workspace'
import { changePane, readSideTabs } from '@/lib/instances/instance-panes'
import { readActiveTab, TAB_CARD_TYPE, TAB_KEYS, visibleTabsFor } from '@/lib/instances/instance-console-tabs'
import type { TabKey } from '@/lib/instances/instance-console-tabs'
import {
  legacyMonitorTabToSection,
  visibleMonitorSections,
  readMonitorSection,
  type MonitorSectionKey,
} from '@/lib/instances/instance-monitor-sections'
import { instanceLifecycleControls, instanceLifecyclePresentation } from '@/lib/instances/instance-lifecycle-status'
import { useInstanceCapabilities, hasCapability } from '@/lib/instances/capabilities'
import { canRequestObservedRegions, isInstanceProcessStopped } from '@/lib/metrics/metrics-source'
import InstanceActivityFeed from './InstanceActivityFeed'
import InstanceBackupSegment from './InstanceBackupSegment'
import InstancePlayersSegment from './InstancePlayersSegment'
import InstanceResourceSegment from './InstanceResourceSegment'
import BcSegment from './BcSegment'
import BcPlayersPanel from './BcPlayersPanel'
import BinaryVersionPanel from './BinaryVersionPanel'
import InstanceConfigSurfacePanel from './InstanceConfigSurfacePanel'
import InstanceEnvSegment from './InstanceEnvSegment'
import QuotaPanel from './QuotaPanel'
import SnapshotPanel from './SnapshotPanel'
import GenericConfigSegment from './GenericConfigSegment'
import PluginManager from '@/components/plugins/PluginManager'
import ProbeSettingsSegment from './ProbeSettingsSegment'
import MonitorTabSegment from './MonitorTabSegment'
import { LaunchParamsPanel } from '@/components/views/instances/BinarySegment'
import { RuntimeDriftBanner } from './RuntimeDriftNotice'
import WorkspaceCardBody from './WorkspaceCardBody'
import { recordRecentServer } from '@/lib/console/server-selection'
import {
  fixInstanceTab,
  followLastInstanceTab,
  readInstanceTabPreferences,
  rememberInstanceTab,
  legacySettingsSection,
  resolveInstanceTab,
  setInstanceTabOrder,
  type InstanceTabPreferences,
} from '@/lib/instances/instance-tab-preferences'
import {
  readInstanceMetricPreferences,
  readLastTabForInstance,
  rememberLastTabForInstance,
  writeInstanceMetricPreferences,
  type InstanceMetricPreferences,
} from '@/lib/instances/instance-metric-prefs'

import { layoutKey, readLayout, rememberLayout } from '@/lib/instances/instance-layout'

interface InstanceConsolePageProps {
  instanceId: number
}

export default function InstanceConsolePage({ instanceId }: InstanceConsolePageProps) {
  const { t } = useTranslation()
  const location = useLocation()
  const [searchParams, setSearchParams] = useSearchParams()
  const claimsUserId = useAuthStore((s) => s.claimsUserId)
  const [tabPreferenceOverride, setTabPreferenceOverride] = useState<{ userId: number | null; value: InstanceTabPreferences } | null>(null)
  const tabPreferences = useMemo(
    () => tabPreferenceOverride?.userId === claimsUserId
      ? tabPreferenceOverride.value
      : readInstanceTabPreferences(claimsUserId),
    [claimsUserId, tabPreferenceOverride],
  )
  const updateTabPreferences = (value: InstanceTabPreferences) => {
    setTabPreferenceOverride({ userId: claimsUserId, value })
  }
  const [metricPreferenceOverride, setMetricPreferenceOverride] = useState<{ userId: number | null; value: InstanceMetricPreferences } | null>(null)
  const metricPreferences = useMemo(
    () => metricPreferenceOverride?.userId === claimsUserId
      ? metricPreferenceOverride.value
      : readInstanceMetricPreferences(claimsUserId),
    [claimsUserId, metricPreferenceOverride],
  )
  const updateMetricPreferences = useCallback((value: InstanceMetricPreferences) => {
    writeInstanceMetricPreferences(claimsUserId, value)
    setMetricPreferenceOverride({ userId: claimsUserId, value })
  }, [claimsUserId])
  const { data: detail, isLoading: instanceLoading, isError: instanceError, refetch: refetchInstance } = useInstance(instanceId)
  const instance = detail?.id === instanceId ? detail : undefined
  const profile = useInstanceCapabilities(instance)
  const visibleTabs = useMemo(
    () => (instance ? visibleTabsFor(profile.capabilities) : TAB_KEYS),
    [instance, profile],
  )
  const monitorSections = useMemo(
    () => visibleMonitorSections(profile.capabilities),
    [profile],
  )
  const rawTab = searchParams.get('tab')
  const legacySettings = legacySettingsSection(searchParams)
  const hasExplicitTab = searchParams.has('tab') || searchParams.has('seg')
  const manualOverviewForCurrentInstance = !hasExplicitTab && location.state && (location.state as { instanceTabManual?: number }).instanceTabManual === instanceId
  const entryPreferences = manualOverviewForCurrentInstance
    ? { ...tabPreferences, mode: 'follow-last' as const }
    : tabPreferences
  const activeTab: TabKey = instance
    ? resolveInstanceTab({
        searchParams,
        preferences: entryPreferences,
        visibleTabs,
        instanceLastTab: readLastTabForInstance(claimsUserId, instanceId),
      })
    : 'overview'

  const narrow = useNarrowWorkspace()
  const layoutId = layoutKey(claimsUserId, instanceId)
  const sideTabs = useMemo(() => narrow ? [] : readSideTabs(searchParams, activeTab, visibleTabs),
    [activeTab, narrow, searchParams, visibleTabs])
  const secondary = sideTabs[0]
  const isOpen = (tab: TabKey) => activeTab === tab || secondary === tab
  const overviewVisible = isOpen('overview')
  const sectionFor = (tab: TabKey) => searchParams.get(secondary === tab ? 'sideSection' : 'section')
  const settingsSection = legacySettings ?? readInstanceSettingsSection(sectionFor('settings'), instance?.type)
  const requestedMonitorSection = legacyMonitorTabToSection(rawTab ?? '', monitorSections) ?? sectionFor('monitor')
  const monitorSection = readMonitorSection(requestedMonitorSection, monitorSections)

  // 裸实例入口补回显式 tab，避免刷新后偏好再次参与解析；概览保持旧的无 query URL。
  useEffect(() => {
    if (!instance || hasExplicitTab) return
    const next = new URLSearchParams(searchParams)
    const saved = readLayout(layoutId).side.filter(tab => visibleTabs.includes(tab) && tab !== activeTab)
    if (!next.has('side') && saved.length) next.set('side', saved.join(','))
    if (activeTab === 'overview' && !next.has('side')) return
    next.set('tab', activeTab)
    setSearchParams(next, { replace: true })
  }, [activeTab, hasExplicitTab, instance, layoutId, searchParams, setSearchParams, visibleTabs])

  // 旧资源分段归入设置页，显式的结构化配置入口保持原样。
  // 原 metrics/process/health 三个顶级页签收拢到「监控」并保留二级锚点。
  useEffect(() => {
    if (!instance) return
    const monitor = legacyMonitorTabToSection(rawTab ?? '', monitorSections)
    if (!monitor && !legacySettings) return
    const next = new URLSearchParams(searchParams)
    if (legacySettings) {
      next.set('tab', 'settings')
      next.set('section', legacySettings)
    } else if (monitor) {
      next.set('tab', 'monitor')
      next.set('section', monitor)
    }
    next.delete('seg')
    setSearchParams(next, { replace: true })
  }, [instance, legacySettings, monitorSections, rawTab, searchParams, setSearchParams])

  // 监控页二级分区归一化：无可见分区时清掉遗留 section；
  // 有可见分区时把旧别名或越界值改写为当前解析出的合法分区，避免 URL 与页内高亮脱节。
  useEffect(() => {
    if (!instance || activeTab !== 'monitor') return
    if (legacyMonitorTabToSection(searchParams.get('tab') ?? '') !== null) return
    const currentSection = searchParams.get('section')
    if (monitorSections.length === 0) {
      if (currentSection === null) return
      const next = new URLSearchParams(searchParams)
      next.delete('section')
      setSearchParams(next, { replace: true })
      return
    }
    if (currentSection === null) return
    const isAlias = currentSection === 'process' || currentSection === 'health'
    const isVisible = monitorSections.includes(currentSection as MonitorSectionKey)
    if (!isAlias && isVisible) return
    if (currentSection === monitorSection) return
    const next = new URLSearchParams(searchParams)
    next.set('section', monitorSection)
    setSearchParams(next, { replace: true })
  }, [activeTab, instance, monitorSections, monitorSection, searchParams, setSearchParams])

  // 非监控/非设置页签不保留二级分区参数，避免刷新或分享链接携带已无关的 section；
  // 设置页与导航共用同一解析结果，旧深链先由上方的迁移逻辑处理。
  useEffect(() => {
    if (!instance) return
    if (activeTab === 'settings') {
      if (rawTab !== 'settings') return
      const current = searchParams.get('section')
      if (current === null || current === settingsSection) return
      const next = new URLSearchParams(searchParams)
      next.set('section', settingsSection)
      setSearchParams(next, { replace: true })
      return
    }
    if (activeTab === 'monitor' || !searchParams.has('section')) return
    const next = new URLSearchParams(searchParams)
    next.delete('section')
    setSearchParams(next, { replace: true })
  }, [activeTab, instance, rawTab, searchParams, setSearchParams, settingsSection])

  // 访问过即保活：渲染期把新激活页签并入集合（React 官方「渲染期间调整状态」模式）。
  const [mountedTabs, setMountedTabs] = useState<TabKey[]>([activeTab])
  if (!mountedTabs.includes(activeTab) || (secondary && !mountedTabs.includes(secondary))) {
    setMountedTabs([...new Set([...mountedTabs, activeTab, ...(secondary ? [secondary] : [])])])
  }
  // 实例切换时丢弃上一个实例的插件配置定位请求，避免保活页签串用路径。
  const [configRequest, setConfigRequest] = useState<{ instanceId: number; path: string }>()
  if (configRequest && configRequest.instanceId !== instanceId) setConfigRequest(undefined)
  const { data: nodes = [] } = useNodes({ refetchInterval: 30_000 })
  // 页头与监控页共用一条采样，只在指标趋势分区请求额外的区域快照。
  const viewingTrends = isOpen('monitor') && monitorSection === 'metrics'
  const live = !!instance && !isInstanceProcessStopped(instance.status)
  const { data: lastMetrics } = useInstanceMetrics(
    instanceId, live, viewingTrends && canRequestObservedRegions(profile, instance?.status),
  )
  const metrics = live ? lastMetrics : undefined
  // 概览最近日志快照：复用 VL 联邦查询；只在概览可见时刷新，不建立尾随通道。
  // 原因：CP `logs` 表正在废弃（正文与业务数据混库、关键词检索全表扫），
  // 而实例日志的权威副本本就在 Worker 的 VL 里。
  // 注意：实例停机不影响本查询——Worker 仍在跑、VL 数据仍在。
  const [logHours, setLogHours] = useState<1 | 24>(1)
  const [overviewLogTime, setOverviewLogTime] = useState(() => Date.now())
  useEffect(() => {
    if (!overviewVisible) return
    const timer = window.setInterval(() => setOverviewLogTime(Date.now()), 10_000)
    return () => window.clearInterval(timer)
  }, [overviewVisible])
  const overviewLogWindow = useMemo(() => ({
    instanceId,
    limit: 40,
    from: new Date(overviewLogTime - logHours * 3_600_000).toISOString(),
    to: new Date(overviewLogTime).toISOString(),
  }), [instanceId, overviewLogTime, logHours])
  const { data: logFederation, isLoading: logsLoading, isError: logsError } = useLogsFederation(
    overviewLogWindow,
    { enabled: overviewVisible, refetchInterval: false },
  )
  const logs = useMemo<LogEntry[]>(() => {
    const items = logFederation?.response.items
    if (!Array.isArray(items)) return []
    return items.map((raw, index) => {
      const o = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
      return {
        id: typeof o.id === 'number' ? o.id : -(index + 1),
        source: 'instance',
        level: typeof o.level === 'string' ? o.level.toLowerCase() : 'info',
        instanceId,
        instanceUuid: instance?.uuid ?? '',
        nodeId: 0,
        message: typeof o.message === 'string' ? o.message : typeof o._msg === 'string' ? o._msg : '',
        time: typeof o.event_time_utc === 'string' ? o.event_time_utc : '',
      } satisfies LogEntry
    })
  }, [logFederation, instanceId, instance?.uuid])

  const recheck = useRecheckInstance()
  const restart = useRestartInstance()
  const stop = useStopInstance()
  const start = useStartInstance()
  const kill = useKillInstance()
  const rebuild = useRebuildInstance()
  // 首批写门禁：无 instance.operate 时主操作按钮禁用（平台管理员 hasPerm 恒 true）。
  const canReadTasks = usePermissionsStore(s => s.hasPerm('task.read'))
  const recentTask = useInstanceTask(instanceId, canReadTasks && instance?.id === instanceId)
  const canReadNodes = usePermissionsStore((s) => s.hasPerm('node.read'))
  const { data: jdks } = useNodeJDKs(canReadNodes && instance?.jdkId ? instance.nodeId : 0)
  const jdk = jdks?.find((item) => item.id === instance?.jdkId)
  const canOperate = usePermissionsStore((s) => s.hasPerm('instance.operate'))
  const canWrite = usePermissionsStore((s) => s.hasPerm('instance.write'))
  const canReadConfigs = usePermissionsStore((s) => s.hasPerm('file.read') && s.hasPerm('instance.read'))
  // 强杀走统一危险操作确认，不直发请求。
  const [killConfirmOpen, setKillConfirmOpen] = useState(false)
  // 重建同属不可逆破坏性操作，确认后才下发重建请求。
  const [rebuildConfirmOpen, setRebuildConfirmOpen] = useState(false)
  // 启/停/重启也要二次确认：单次误点会直接踢掉在线玩家并停服，而列表页已有同样口径的
  // 确认流程（见 InstancesPage 的 DangerConfirm）。详情页原先直接 mutate，安全语义不一致。
  const [lifecycleConfirm, setLifecycleConfirm] = useState<'start' | 'stop' | 'restart' | null>(null)

  // 直接经路由/深链进入实例也计入「最近打开」（与选择器/侧栏常驻列同一存储）；
  // store 侧对内容未变的写入不广播，轮询刷新不会造成订阅方空转。
  useEffect(() => {
    if (instance) recordRecentServer(instance)
  }, [instance])

  const node = nodes.find((n) => n.id === instance?.nodeId)
  // 顶部实时卡片与概览图表共用的历史点位；实例维度按 UUID，网络速率按所属节点读取。
  const headerInstanceSeries = useMetricSeries({
    scope: 'instance',
    targetId: instance?.uuid ?? '',
    range: '1h',
    metrics: ['inst_tps', 'inst_mspt', 'inst_players_online', 'inst_cpu_pct', 'inst_heap_used', 'inst_heap_max', 'inst_threads'],
    // 概览的历史曲线停机后仍可回看，实时读数由进程状态单独控制。
    enabled: !!instance?.uuid,
  })
  const headerNodeSeries = useMetricSeries({
    scope: 'node',
    targetId: node?.uuid ?? '',
    range: '1h',
    metrics: ['node_net_rx_rate', 'node_net_tx_rate'],
    enabled: live && !!node?.uuid,
  })
  const metricSeries = useMemo(() => {
    const pick = (response: MetricSeriesResponse | undefined, key: string, world = '') =>
      (response?.series ?? [])
        .filter((item) => item.metricKey === key && (item.world ?? '') === world)
        .flatMap((item) => item.points.map((point) => ({ ts: point.ts, value: point.avg != null && point.avg >= 0 ? point.avg : null })))
    const heapUsed = pick(headerInstanceSeries.data, 'inst_heap_used')
    const heapMax = pick(headerInstanceSeries.data, 'inst_heap_max')
    const maxByTs = new Map(heapMax.map((point) => [point.ts, point.value]))
    const memoryPct = heapUsed.map((point) => {
      const max = maxByTs.get(point.ts)
      return { ts: point.ts, value: max && point.value != null ? (point.value / max) * 100 : null }
    })
    const net = pick(headerNodeSeries.data, 'node_net_rx_rate')
    const netTx = pick(headerNodeSeries.data, 'node_net_tx_rate')
    return {
      tps: pick(headerInstanceSeries.data, 'inst_tps'),
      mspt: pick(headerInstanceSeries.data, 'inst_mspt'),
      online: pick(headerInstanceSeries.data, 'inst_players_online'),
      cpu: pick(headerInstanceSeries.data, 'inst_cpu_pct'),
      memory: memoryPct,
      netRx: net,
      netTx,
    }
  }, [headerInstanceSeries.data, headerNodeSeries.data])
  useEffect(() => {
    if (instance) rememberLastTabForInstance(claimsUserId, instanceId, activeTab)
  }, [claimsUserId, instance, instanceId, activeTab])
  // 概览只消费指标查询的可用性位；深度 server-state 由健康页独占，避免所有页签都建立全量轮询。
  // 玩家页直接订阅名册缓存，沿用它的总数（包括真实零），不另开聚合请求。
  const roster = useOnlinePlayers({ enabled: false })
  const backend = live && isOpen('players') && profile.mcSemantics && !roster.isError
    ? roster.data?.backends.find((entry) => entry.instanceId === instanceId)
    : undefined
  const rosterCount = backend?.available ? backend.onlineCount : undefined
  const playersAvailable = rosterCount != null || !!metrics?.playersAvailable
  const online = rosterCount ?? (metrics?.playersAvailable ? metrics.onlinePlayers : 0)
  const maxPlayersAvailable = metrics?.maxPlayersAvailable ?? false
  const maxPlayers = maxPlayersAvailable ? metrics!.maxPlayers : 0
  // 关注事项走 i18n（修硬编码中文）：告警文案直接进英文界面是验收硬伤。
  const watchItems = useMemo(
    () => buildWatchItems({ status: instance?.status, metrics, probeConnected: metrics?.probeAvailable ?? false, mcSemantics: profile.mcSemantics, t }),
    [instance?.status, metrics, profile.mcSemantics, t],
  )
  // 设置页导航徽标复用的配额查询（只在实例存在时启用，未加载不发起请求）。
  const quotaForNav = useInstanceQuota(instance?.id ?? 0, !!instance)
  const settingsDataEnabled = isOpen('settings') && !!instance
  const settingsEnv = useInstanceEnv(instance?.id ?? 0, settingsDataEnabled)
  const settingsConfig = useConfigSurface(instance?.id ?? 0, settingsDataEnabled)
  const settingsVersion = useBinaryVersion(instance?.id ?? 0, settingsDataEnabled)
  const showProbe = settingsSectionVisible('probe', instance?.type)
  const settingsProbe = useProbeUpdateStatus(instance?.id ?? 0, settingsDataEnabled && showProbe)
  // 设置导航徽标：配额与探针状态复用对应面板的真实查询结果；
  // 两个 useMemo 必须位于实例早退分支之前，避免实例加载前后 Hooks 数量变化。
  const quotaBadgeState = useMemo<{ text: string; tone?: 'green' | 'amber' | 'neutral' }>(() => {
    if (quotaForNav.isLoading) return { text: '', tone: 'neutral' }
    if (quotaForNav.isError) return { text: '', tone: 'amber' }
    const q = quotaForNav.data
    if (!q) return { text: '', tone: 'neutral' }
    if (q.throttleCpuLimit > 0 || q.throttleMemLimitMb > 0 || q.enforcedCpu || q.enforcedMem || q.enforcedDisk) {
      return { text: t('serverConsole.quotaEnforced'), tone: 'amber' }
    }
    const mode = t(`serverConsole.quotaMode.${q.enforceMode}`, { defaultValue: q.enforceMode })
    return { text: mode, tone: 'neutral' }
  }, [quotaForNav.data, quotaForNav.isError, quotaForNav.isLoading, t])
  const envBadgeState = useMemo<{ text: string; tone?: 'green' | 'amber' | 'neutral' }>(() => {
    if (settingsEnv.isLoading) return { text: '', tone: 'neutral' }
    if (settingsEnv.isError) return { text: '!', tone: 'amber' }
    return { text: String(Object.keys(settingsEnv.data?.configured ?? {}).length), tone: 'neutral' }
  }, [settingsEnv.data?.configured, settingsEnv.isError, settingsEnv.isLoading])
  const configBadgeState = useMemo<{ text: string; tone?: 'green' | 'amber' | 'neutral' }>(() => {
    if (settingsConfig.isLoading) return { text: '', tone: 'neutral' }
    if (settingsConfig.isError) return { text: '!', tone: 'amber' }
    const count = (settingsConfig.data ?? []).filter((item) => !item.itemKey.startsWith('startup.')).length
    return { text: String(count), tone: 'neutral' }
  }, [settingsConfig.data, settingsConfig.isError, settingsConfig.isLoading])
  const versionBadgeState = useMemo<{ text: string; tone?: 'green' | 'amber' | 'neutral' }>(() => {
    if (instance && instance.kind !== 'binary' && instance.role !== 'beacon') {
      return { text: t('serverConsole.binaryVersionManagedByLaunch'), tone: 'neutral' }
    }
    if (settingsVersion.isLoading) return { text: '', tone: 'neutral' }
    if (settingsVersion.isError) return { text: '!', tone: 'amber' }
    if (!settingsVersion.data?.bound) return { text: t('serverConsole.settingsOverviewUnboundShort', { defaultValue: '未绑定' }), tone: 'amber' }
    return settingsVersion.data.driftDetected
      ? { text: t('serverConsole.binaryVersionDrift'), tone: 'amber' }
      : { text: settingsVersion.data.currentVersion || t('serverConsole.binaryVersionCurrent'), tone: 'green' }
  }, [instance, settingsVersion.data, settingsVersion.isError, settingsVersion.isLoading, t])
  const probeBadgeState = useMemo<{ text: string; tone?: 'green' | 'amber' | 'neutral' }>(() => {
    if (!showProbe) return { text: '', tone: 'neutral' }
    if (settingsProbe.isLoading) return { text: '', tone: 'neutral' }
    if (settingsProbe.isError) return { text: '!', tone: 'amber' }
    if (settingsProbe.data?.connectionUnknown) return { text: t('probe.connectionUnknown'), tone: 'amber' }
    if (settingsProbe.data?.probeConnected) return { text: t('serverConsole.settingsProbeActive'), tone: 'green' }
    if (metrics?.probeAvailable) return { text: t('serverConsole.settingsProbeMetricsOnly'), tone: 'amber' }
    return { text: t('serverConsole.settingsProbeInactive'), tone: 'amber' }
  }, [showProbe, metrics?.probeAvailable, settingsProbe.data?.connectionUnknown, settingsProbe.data?.probeConnected, settingsProbe.isLoading, settingsProbe.isError, t])

  // 跳转统一走包内 renderLink 插槽（包内不认路由）：两处入口共用一套注入实现。
  const renderLink = useCallback(({ to, className, children }: InstanceConsoleLinkArgs) => (
    <Link to={to} className={className}>{children}</Link>
  ), [])

  // 概览内的「动态与告警」流：崩溃现场区块自带快照/趋势取数，故整块由本层接线后注入面板。
  // 同步注入最近事件摘要，让右侧时间线具备真实的事件信息而不只是一条健康状态。
  const activitySourceLogs = useMemo(
    () => logs.filter((log) => log.level === 'error' || log.level === 'warn'),
    [logs],
  )
  const activityFeed = useMemo(() => (
    instance
      ? (
        <InstanceActivityFeed
          instanceId={instance.id}
          logs={activitySourceLogs}
          watchItems={watchItems}
          uptimeSeconds={metrics?.uptimeSeconds}
        />
      )
      : null
  ), [activitySourceLogs, instance, metrics?.uptimeSeconds, watchItems])

  if (!instance) {
    /*
      【错误态与空态必须分开】原先是「服务器不存在或正在加载」一句盖住两种情况：
      后端 500 / 网络断时，运维看到的是「不存在」——会去查实例是否被删了，
      而事实只是这次没拉到。
    */
    if (instanceError) {
      return (
        <Card className="flex flex-col items-start gap-2 p-6 text-sm">
          <span role="alert" data-testid="instance-load-error" className="text-destructive">
            {t('serverConsole.loadFailed', '服务器信息加载失败')}
          </span>
          <Button size="sm" variant="outline" onClick={() => void refetchInstance()}>
            {t('common.retry')}
          </Button>
        </Card>
      )
    }
    return (
      <Card className="p-6 text-sm text-muted-foreground">
        {instanceLoading ? t('common.loading') : t('serverConsole.noInstance')}
      </Card>
    )
  }

  // 搭建中硬性禁启：provision 未终态期间启动按钮禁用 + tooltip 引导看任务中心，
  // 与后端启动闸（二轮②）同一信号源（statusReason「搭建中」），任务终态自然解禁。
  const provisioning = isProvisioningInstance(instance)
  // 重建在途：损毁实例重建期间 statusReason 标「重建中…」，据此禁用重建按钮、且不落红色失败横幅。
  // 判据已收敛到 `isRebuildingInstance`（与 `isProvisioningInstance` 同族，见其注释里的前缀匹配风险）——
  // 它自带 `status === 'DAMAGED'` 前提，故此处不再单独判 `isDamaged`。
  const rebuilding = isRebuildingInstance(instance)
  // 运行态漂移：>0 即存在未纳管活进程；无漂移时为 undefined（不渲染任何标记）。
  const runtimeDrift = runtimeDriftOf(instance)
  const overviewLogs = logs

  // BrowserRouter 会先写入地址，再异步渲染。连续操作两栏时，后一次操作需保留前一次已写入的选择。
  const paneLocation = () => {
    const { pathname, search } = window.location
    if (pathname !== location.pathname || search === location.search) {
      return { params: new URLSearchParams(searchParams), primary: activeTab, side: sideTabs }
    }
    const params = new URLSearchParams(search)
    const primary = readActiveTab(params)
    return { params, primary, side: narrow ? [] : readSideTabs(params, primary, visibleTabs) }
  }
  const updateSection = (tab: 'settings' | 'monitor', section: string) => {
    const { params: next, side } = paneLocation()
    if (side[0] === tab) next.set('sideSection', section)
    else {
      next.set('tab', tab)
      next.set('section', section)
      next.delete('seg')
    }
    setSearchParams(next, { replace: true, state: { instanceTabManual: instanceId } })
  }
  const updateMonitorSection = (section: MonitorSectionKey) => {
    if (section !== monitorSection) updateSection('monitor', section)
  }
  const setSettingsSection = (section: InstanceSettingsSectionKey) => updateSection('settings', section)
  const moveTab = (direction: 'left' | 'right' | 'merge', tab?: TabKey) => {
    const { params, primary, side } = paneLocation()
    const next = changePane(params, primary, side, visibleTabs, direction, tab)
    const left = readActiveTab(next)
    rememberLayout(layoutId, { side: readSideTabs(next, left, visibleTabs) })
    rememberLastTabForInstance(claimsUserId, instanceId, left)
    if (tab === 'overview') setOverviewLogTime(Date.now())
    setSearchParams(next, { state: { instanceTabManual: instanceId } })
  }

  const setActiveTab = (tab: TabKey, section?: MonitorSectionKey | 'overview') => {
    if (tab === 'overview') setOverviewLogTime(Date.now())
    const { params: next, primary, side } = paneLocation()
    if (side.includes(tab)) {
      const right = changePane(next, primary, side, visibleTabs, 'right', tab)
      if (section) right.set('sideSection', section)
      rememberLayout(layoutId, { side: readSideTabs(right, primary, visibleTabs) })
      setSearchParams(right, { state: { instanceTabManual: instanceId } })
      return
    }
    // 窄屏只暂时隐藏副栏。切换主栏时保留地址里的副栏，放宽窗口后恢复。
    if (tab === 'overview' && !next.has('side')) next.delete('tab')
    else next.set('tab', tab)
    // 离开监控页时清理二级分区参数，避免回到其它页签后 URL 残留。
    // 进入设置页时保留合法分区，缺省时使用设置页的默认分区。
    if (tab !== 'monitor' && tab !== 'settings') next.delete('section')
    if (section) next.set('section', section)
    if (tab === 'settings' && !next.get('section')) next.set('section', settingsSection)
    // 分段已取消：历史 seg 参数不随页签切换继续残留。
    next.delete('seg')
    const nextPreferences = rememberInstanceTab(claimsUserId, tabPreferences, tab)
    updateTabPreferences(nextPreferences)
    rememberLastTabForInstance(claimsUserId, instanceId, tab)
    setSearchParams(next, { state: { instanceTabManual: instanceId } })
  }

  const openPluginConfig = (path: string) => {
    setConfigRequest({ instanceId, path })
    setActiveTab('config')
  }

  // 代理和通用实例有「进程」，游戏服使用「服务端状态」。无监控能力时仍可从设置概览复核。
  const processSection = monitorSections.find((section) => section === 'process' || section === 'server')
  const canInspectProcess = instance.status !== 'DAMAGED' && !provisioning && !rebuilding &&
    (instance.processType === 'daemon' || !!instance.lifecycle || instanceLifecyclePresentation(instance).transitioning)
  const inspectingProcess = processSection
    ? isOpen('monitor') && monitorSection === processSection
    : isOpen('settings') && settingsSection === 'overview'
  const showProcessStatus = () => {
    if (processSection) setActiveTab('monitor', processSection)
    else setActiveTab('settings', 'overview')
  }
  const processStatus = canInspectProcess && (
    <InstanceLifecyclePanel
      instance={instance}
      offline={node?.status === 0}
      onRecheck={() => recheck.mutate(instance.id)}
      disabled={!canOperate}
      rechecking={recheck.isPending}
      checked={recheck.isSuccess && recheck.data.id === instance.id}
    />
  )

  // 页签内容装配：每个页签对应一组自带取数的接线层组件，故由容器按页签注入，包内视图只提供 keep-alive 外壳。
  const renderTabPanel = (tab: TabKey): ReactNode => {
    if (tab === 'overview') {
      /* 概览=纯监控观测面：KPI + 动态告警流 + 日志/曲线，不含任何设置操作面。
         配额与二进制版本两个操作面板已迁「设置」页签——该页签与 overview 同为
         全画像通用能力（含未知回退），可见性不损。
         flex 链一节（不是 space-y 文本流）：垂直填充靠 flex-1 逐节传导——
         百分比 min-h-full 对 auto 高度父层解析落空，space-y 包装曾把链路拦腰截断
         （1080p 实测下半屏 54% 空白的根因）。 */
      return (
        <div className="flex min-w-0 flex-col gap-3">
          <InstanceConsoleOverviewPanel
            instanceId={instance.id}
            metrics={metrics}
            logs={overviewLogs}
            logHours={logHours}
            onLogHoursChange={hours => { setLogHours(hours); setOverviewLogTime(Date.now()) }}
            logsLoading={logsLoading}
            logsIncomplete={!!logFederation && logFederation.response.coverage?.complete !== true}
            logsError={logsError || !!logFederation?.degraded || !!logFederation?.failure || !!logFederation?.federatedNotReady}
            probeConnected={metrics?.probeAvailable ?? false}
            mcSemantics={profile.mcSemantics}
            tpsPoints={metricSeries.tps}
            msptPoints={metricSeries.mspt}
            metricSeries={metricSeries}
            metricPreferences={metricPreferences}
            onMetricPreferencesChange={updateMetricPreferences}
            activityFeed={activityFeed}
            renderLink={renderLink}
          />
        </div>
      )
    }
    if (tab === 'resource') {
      /* 文件配置：只保留文件管理器；关键配置与环境变量已迁入设置页签。 */
      return <InstanceResourceSegment instanceId={instance.id} />
    }
    if (tab === 'players') {
      /* 玩家分区（§2.3 按角色语义）：backend = 本实例单服实名名单；
         proxy 语义（画像含 bcTopology）= 跨服玩家分布（§2.2.2）。
         Tab 显隐仍只由 capabilities 决定，此处仅决定同一 Tab 内的呈现形态。 */
      return (
        <>
          <InstancePlayerTrail instanceId={instance.id} instanceName={instance.name} running={instance.status === 'RUNNING'} />
          {hasCapability(profile, 'bcTopology')
            ? <BcPlayersPanel instanceId={instance.id} />
            : <InstancePlayersSegment instanceId={instance.id} />}
        </>
      )
    }
    if (tab === 'backup') {
      /* 备份·定时分区接真：本实例定时任务启停/删 + 备份创建/恢复/删除。
起追加「整机快照」面板：快照底层复用同一套归档通道（全量备份 +
         回放），与备份同页签是单一归属——两者放一起运维才看得到「归档 vs 时间点」
         的分工，也不会在 backend/proxy/generic 三种画像里各缺一处。 */
      return (
        <div className="space-y-3">
          <InstanceBackupSegment instanceId={instance.id} />
          <SnapshotPanel instanceId={instance.id} />
        </div>
)
    }
    // BC 子服拓扑：子服列表 + 各自状态，由 bcTopology 能力驱动。
    // 跨服玩家/进程指标/config 分别归 players/process/config 页签（单一归属）。
    if (tab === 'bcTopology') return <BcSegment instanceId={instance.id} />
    // 原监控/进程/健康检查三个顶级页签合并为监控页，由页内二级锚点分区切换。
    if (tab === 'monitor') {
      return (
        <MonitorTabSegment
          instanceId={instance.id}
          series={headerInstanceSeries.data?.series}
          sections={monitorSections}
          activeSection={monitorSection}
          onSectionChange={updateMonitorSection}
          processStatus={processStatus}
        />
      )
    }
    // 结构化配置编辑（衔接）：BC config.yml / 原生二进制配置。
    if (tab === 'config') {
      return <GenericConfigSegment key={instance.id} instanceId={instance.id} openRequest={configRequest} />
    }
    /* 设置页签：实例级操作面——概览、配额、版本、关键配置、启动参数、环境变量与探针治理。
       settings 能力全画像声明（含回退），任何实例可见；移动端保持单列纵向阅读。 */
    if (tab === 'settings') {
      return (
        <div data-testid="instance-settings-page" className="min-w-0">
          <InstanceSettingsWorkspace
            instance={instance}
            nodeName={node?.name}
            canWrite={canWrite}
            activeSection={settingsSection}
            onSectionChange={setSettingsSection}
            navBadges={{
              launch: { text: t('serverConsole.settingsBadgeNext'), tone: 'green' },
              env: envBadgeState,
              config: configBadgeState,
              quota: quotaBadgeState,
              version: versionBadgeState,
              probe: probeBadgeState,
            }}
            overview={
              <>
                {!processSection && processStatus}
                <InstanceSettingsOverviewSection
                  instance={instance}
                  canWrite={canWrite}
                  metrics={metrics}
                  watchItemCount={watchItems.length}
                  configItems={settingsConfig.data}
                  configLoading={settingsConfig.isLoading}
                  configError={settingsConfig.isError}
                  probeConnected={!!settingsProbe.data?.probeConnected}
                  connectionUnknown={settingsProbe.data?.connectionUnknown}
                  metricsActive={!!metrics?.probeAvailable}
                  probeVersionId={settingsProbe.data?.versionId}
                  probeVersionError={settingsProbe.data?.versionError}
                  probeLoading={settingsProbe.isLoading}
                  probeError={settingsProbe.isError}
                  onJump={setSettingsSection}
                />
              </>
            }
            launch={
              <>
                <InstanceSettingsHeading
                  eyebrow={t('serverConsole.settingsGroupRuntime')}
                  title={t('serverConsole.settingsNav.launch')}
                  compact
                  actions={
                    <SettingsStatusChip tone="green">
                      {t('binary.launchEffectiveHint')}
                    </SettingsStatusChip>
                  }
                />
                <InstanceLaunchParamsSection instanceId={instance.id} startCommand={instance.startCommand} />
              </>
            }
            env={
              <>
                <InstanceSettingsHeading
                  eyebrow={t('serverConsole.settingsGroupRuntime')}
                  title={t('serverConsole.settingsNav.env')}
                  compact
                />
                <InstanceEnvSegment instanceId={instance.id} />
              </>
            }
            config={
              <>
                <InstanceSettingsHeading
                  eyebrow={t('serverConsole.settingsGroupResources')}
                  title={t('serverConsole.settingsNav.config')}
                  compact
                />
                <InstanceConfigSurfacePanel instanceId={instance.id} />
              </>
            }
            quota={
              <>
                <InstanceSettingsHeading
                  eyebrow={t('serverConsole.settingsGroupResources')}
                  title={t('serverConsole.settingsNav.quota')}
                  compact
                />
                <QuotaPanel instanceId={instance.id} />
              </>
            }
            version={
              <>
                <InstanceSettingsHeading
                  eyebrow={t('serverConsole.settingsGroupResources')}
                  title={t('serverConsole.settingsNav.version')}
                  compact
                />
                <BinaryVersionPanel instanceId={instance.id} onOpenLaunch={() => setSettingsSection('launch')} />
              </>
            }
            probe={
              <>
                <InstanceSettingsHeading
                  eyebrow={t('serverConsole.settingsGroupExtension')}
                  title={t('serverConsole.settingsNav.probe')}
                  compact
                />
                <ProbeSettingsSegment instanceId={instance.id} />
              </>
            }
          />
        </div>
      )
    }
    if (tab === 'plugins') {
      return (
        <PluginManager
          instanceId={instance.id}
          onOpenConfig={canReadConfigs && visibleTabs.includes('config') ? openPluginConfig : undefined}
        />
      )
    }
    const cardType = TAB_CARD_TYPE[tab]
    if (!cardType) return null
    // 去掉原 min-h-[520px]：卡片吃满剩余高度，内部自行滚动。
    return (
      <Card className="min-h-0 flex-1 overflow-hidden py-0">
        {/* persistTerminal：终端连接由管理器常驻，页签隐藏/切换不断 WS。 */}
        <WorkspaceCardBody instanceId={instance.id} type={cardType} persistTerminal />
      </Card>
    )
  }

  return (
    <InstanceConsolePageView
      instance={jdk?.majorVersion ? { ...instance, javaMajorVersion: jdk.majorVersion } : instance}
      node={{ name: node?.name, diskUsage: node?.diskUsage, memoryUsage: node?.memoryUsage, cpuUsage: node?.cpuUsage, offline: node?.status === 0 }}
      metrics={metrics}
      players={{ online, maxPlayers, onlineAvailable: playersAvailable, maxAvailable: maxPlayersAvailable }}
      alertCount={watchItems.length}
      task={canReadTasks && recentTask.data?.instanceId === instance.id ? recentTask.data : undefined}
      taskState={!canReadTasks ? 'hidden' : recentTask.isError ? 'error' : recentTask.isLoading ? 'loading' : 'ready'}
      mcSemantics={profile.mcSemantics}
      visibleTabs={visibleTabs}
      activeTab={activeTab}
      onActiveTabChange={setActiveTab}
      layoutId={layoutId}
      sideTabs={sideTabs}
      onMoveTab={narrow ? undefined : moveTab}
      tabPreferenceMode={tabPreferences.mode}
      onFixDefaultTab={(tab) => updateTabPreferences(fixInstanceTab(claimsUserId, tabPreferences, tab))}
      onFollowLastTab={() => updateTabPreferences(followLastInstanceTab(claimsUserId, tabPreferences))}
      tabOrder={tabPreferences.tabOrder}
      onTabOrderChange={(order) => updateTabPreferences(setInstanceTabOrder(claimsUserId, tabPreferences, order))}
      mountedTabs={mountedTabs}
      provisioning={provisioning}
      rebuilding={rebuilding}
      canOperate={canOperate}
      actions={{
        showProcessStatus: canInspectProcess && !inspectingProcess ? showProcessStatus : undefined,
        start: () => setLifecycleConfirm('start'),
        rebuild: () => setRebuildConfirmOpen(true),
        restart: () => setLifecycleConfirm('restart'),
        stop: () => setLifecycleConfirm('stop'),
        // 强杀只上报意图：二次确认由下方 DangerConfirm 承载，确认后才发请求。
        kill: () => setKillConfirmOpen(true),
      }}
      onNotify={(kind, message) => (kind === 'success' ? toast.success(message) : toast.error(message))}
      metricPreferences={metricPreferences}
      onMetricPreferencesChange={updateMetricPreferences}
      metricSeries={metricSeries}
      renderLink={renderLink}
      runtimeDriftBanner={runtimeDrift ? (
        <RuntimeDriftBanner
          instanceId={instance.id}
          instanceName={instance.name}
          pid={runtimeDrift.pid}
          cmdline={runtimeDrift.cmdline}
          canOperate={canOperate}
        />
      ) : undefined}
      killConfirmDialog={(
        <>
          <DangerConfirm
            open={killConfirmOpen}
            details={killConfirmOpen && <InstanceImpact instanceId={instanceId} />}
            title={t('danger.killInstanceTitle', { name: instance.name })}
            description={t('danger.killInstanceDesc')}
            confirmLabel={t('instances.kill')}
            scope="group"
            onConfirm={() => { kill.mutate(instance.id); setKillConfirmOpen(false) }}
            onCancel={() => setKillConfirmOpen(false)}
          />
          <DangerConfirm
            open={rebuildConfirmOpen}
            title={t('danger.rebuildInstanceTitle', { name: instance.name })}
            description={t('danger.rebuildInstanceDesc')}
            confirmLabel={t('serverConsole.rebuild')}
            pending={rebuild.isPending}
            onConfirm={() => {
              setRebuildConfirmOpen(false)
              rebuild.mutate(instance.id)
            }}
            onCancel={() => setRebuildConfirmOpen(false)}
          />
          {/* 启/停/重启确认：与列表页同一口径（提示服务会下线/重启、玩家会掉线）。 */}
          <DangerConfirm
            open={lifecycleConfirm !== null}
            details={(lifecycleConfirm === 'restart' || lifecycleConfirm === 'stop') && <InstanceImpact instanceId={instanceId} />}
            title={t('danger.instanceLifecycleTitle', {
              name: instance.name,
              action: lifecycleConfirm ? t(`instances.${lifecycleConfirm}`) : '',
            })}
            description={lifecycleConfirm ? t(`danger.${lifecycleConfirm}InstanceDesc`) : undefined}
            confirmLabel={lifecycleConfirm ? t(`instances.${lifecycleConfirm}`) : ''}
            scope="group"
            pending={start.isPending || stop.isPending || restart.isPending}
            onConfirm={() => {
              const action = lifecycleConfirm
              setLifecycleConfirm(null)
              if (!action) return
              if (!canOperate || !instanceLifecycleControls(instance, node?.status === 0)[action]) {
                toast.error(t(!canOperate ? 'permissions.operateDenied' : `sidebarResource.${action}Unavailable`))
                return
              }
              if (action === 'start') start.mutate(instance.id)
              else if (action === 'stop') stop.mutate(instance.id)
              else if (action === 'restart') restart.mutate(instance.id)
            }}
            onCancel={() => setLifecycleConfirm(null)}
          />
        </>
      )}
      renderTabPanel={renderTabPanel}
    />
  )
}

/** 设置页的启动参数编辑：复用 BinarySegment 的受控视图，但不把进程指标重复带入设置页。 */
function InstanceLaunchParamsSection({
  instanceId,
  startCommand,
}: {
  instanceId: number
  startCommand: string
}) {
  const update = useUpdateInstance()
  return (
    <LaunchParamsPanel
      startCommand={startCommand}
      loaded
      saving={update.isPending}
      onSave={async (command) => {
        try {
          await update.mutateAsync({ id: instanceId, body: { startCommand: command } })
          return true
        } catch {
          return false
        }
      }}
    />
  )
}

/** 设置概览分区：状态摘要卡 + 配置健康检查 + 生效规则说明。 */
function InstanceSettingsOverviewSection({
  instance,
  canWrite,
  metrics,
  watchItemCount,
  configItems,
  configLoading,
  configError,
  probeConnected,
  connectionUnknown,
  metricsActive,
  probeVersionId,
  probeVersionError,
  probeLoading,
  probeError,
  onJump,
}: {
  instance: {
    id: number
    name?: string
    type?: string
    role?: string
    kind?: string
    status: string
    statusReason?: string
    startCommand?: string
    pid?: number
    startedAt?: string | null
    workDir?: string
    serverPort?: number
    processType?: string
    autoStart?: boolean
    autoRestart?: boolean
    jdkId?: number
    version?: string
  }
  canWrite: boolean
  metrics?: InstanceMetricsData
  watchItemCount: number
  configItems?: ConfigSurfaceItem[]
  configLoading: boolean
  configError: boolean
  probeConnected: boolean
  connectionUnknown?: boolean
  metricsActive: boolean
  probeVersionId?: number
  probeVersionError?: string
  probeLoading: boolean
  probeError: boolean
  onJump: (section: InstanceSettingsSectionKey) => void
}) {
  const { t } = useTranslation()
  const { data: quota, isLoading: quotaLoading, isError: quotaError } = useInstanceQuota(instance.id)
  const { data: version, isLoading: versionLoading, isError: versionError } = useBinaryVersion(instance.id)
  const { data: env } = useInstanceEnv(instance.id)
  const configSummary = summarizeConfigSurface(configItems)
  const probeKind = classifyProbeStatus({
    probeConnected,
    connectionUnknown,
    metricsActive,
    versionId: probeVersionId,
    versionError: probeVersionError,
  })
  const statusKey = instance.status.toLowerCase()
  const statusLabel = t(`instances.${statusKey}`, { defaultValue: statusKey })
  const quotaPending = !!quota && (quota.throttleCpuLimit > 0 || quota.throttleMemLimitMb > 0)
  const quotaEnforced = !!quota && (quota.enforcedCpu || quota.enforcedMem || quota.enforcedDisk)
  const binaryVersionApplicable = instance.kind === 'binary' || instance.role === 'beacon'
  const quotaLabel = quotaLoading
    ? t('common.loading')
    : quotaError
      ? t('serverConsole.quotaLoadFailed')
      : quotaPending
        ? t('serverConsole.quotaPendingSummary')
        : quotaEnforced
          ? t('serverConsole.quotaEnforced')
          : quota
            ? t(`serverConsole.quotaMode.${quota.enforceMode}`, { defaultValue: quota.enforceMode })
            : t('common.noData')
  const versionLabel = !binaryVersionApplicable
    ? t('serverConsole.binaryVersionManagedByLaunch')
    : versionLoading
      ? t('common.loading')
      : versionError
        ? t('serverConsole.binaryVersionLoadFailed')
        : version?.bound
          ? version.currentVersion || version.currentFilename || t('serverConsole.binaryVersionCurrent')
          : t('serverConsole.binaryVersionUnbound')
  const versionState = !binaryVersionApplicable
    ? t('serverConsole.binaryVersionOpenLaunch')
    : version?.driftDetected
      ? t('serverConsole.binaryVersionDrift')
      : version?.bound
        ? t('serverConsole.binaryVersionDiskChecked', { defaultValue: '已绑定' })
        : t('serverConsole.binaryVersionUnbound')
  const envCount = env?.configured ? Object.keys(env.configured).length : 0
  const probeApplicable = instance.type === 'minecraft_java' && instance.role !== 'proxy' && instance.role !== 'beacon'
  const probeHealthy = !probeApplicable || (probeKind === 'connected' || probeKind === 'metrics-only')
  const healthPending = quotaLoading || versionLoading || configLoading || probeLoading
  const healthy = !healthPending && !quotaError && !versionError && !configError && !configSummary.previewErrors && !probeError && probeHealthy
  const statusReason = instanceStatusReason(instance)
  const uptimeLabel = instance.status === 'RUNNING'
    ? (instance.startedAt
      ? formatInstanceUptime(instance.startedAt)
      : metrics?.uptimeSeconds != null
        ? `${Math.max(0, Math.floor(metrics.uptimeSeconds / 60))}分`
        : '—')
    : statusReason
  const alertSummary = watchItemCount > 0
    ? t('serverConsole.settingsOverviewAlertCount', { count: watchItemCount, defaultValue: `${watchItemCount} 项需关注` })
    : t('serverConsole.settingsOverviewNoAlerts', { defaultValue: '暂无待处理告警' })
  const writeLabel = canWrite
    ? t('serverConsole.settingsWritable', { defaultValue: '可写' })
    : t('serverConsole.settingsReadOnly', { defaultValue: '只读' })

  return (
    <>
      <InstanceSettingsHeading
        eyebrow={t('serverConsole.settingsGroupGeneral')}
        title={t('serverConsole.settingsOverviewTitle')}
        compact
        actions={
          <SettingsStatusChip tone={healthPending ? 'neutral' : healthy ? 'green' : 'amber'}>
            {healthPending
              ? t('common.loading')
              : healthy
                ? t('serverConsole.settingsOverviewHealthAllReady')
                : t('serverConsole.settingsOverviewNeedsAttention')}
          </SettingsStatusChip>
        }
      />

      <div
        className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-status-success/25 bg-status-success/[0.06] px-4 py-3"
      >
        <div className="flex min-w-0 items-center gap-3">
          <span
            className={cn(
              'flex size-9 shrink-0 items-center justify-center rounded-full border',
              instance.status === 'RUNNING'
                ? 'border-status-success/30 bg-status-success/10 text-status-success'
                : 'border-status-warning/30 bg-status-warning/10 text-status-warning',
            )}
          >
            <Check className="size-4" aria-hidden="true" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-sm font-semibold tracking-[-.01em] text-foreground">
              {statusLabel === '运行中' || statusKey === 'running'
                ? t('serverConsole.settingsOverviewStatusRunning')
                : t('serverConsole.settingsOverviewStatusOther', { status: statusLabel, defaultValue: statusLabel })}
            </div>
            <div className="mt-0.5 truncate text-[11px] text-muted-foreground" title={statusReason}>
              {t('serverConsole.settingsOverviewUptimeValue', { value: uptimeLabel, defaultValue: `运行时长：${uptimeLabel}` })}
              {` · ${alertSummary}`}
              {instance.statusReason && ` · ${statusReason}`}
            </div>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <SettingsStatusChip tone={canWrite ? 'green' : 'amber'}>{writeLabel}</SettingsStatusChip>
          {!canWrite && (
            <span
              data-testid="instance-settings-write-denied"
              className="rounded-full bg-status-warning/10 px-2 py-0.5 text-[10px] text-status-warning"
            >
              {t('serverConsole.binaryVersionWriteDenied')}
            </span>
          )}
        </div>
      </div>

      <div className="grid min-w-0 grid-cols-2 gap-2 xl:grid-cols-4">
        <SettingsMetricCard
          testId="instance-settings-runtime"
          label={t('serverConsole.settingsOverviewRuntime')}
          value={statusLabel}
          note={uptimeLabel}
          tone={instance.status === 'RUNNING' ? 'green' : 'amber'}
        />
        <SettingsMetricCard
          testId="instance-settings-write"
          label={t('serverConsole.settingsOverviewWrite')}
          value={writeLabel}
          note={t('serverConsole.settingsOverviewWriteNote')}
          tone={canWrite ? 'green' : 'amber'}
        />
        <SettingsMetricCard
          testId="instance-settings-version"
          label={t('serverConsole.settingsOverviewVersion')}
          value={version?.bound ? versionLabel : t('serverConsole.settingsOverviewUnboundShort', { defaultValue: '未绑定' })}
          note={version?.bound ? versionState : undefined}
          tone={version?.driftDetected ? 'amber' : version?.bound ? 'green' : 'neutral'}
        />
        <SettingsMetricCard
          testId="instance-settings-quota"
          label={t('serverConsole.settingsOverviewQuota')}
          value={quotaLabel}
          note={quotaError ? t('serverConsole.quotaLoadFailed') : undefined}
          tone={quotaError ? 'danger' : quotaPending || quotaEnforced ? 'amber' : 'neutral'}
        />
      </div>

      <div className="grid min-w-0 grid-cols-1 items-start gap-3 xl:grid-cols-[minmax(0,1.35fr)_minmax(260px,.65fr)]">
        <Card data-testid="instance-settings-health" className="min-w-0 p-3.5">
          <SettingsBlockTitle
            title={t('serverConsole.settingsOverviewGood')}
            subtitle={t('serverConsole.settingsOverviewGoodSub')}
            actions={
              <SettingsStatusChip tone={healthy ? 'green' : 'amber'}>
                {healthy
                  ? t('serverConsole.settingsOverviewHealthAllReady')
                  : t('serverConsole.settingsOverviewNeedsAttention')}
              </SettingsStatusChip>
            }
          />
          <div className="mt-2 divide-y divide-border/50">
            <SettingsCheckRow
              testId="instance-settings-check-launch"
              label={t('serverConsole.settingsNav.launch')}
              note={t('serverConsole.settingsNavHint.launch')}
              value={instance.startCommand?.trim()
                ? t('binary.launchEffectiveHint')
                : t('serverConsole.settingsOverviewNeedsAttention')}
              tone={instance.startCommand?.trim() ? 'good' : 'warn'}
              onClick={() => onJump('launch')}
            />
            <SettingsCheckRow
              testId="instance-settings-check-env"
              label={t('serverConsole.settingsNav.env')}
              note={t('serverConsole.settingsNavHint.env')}
              value={t('env.configuredCount', { count: envCount })}
              tone="good"
              onClick={() => onJump('env')}
            />
            <SettingsCheckRow
              testId="instance-settings-check-config"
              label={t('serverConsole.settingsNav.config')}
              note={t('serverConsole.settingsNavHint.config')}
              value={configLoading
                ? t('common.loading')
                : configError
                  ? t('serverConsole.quotaLoadFailed', { defaultValue: '读取失败' })
                  : t('serverConsole.settingsOverviewConfigSummary', {
                      count: configSummary.total,
                      files: configSummary.fileReferences,
                      defaultValue: `${configSummary.total} 项 · ${configSummary.fileReferences} 个文件引用`,
                    })}
              tone={configError || configSummary.previewErrors > 0 ? 'warn' : 'good'}
              onClick={() => onJump('config')}
            />
            <SettingsCheckRow
              testId="instance-settings-check-version"
              label={t('serverConsole.settingsNav.version')}
              note={t('serverConsole.settingsNavHint.version')}
              value={binaryVersionApplicable
                ? (version?.bound ? versionState : t('serverConsole.settingsOverviewUnboundShort', { defaultValue: '未绑定' }))
                : t('serverConsole.binaryVersionManagedByLaunch')}
              tone={!binaryVersionApplicable ? 'good' : version?.driftDetected ? 'warn' : version?.bound ? 'good' : 'warn'}
              onClick={() => onJump('version')}
            />
            {instance.type === 'minecraft_java' && (
              <SettingsCheckRow
                testId="instance-settings-check-probe"
                label={t('serverConsole.settingsNav.probe')}
                note={t('serverConsole.settingsNavHint.probe')}
                value={probeLoading
                  ? t('common.loading')
                  : probeError || probeKind === 'error'
                    ? t('serverConsole.quotaLoadFailed', { defaultValue: '读取失败' })
                    : probeKind === 'unknown' ? t('probe.connectionUnknown')
                    : probeKind === 'connected'
                      ? t('serverConsole.settingsProbeActive')
                      : probeKind === 'metrics-only'
                        ? t('probe.metricsActive', { defaultValue: '指标采集中' })
                        : t('serverConsole.settingsProbeInactive')}
                tone={probeHealthy && !probeError ? 'good' : 'warn'}
                onClick={() => onJump('probe')}
              />
            )}
          </div>
        </Card>

        <Card className="min-w-0 p-3.5">
          <SettingsBlockTitle
            title={t('serverConsole.settingsOverviewSteps')}
            subtitle={t('serverConsole.settingsOverviewStepsSub')}
          />
          <div className="mt-2 divide-y divide-border/50">
            <SettingsStepRow
              index="1"
              title={t('serverConsole.settingsOverviewStep1Title')}
              description={t('serverConsole.settingsOverviewStep1Desc')}
            />
            <SettingsStepRow
              index="2"
              title={t('serverConsole.settingsOverviewStep2Title')}
              description={t('serverConsole.settingsOverviewStep2Desc')}
            />
            <SettingsStepRow
              index="3"
              title={t('serverConsole.settingsOverviewStep3Title')}
              description={t('serverConsole.settingsOverviewStep3Desc')}
            />
          </div>
          <InstanceSettingsNotice tone="green" icon={<Check className="size-3.5" />}>
            {t('serverConsole.settingsOverviewTip')}
          </InstanceSettingsNotice>
        </Card>
      </div>
    </>
  )
}
