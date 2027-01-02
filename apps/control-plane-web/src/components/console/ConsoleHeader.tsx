import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'

import { usePermissionsStore } from '@/stores/permissions'
import { useAuthStore } from '@/stores/auth'
import { useConsoleStore } from '@/stores/console'
import { useInstanceAggregate, useSearchInstances } from '@/api/instances'
import { useNodes } from '@/api/nodes'
import { useInstanceMetrics, useMetricOverview } from '@/api/metrics'
import { useSystemInfo } from '@/api/systemInfo'
import { useInbox, type InboxPage } from '@/api/inbox'
import { InboxTools } from '@/components/views/notifications/Inbox'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import { Button } from '@jianmanager/ui/components/button'
import ReleaseNotice from './ReleaseNotice'
import { ActionHint } from '@/components/views/console/ActionHint'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@jianmanager/ui/components/dropdown-menu'
import { Activity, LayoutGrid, Check, ChevronDown } from 'lucide-react'
import { TopNav } from '@jianmanager/ui/components/nav'
import { Badge } from '@jianmanager/ui/components/badge'
import { ClusterBadges, STAT_POPOVER_MAX_ROWS } from '@/components/views/console/ClusterBadges'
import type { ClusterSlot } from '@/components/views/console/ClusterBadges'
import { AccountMenu } from '@/components/views/console/AccountMenu'
import { ConsoleBrandSegment, ConsoleSearchBox } from '@/components/views/console/console-header-parts'
import { AssistantDockTrigger } from '@/components/views/assistant/AssistantDock'
import { useWorkspaceNavigation } from './use-workspace-navigation'

/** 
 * 行级在线人数取数：把实例 metrics 查询适配成 `ClusterBadges` 需要的形状。
 * 模块级定义（不是每次渲染新建的内联函数），作为 hook 引用注入给包内视图按行顶层调用。
 */
function useInstancePlayers(instanceId: number, enabled: boolean) {
  const { data } = useInstanceMetrics(instanceId, enabled)
  return data ? { available: data.playersAvailable, online: data.onlinePlayers } : undefined
}


/** The header holds one summary query. Detailed resources load on demand. */
export default function ConsoleHeader() {
  const { t } = useTranslation()
  const { workspaces, activeKey, goToWorkspace } = useWorkspaceNavigation()
  const header = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    const bar = header.current
    if (!bar || typeof ResizeObserver === 'undefined') return
    const area = (slot:string) => bar.querySelector<HTMLElement>('[data-slot="'+slot+'"]')
    const tabs = area('top-nav-workspaces')
    const brand = area('top-nav-brand')
    const tools = area('console-tool-row')
    if (!tabs || !brand || !tools) return
    // Measure the actual content, including translated titles and the resized sidebar.
    // Collapsed tabs keep their intrinsic width for the next measurement.
    const measure = () => {
      const space = bar.clientWidth - brand.offsetWidth - tools.offsetWidth
      // The collapsed row has no horizontal padding, so reserve the same
      // budget at either side of a resize threshold to avoid oscillation.
      const inline = space >= tabs.scrollWidth + (bar.dataset.navMode==='switch'?105:85)
      bar.dataset.navMode = inline ? 'inline' : 'switch'
      bar.dataset.searchMode = space >= (inline ? tabs.scrollWidth : 172) + 258 ? 'full' : 'icon'
    }
    const watch = new ResizeObserver(measure)
    for (const el of [bar, brand, tools,...Array.from(tabs.children)]) watch.observe(el)
    measure()
    return () => watch.disconnect()
  }, [workspaces, t])
  const requestMobileNav = useConsoleStore((s) => s.requestMobileNav)

  return (
    <TopNav
      ref={header}
      // `data-slot` 覆盖 ui 包 TopNav 自己的 `top-nav`：外壳的 CSS 与测试都按 `console-header` 取它。
      data-slot="console-header"
      // `flex-none` 覆盖 TopNav 的 `flex-1`（tailwind-merge 后者胜）：外壳是纵向 flex，
      // 顶栏按内容高度定高，不能与下方 `console-body` 争抢剩余高度。
      // 【44px 而非原型实测的 53px】53px 里塞的是 24px logo + 13px 文字，纵向留白过多、
      // 整体比例显得笨重（用户反馈「改矮一些、整体比例缩小」）。收到 44px 后
      // 「logo 24 + 上下 10」正好贴满，是这条栏在信息密度上的自然高度。
      // 去掉 `backdrop-blur-xl`：顶栏是 `relative`（并非 sticky/fixed），下方没有任何内容
      // 会滚到它底下，模糊永远作用在同一块静止背景上——纯粹的合成层开销，零视觉收益。
      className="jm-console-header relative z-30 h-[44px] flex-none text-[12px]"
      brand={<BrandSegment onOpenMobileNav={requestMobileNav} />}
      workspaces={workspaces.map((workspace) => ({
        key: workspace.key,
        label: t(workspace.labelKey),
        active: workspace.key === activeKey,
      }))}
      onWorkspaceChange={goToWorkspace}
      actions={<>
        <div data-slot="workspace-switch">
          <DropdownMenu>
            <ActionHint label={t('consoleUX.switch')}>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" aria-label={t('consoleUX.switch')} className="max-w-full gap-2 px-2">
                  <LayoutGrid/><span className="truncate">{workspaces.map(w=>w.key===activeKey?t(w.labelKey):null)}</span><ChevronDown/>
                </Button>
              </DropdownMenuTrigger>
            </ActionHint>
            <DropdownMenuContent align="start" className="w-56">
              {workspaces.map(({key,labelKey,icon:Icon})=><DropdownMenuItem key={key} onSelect={()=>goToWorkspace(key)}>
                <Icon/>{t(labelKey)}{key===activeKey&&<Check className="ml-auto text-primary"/>}
              </DropdownMenuItem>)}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        <HeaderTools/>
      </>}
    />
  )
}

function ClusterDetails() {
  const navigate = useNavigate()
  const [clusterSlot, setClusterSlot] = useState<ClusterSlot | null>(null)
  const canNodes = usePermissionsStore(s => s.hasPerm('node.read') || s.hasPerm('node.manage'))
  const canMetrics = usePermissionsStore(s => s.hasPerm('monitor.read') || s.hasPerm('stats.read'))
  const canInstances = usePermissionsStore(s => s.hasPerm('instance.read'))
  const { data: nodes, isError: nodesError } = useNodes({ enabled: canNodes })
  const { data: runningAgg } = useInstanceAggregate({ status: 'RUNNING' }, canInstances && canNodes && clusterSlot === 'nodes')
  const { data: runningPage } = useSearchInstances(
    { status: 'RUNNING', pageSize: STAT_POPOVER_MAX_ROWS },
    canInstances && clusterSlot === 'running',
  )
  const { data: crashedPage } = useSearchInstances({ status: 'CRASHED', pageSize: STAT_POPOVER_MAX_ROWS }, canInstances && clusterSlot === 'crashed')
  const { data: overview, isError: metricsError } = useMetricOverview('24h', undefined, canMetrics && canInstances)
  const { data: aggregate, isError: instanceError } = useInstanceAggregate({}, canInstances)

  const runningByNode = new Map((runningAgg?.byNode ?? []).map((n) => [n.nodeId, n.count]))
  const nodeNames = new Map((nodes ?? []).map((n) => [n.id, n.name]))
  const runningItems = runningPage?.items ?? []
  const crashedItems = crashedPage?.items ?? []
  return (
    <div className="space-y-3">
        <ClusterBadges
          online={canNodes && !nodesError ? nodes?.filter(node => node.status === 1).length : undefined}
          running={canMetrics && canInstances && !metricsError ? overview?.totals.runningInstances : undefined}
          crashed={canInstances && aggregate && !instanceError ? aggregate.byStatus.CRASHED ?? 0 : undefined}
          nodeRows={(nodes ?? []).map((n) => ({
            id: n.id,
            name: n.name,
            status: n.status,
            runningCount: canInstances && runningAgg ? (runningByNode.get(n.id) ?? 0) : undefined,
          }))}
          runningRows={runningItems.map((i) => ({ id: i.id, name: i.name, nodeId: i.nodeId, nodeName: nodeNames.get(i.nodeId) }))}
          crashedRows={crashedItems.map((i) => ({
            id: i.id,
            name: i.name,
            nodeId: i.nodeId,
            nodeName: nodeNames.get(i.nodeId),
            statusReason: i.statusReason,
          }))}
          remaining={{
            nodes: (nodes?.length ?? 0) - STAT_POPOVER_MAX_ROWS,
            running: Math.max(0, (runningPage?.total ?? 0) - runningItems.length),
            crashed: Math.max(0, (crashedPage?.total ?? 0) - crashedItems.length),
          }}
          useInstancePlayers={useInstancePlayers}
          onSlotToggle={(slot, open) => setClusterSlot(open ? slot : null)}
          onOpenNode={(nodeId) => navigate(`/nodes?node=${nodeId}`)}
          onOpenInstance={(instanceId) => navigate(`/instances/${instanceId}`)}
          onViewAll={(slot) => {
            if (slot === 'nodes') navigate('/nodes')
            else if (slot === 'running') navigate('/instances?status=RUNNING')
            else navigate('/instances?status=CRASHED')
          }}
        />
    </div>
  )
}

function Health({ summary }: { summary?: InboxPage }) {
  const { t } = useTranslation()
  const label = summary?.incidents ? t('inbox.incidents', { count: summary.incidents })
    : summary?.healthKnown ? t('inbox.normal') : t('inbox.unknown')
  return <Popover>
    <ActionHint label={t('inbox.health')+' · '+label}><PopoverTrigger asChild>
      <Button size="sm" variant="ghost" className="gap-1.5 px-2 text-xs font-normal" aria-label={t('inbox.health') + ' · ' + label}>
        <Activity className={!summary?.healthKnown ? 'text-muted-foreground' : summary.incidents ? 'text-warning-ink' : 'text-success-ink'} />
        <span className="hidden xl:inline">{label}</span>
      </Button>
    </PopoverTrigger></ActionHint>
    <PopoverContent align="end" className="w-64 space-y-3">
      <div className="flex items-center justify-between text-sm"><strong>{t('inbox.health')}</strong><span className="text-xs text-muted-foreground">{label}</span></div>
      <ClusterDetails />
    </PopoverContent>
  </Popover>
}

function HeaderTools() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const client = useQueryClient()
  const setAssistantDockOpen = useConsoleStore((s) => s.setAssistantDockOpen)
  const inbox = useInbox('summary')
  const summary = inbox.isError ? undefined : inbox.data
  const username = useAuthStore((s) => s.username)
  const role = useAuthStore((s) => s.role)
  const logout = useAuthStore((s) => s.logout)
  // 开发模式徽标：/system/info 在启动期冻结，staleTime Infinity，全应用只拉一次。
  const { data: systemInfo } = useSystemInfo()

  return (
    <>
      <SearchBox />
      <div data-slot="console-tool-row" className="flex shrink-0 items-center gap-0.5 sm:gap-1">
        {/* 开发模式常显警示（server.dev_mode）：MCP 审批豁免、探针门禁放开的服务器上，
            操作不经审批直接生效——必须让使用者一眼知道自己处在这种形态里，
            否则「我在 dev 上试出来的流程」会被误当成生产行为。
            琥珀色实底 + 脉冲圆点，刻意区别于状态 chip 的弱底样式：这是警告不是状态。 */}
        {systemInfo?.devMode ? (
          <Badge
            data-slot="dev-mode-badge"
            className="gap-1.5 border-[color:var(--warning-line)] bg-[color:var(--warning-weak)] px-2 py-[3px] text-[11px] font-semibold text-[color:var(--warning-ink)]"
            title={t('header.devModeTooltip')}
          >
            <span className="relative flex size-1.5">
              <span className="absolute inline-flex size-full animate-ping rounded-full bg-current opacity-60" />
              <span className="relative inline-flex size-1.5 rounded-full bg-current" />
            </span>
            {t('header.devMode')}
          </Badge>
        ) : null}
        {/* 助手入口（§5.4「点击顶栏入口打开/聚焦浮窗」）：
            只切 store 里的开关，浮窗本体挂在壳层，故此处不持有开合状态。 */}
        {role===10&&systemInfo?.deployment==='production'&&<ReleaseNotice/>}
        <AssistantDockTrigger onOpen={() => setAssistantDockOpen(true)} />
        <Health summary={summary} />
        <InboxTools summary={summary} />
        <AccountMenu onInstall={role===10&&systemInfo?.deployment==='production'?()=>navigate('/setup'):undefined} deployment={systemInfo?.deployment} username={username} role={role} onLogout={logout} onRefresh={() => void client.invalidateQueries()} onPreferences={() => navigate('/notifications?settings=1')} />
      </div>
    </>
  )
}

/** 
 * 顶栏品牌区（方案 C）：只读折叠状态（决定是否渲染品牌文字）。
 *
 * 折叠开关**不在顶栏**：唯一入口是侧栏底部的常驻按钮（`sidebar-collapse-toggle`）。
 * 上一版在品牌区右侧放过一个收起按钮，但它在折叠态被 `{!collapsed && …}` 卸载，
 * 成了「缩回去就展不开」的缺口；补上底部常驻开关后这里便是重复入口，已删除。
 */
function BrandSegment({ onOpenMobileNav }: { onOpenMobileNav?: () => void }) {
  const collapsed = useConsoleStore((s) => s.sidebarCollapsed)
  const navigate = useNavigate()
  return <ConsoleBrandSegment collapsed={collapsed} onNavigateHome={() => navigate('/')} onOpenMobileNav={onOpenMobileNav} />
}

/** 靠右常驻搜索入口：开面板动作注入包内展示件，此处只读 console store。 */
function SearchBox() {
  const openPalette = useConsoleStore((s) => s.setCommandPaletteOpen)
  return <ConsoleSearchBox onOpenPalette={() => openPalette(true)} />
}
