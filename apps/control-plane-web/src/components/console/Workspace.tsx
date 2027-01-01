import { Routes, Route, Navigate, useLocation } from 'react-router'
import { Suspense, lazy, type ReactNode } from 'react'
import { routePage } from '@/lib/shared/initial-route'
import { useTranslation } from 'react-i18next'
import { PageSkeleton } from '@jianmanager/ui/components/layout'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { isPlatformAdmin } from '@/lib/shared/roles'
import { ROUTE_CHUNKS } from '@/lib/shared/route-chunks'
import { useNarrowWorkspace } from '@/lib/hooks/use-narrow-workspace'
import { readSideTabs } from '@/lib/instances/instance-panes'
import { isInstanceToolTab, readActiveTab } from '@/lib/instances/instance-console-tabs'
import { landingPathOf, useWorkspaceNavigation } from './use-workspace-navigation'
import WorkspaceEmpty from '@/components/views/console/WorkspaceEmpty'

/** 
 * 重定向到新路径，但**保留原有查询参数**。
 *
 * 为什么不能直接用 `<Navigate to="/monitor" replace />`：`to` 里没有 query，
 * 重定向会把原 URL 的 `?instance=<uuid>` / `?node=<uuid>` 一起丢掉。
 * 概览页「Top 实例 / Top 受管进程 / 节点归因」的下钻链接正是靠这些参数定位到具体实体——
 * 参数一丢，用户点进去看到的是全平台监控，而不是他点的那台（实测确认过）。
 *
 * 保留 query 也让外部收藏夹/文档里的旧链接继续有效（本组件的存在意义）。
 */
function RedirectKeepQuery({ to }: { to: string }) {
  const location = useLocation()
  return <Navigate to={`${to}${location.search}`} replace />
}

/** 
 * 路由表的懒加载声明（阶段 6 补丁）：加载器一律从 `@/lib/route-chunks` 取，
 * 不再各写一份 `import('@/pages/X')`——预取器查的就是同一张表，两处同源才能保证
 * 「hover 预取过的 chunk」与「点下去要等的 chunk」是同一个（否则预取会静默失效）。
 */
const OverviewPage = routePage(ROUTE_CHUNKS['/'])
const AssistantHomePage = routePage(ROUTE_CHUNKS['/assistant'])
const MonitoringPage = routePage(ROUTE_CHUNKS['/monitor'])
const NodesPage = routePage(ROUTE_CHUNKS['/nodes'])
const InstancesPage = routePage(ROUTE_CHUNKS['/instances'])
const InstanceDetailPage = routePage(ROUTE_CHUNKS['/instances/:id'])
const InstanceFilesPage = routePage(ROUTE_CHUNKS['/instances/:id/files'])
const InstanceTrashPage = routePage(ROUTE_CHUNKS['/instances/:id/files/trash'])
const InstanceWizardPage = routePage(ROUTE_CHUNKS['/instances/new'])
const GitHubSourcePage = routePage(ROUTE_CHUNKS['/gitops/source'])
const GitOpsGuidePage = routePage(ROUTE_CHUNKS['/gitops/guide'])
const GitOpsFleetPage = routePage(ROUTE_CHUNKS['/gitops/fleet'])
const GitOpsDeskPage = routePage(ROUTE_CHUNKS['/gitops/workbench'])
const GitOpsWorkspacePage = routePage(ROUTE_CHUNKS['/gitops/workspaces'])
const GitOpsImportPage = routePage(ROUTE_CHUNKS['/gitops/imports'])
const GitOpsManifestsPage = routePage(ROUTE_CHUNKS['/gitops/manifests'])
const GitOpsRollbackPage = routePage(ROUTE_CHUNKS['/gitops/rollback'])
const GitOpsDeliveriesPage = routePage(ROUTE_CHUNKS['/gitops/deliveries'])
const ConfigBaselinesPage = routePage(ROUTE_CHUNKS['/config-baselines'])
const ConfigFilesPage = routePage(ROUTE_CHUNKS['/config-files'])
const ConfigFileDetailPage = routePage(ROUTE_CHUNKS['/config-files/:id'])
const ConfigAdoptPage = routePage(ROUTE_CHUNKS['/config-adopt'])
const ConfigDeliveriesPage = routePage(ROUTE_CHUNKS['/config-deliveries'])
const ConfigDeliveryDetailPage = routePage(ROUTE_CHUNKS['/config-deliveries/:id'])
const ProbeManagedPage = routePage(ROUTE_CHUNKS['/managed-configs'])
const NetworksPage = routePage(ROUTE_CHUNKS['/networks'])
const PlayersPage = routePage(ROUTE_CHUNKS['/players'])
const UsersPage = routePage(ROUTE_CHUNKS['/users'])
const PermissionsPage = routePage(ROUTE_CHUNKS['/permissions'])
const GroupsPage = routePage(ROUTE_CHUNKS['/groups'])
const SchedulesPage = routePage(ROUTE_CHUNKS['/schedules'])
const BackupsPage = routePage(ROUTE_CHUNKS['/backups'])
const BackupStoragesPage = routePage(ROUTE_CHUNKS['/backup-storages'])
const ArtifactStoragesPage = routePage(ROUTE_CHUNKS['/artifact-storages'])
const ArtifactVersionsPage = routePage(ROUTE_CHUNKS['/artifact-versions'])
const BotsPage = routePage(ROUTE_CHUNKS['/bots'])
const BotLoadSessionPage = routePage(ROUTE_CHUNKS['/bots/sessions/:id'])
const AuditPage = routePage(ROUTE_CHUNKS['/audit'])
const TemplatesPage = routePage(ROUTE_CHUNKS['/templates'])
const RuntimeAssetsPage = routePage(ROUTE_CHUNKS['/runtime-assets'])
const ArtifactCatalogPage = routePage(ROUTE_CHUNKS['/runtime-assets/versions'])
const AlertsPage = routePage(ROUTE_CHUNKS['/alerts'])
const SettingsPage = routePage(ROUTE_CHUNKS['/settings'])
const AssistantSettingsPage = routePage(ROUTE_CHUNKS['/settings/ai'])
const AssistantHistoryPage = routePage(ROUTE_CHUNKS['/assistant/history'])
const StoragePage = routePage(ROUTE_CHUNKS['/storage'])
const LogsPage = routePage(ROUTE_CHUNKS['/logs'])
const StatisticsPage = routePage(ROUTE_CHUNKS['/statistics'])
const ClientChannelsPage = routePage(ROUTE_CHUNKS['/client-channels'])
const ProtectionCenterPage = routePage(ROUTE_CHUNKS['/client-dist-ops'])
const ClientDistRedirect = lazy(ROUTE_CHUNKS['/client-dist-security'])
const ClientPublishPage = routePage(ROUTE_CHUNKS['/client-channels/:id/publish'])
const DatabasePage = routePage(ROUTE_CHUNKS['/database'])
const SystemUpdatePage = routePage(ROUTE_CHUNKS['/system-update'])
const AgentTokensPage = routePage(ROUTE_CHUNKS['/agent-tokens'])
const ApprovalsPage = routePage(ROUTE_CHUNKS['/approvals'])
const McpActivityPage = routePage(ROUTE_CHUNKS['/mcp-activity'])
// 我的令牌：用户自助的人类凭证，不走平台管理员守卫。
const UserTokensPage = routePage(ROUTE_CHUNKS['/my-tokens'])
const OAuthGrantsPage = routePage(ROUTE_CHUNKS['/oauth-grants'])
const AgentCallLogsPage = routePage(ROUTE_CHUNKS['/agent-call-logs'])
const AboutPage = routePage(ROUTE_CHUNKS['/about'])
const LicensesPage = routePage(ROUTE_CHUNKS['/licenses'])
const TasksPage = routePage(ROUTE_CHUNKS['/tasks'])
const NotificationCenterPage = routePage(ROUTE_CHUNKS['/notifications'])
const SuperWorkbenchPage = routePage(ROUTE_CHUNKS['/super'])
const DirectorConsolePage = routePage(ROUTE_CHUNKS['/director'])

/** 
 * 管理页路由级角色守卫：此前仅靠侧栏按角色隐藏入口，URL 直达仍可进页。
 * 非平台管理员一律重定向首页；页内既有角色兜底（如 DatabasePage/SystemUpdatePage）保留作纵深防御，
 * 后端 RBAC 仍是最终强制。
 */
function RequirePlatformAdmin({ children }: { children: ReactNode }) {
  // 判据是「**有效**平台管理员」，不是 JWT 里的旧 role：后端把「role=10 或绑定
  // platform_admin 模板」都当作超管（见 authz.go），而侧栏导航本来就是按权限节点裁剪的。
  // 只认 role===10 会自相矛盾：侧栏出现了入口、点进去却被重定向回首页。
  const effectiveAdmin = usePermissionsStore((s) => s.isPlatformAdmin)
  const loaded = usePermissionsStore((s) => s.loaded)
  // 权限尚未加载完成时不能直接判否：isPlatformAdmin 初始值是 false，
  // 首帧就把 role=10 的管理员重定向回首页（刷新后直接开深链时必现）。
  // 沿用 store 自己的未加载语义——只有 JWT 旧角色是平台管理员时才乐观放行。
  const role = useAuthStore((s) => s.role)
  if (!loaded && !isPlatformAdmin(role)) return <Navigate to="/" replace />
  if (loaded && !effectiveAdmin) return <Navigate to="/" replace />
  return <>{children}</>
}

/**
 * 按 RBAC 节点守卫的路由包装（R29）。
 *
 * 分发域页面（频道 / 分发运维）的权限早已可委派给自定义角色（后端 requireNodes 认
 * channel.read / dist.ops.read），但路由层此前硬判 role===10：委派角色从侧栏或深链进来
 * 会被直接送回首页，而同一账号直调 API 却是 200——权限链两截不一致。
 * 这里改为与后端同一套节点判定（平台管理员 hasPerm 恒 true，语义不变）。
 *
 * `nodes` 为「任一命中即放行」：与后端 requireNodes(c, ...nodes) 的 OR 语义一致。
 */
function RequirePermissions({ nodes, children }: { nodes: string[]; children: ReactNode }) {
  const loaded = usePermissionsStore((s) => s.loaded)
  const allowed = usePermissionsStore((s) => nodes.some((n) => s.hasPerm(n)))
  // 未拉到 /auth/me 前不急着判：直接重定向会把有权限的委派角色误赶回首页，
  // 先留在原地等一次性加载完成（失败时 store 也会置 loaded，不会永久卡住）。
  if (!loaded) return <PageSkeleton variant="tool" />
  if (!allowed) return <Navigate to="/" replace />
  return <>{children}</>
}
/** 
 * 运维控制台右侧工作区。
 * 打开服务器时默认渲染固定分区的服务器统一控制台；可组合卡片画布保留为高级拼屏能力。
 * 否则按路由渲染对应页面，既有页面不变。同一时刻仅一个打开的服务器上下文。
 * 跨实例超级工作台走 `/super`，全幅渲染（自带左侧实例库 + 画布，无统一内边距）。
 * 工作区导播台走 `/director`，同为全幅（场景舞台 + 缩略图条，多预设预热瞬切）。
 */

export default function Workspace() {
  const { t } = useTranslation()
  const location = useLocation()
  const isInstanceRoute = /^\/instances\/\d+/.test(location.pathname)
  // 权限配置页：固定视口高度，仅中栏滚动（与实例控制台同款骨架）
  const isPermissionsRoute = location.pathname === '/permissions' || location.pathname.startsWith('/permissions')
  // 页面内容自然展开。切换入口时重建滚动容器，同页筛选和切换视图仍保留宿主。
  const isFlowPage = /^\/(?:instances|nodes|assistant)?\/?$/.test(location.pathname)
  const isLogsRoute = location.pathname === '/logs'
  // 实例详情中的工作区页签（终端、文件配置以及同样采用内部滚动的卡片页）
  // 必须拿到确定的视口高度。普通详情页签继续走自然高度，避免改变既有桌面布局。
  const narrow = useNarrowWorkspace()
  const params = new URLSearchParams(location.search)
  const activeInstanceToolRoute = isInstanceRoute && (
    isInstanceToolTab(params.get('tab')) || (!narrow && readSideTabs(params, readActiveTab(params)).length > 0)
  )
  const isFixedViewportRoute =
    location.pathname === '/instances/new' || location.pathname === '/settings' || activeInstanceToolRoute || isPermissionsRoute || isLogsRoute
  // 路由过渡容器 key 仅按 pathname——同页仅 query 变化（如发布向导 ?step= 步骤切换、列表筛选、
  // tab 切换）不得 remount 路由子树，否则会清空页内本地状态（如发布向导本地暂存的 drafts）。
  // 页面级切换（pathname 变）仍会换 key 重放进场动画。
  // `/instances/:id` 归并为固定 key：实例间切换不 remount 路由子树，
  // 由跨服热缓存宿主（InstanceConsoleCache）在子树内做 LRU 保活与瞬切。
  const routeKey = isInstanceRoute ? 'instances-console' : location.pathname

  // 超级工作台全幅（自带实例库 + 画布），不套统一内边距与滚动壳。
  if (location.pathname === '/super' || location.pathname.startsWith('/super/')) {
    // 阶段 6 补丁：fallback 从「一行加载中文字」换成同壳骨架（工具壳，无外层留白/页头）。
    return (
      <Suspense fallback={<PageSkeleton variant="tool" aria-label={t('common.loading')} />}>
        <SuperWorkbenchPage />
      </Suspense>
    )
  }

  // 导播台全幅（场景舞台 + 缩略图条），不套统一内边距与滚动壳。
  if (location.pathname === '/director' || location.pathname.startsWith('/director/')) {
    return (
      <Suspense fallback={<PageSkeleton variant="tool" aria-label={t('common.loading')} />}>
        <DirectorConsolePage />
      </Suspense>
    )
  }

  return (
    // 为自带滚动的设置、建服向导、实例工具页、权限和日志分配剩余高度。
    // 卡片型页签内部自行收口滚动，长横幅不会被视口骨架压缩。两条骨架分支的外边距必须同值。
    <div
      key={isFlowPage ? routeKey : undefined}
      data-workspace-scroll={isFlowPage || undefined}
      className={
        isFixedViewportRoute
          ? 'jm-workspace-bg jm-workspace-inset flex h-full w-full flex-col overflow-hidden'
          : 'jm-workspace-bg jm-workspace-inset h-full w-full overflow-auto [scrollbar-gutter:stable]'
      }
    >
      <div
        key={routeKey}
        data-slot="workspace-route-transition"
        className={isFixedViewportRoute ? 'jm-route-transition flex min-h-0 flex-1 flex-col' : isFlowPage ? 'jm-route-transition' : 'jm-route-transition min-h-full'}
      >
        {/*阶段 6 补丁：Suspense 边界收进路由子树**内部**。
            此前边界包住整个工作区壳，切页时 fallback 把外壳（背景、内边距、滚动容器、路由进场容器）
            一并替换掉，于是「骨架 → 真实页面」会整页跳动一次；现在外壳常驻，只有路由内容在
            「页面骨架 ↔ 真实页面」之间切换，骨架与页面共用同一套留白与滚动模型。
            骨架壳态跟随当前路由：工作区页签、权限和日志是固定视口态，其余是整页滚动态。 */}
        <Suspense
          fallback={
            <PageSkeleton
              variant={isFixedViewportRoute ? 'fixed' : 'default'}
              aria-label={t('common.loading')}
            />
          }
        >
          <Routes>
            {/* 首页：平台总览面板（仪表盘 + 聚合卡 + 趋势图 + 实例表）。
                AI 助手已移至独立路由 /assistant，本路径不再有模式分支。 */}
            <Route index element={<OverviewPage />} />
            <Route path="monitor" element={<MonitoringPage />} />
            <Route path="nodes" element={<NodesPage />} />
            <Route path="instances" element={<InstancesPage />} />
            {/* 配置源页等待有效管理员身份后才挂载查询，直达时可显示权限不足原因。 */}
            <Route path="gitops" element={<GitOpsLanding />} />
            <Route path="gitops/managed" element={<GitOpsImportPage />} />
            <Route path="gitops/plugins" element={<GitOpsImportPage />} />
            <Route path="gitops/drift" element={<GitOpsImportPage />} />
            <Route path="gitops/manifests" element={<GitOpsManifestsPage />} />
            <Route path="gitops/manifests/:id" element={<GitOpsManifestsPage />} />
            <Route path="gitops/rollback" element={<GitOpsRollbackPage />} />
            <Route path="gitops/rollback/:id" element={<GitOpsRollbackPage />} />
            <Route path="gitops/source" element={<GitHubSourcePage />} />
            <Route path="gitops/guide" element={<GitOpsGuidePage />} />
            <Route path="gitops/fleet" element={<GitOpsFleetPage />} />
            <Route path="gitops/workbench" element={<GitOpsDeskPage />} />
            <Route path="gitops/workspaces" element={<GitOpsWorkspacePage />} />
            <Route path="gitops/imports" element={<GitOpsImportPage />} />
            <Route path="gitops/deliveries" element={<GitOpsDeliveriesPage />} />
            <Route path="gitops/deliveries/:id" element={<GitOpsDeliveriesPage />} />
            {/* 配置基线：集群级配置模板下发/漂移检测/一键收敛。 */}
            <Route path="config-baselines" element={<ConfigBaselinesPage />} />
            {/* 分层配置：配置文件列表 → 层版本编辑 + 有效值预览。
                与上面的配置基线是两套语义：基线是「集群级模板 + 漂移收敛」，
                这里是「一条配置在多个作用域上的分层版本链 + 合并预览」。 */}
            <Route path="config-files" element={<ConfigFilesPage />} />
            <Route path="config-files/:id" element={<ConfigFileDetailPage />} />
            {/* 配置纳管：把磁盘上已有的配置文件登记为基线版本。
                注意是「纳管现有文件」而非数据导入——只读磁盘、不改写、已纳管不覆盖。 */}
            <Route path="config-adopt" element={<ConfigAdoptPage />} />
            {/* 配置交付编排（532）：分批灰度 → 观察窗 → 熔断/回滚 + 生效编排。 */}
            <Route path="config-deliveries" element={<ConfigDeliveriesPage />} />
            <Route path="config-deliveries/:id" element={<ConfigDeliveryDetailPage />} />
            {/* 探针托管：单页 3 Tab（配置与下发 / 对账矩阵 / 下发历史），两级路由 /probe/managed。
                与上面几页的分界：那几页管「配置文件在实例磁盘上的形态」，
                这里是「探针进程自己的 config.yml」，键的档位由探针侧定档表决定。
                旧路径 /managed-configs、/managed-matrix 重定向到新入口，避免既有收藏失效。 */}
            <Route path="probe/managed" element={<ProbeManagedPage />} />
            <Route path="managed-configs" element={<Navigate to="/probe/managed" replace />} />
            <Route path="managed-matrix" element={<Navigate to="/probe/managed?tab=matrix" replace />} />
            <Route path="instances/new" element={<InstanceWizardPage />} />
            <Route path="instances/:id" element={<InstanceDetailPage />} />
            {/*文件深链（浏览器新标签）；不并入 instances-console 热缓存 key */}
            <Route path="instances/:id/files/trash" element={<InstanceTrashPage />} />
            <Route path="instances/:id/files" element={<InstanceFilesPage />} />
            <Route path="networks" element={<NetworksPage />} />
            <Route path="networks/topology" element={<NetworksPage />} />
            <Route path="players" element={<PlayersPage />} />
            <Route path="bots" element={<BotsPage />} />
            {/*压测运行详情（会话级观测） */}
            <Route path="bots/sessions/:id" element={<BotLoadSessionPage />} />
            <Route path="alerts" element={<AlertsPage />} />
            <Route path="users" element={<UsersPage />} />
            {/*权限树：路由级 RequirePlatformAdmin + 页内 rbac.read 双闸。 */}
            <Route path="permissions" element={<RequirePlatformAdmin><PermissionsPage /></RequirePlatformAdmin>} />
            <Route path="groups" element={<GroupsPage />} />
            <Route path="templates" element={<TemplatesPage />} />
            <Route path="runtime-assets" element={<RuntimeAssetsPage />} />
            <Route path="runtime-assets/versions" element={<RequirePlatformAdmin><ArtifactCatalogPage /></RequirePlatformAdmin>} />
            <Route path="schedules" element={<SchedulesPage />} />
            <Route path="backups" element={<BackupsPage />} />
            <Route path="backup-storages" element={<BackupStoragesPage />} />
            {/* 文件存储配置：客户端分发制品外置对象存储渠道。 */}
            <Route path="artifact-storages" element={<ArtifactStoragesPage />} />
            <Route path="artifact-versions" element={<RequirePlatformAdmin><ArtifactVersionsPage /></RequirePlatformAdmin>} />
            <Route path="audit" element={<AuditPage />} />
            <Route path="tasks" element={<TasksPage />} />
            {/* 通知中心：站内信 + 告警合并的统一通知流页。 */}
            <Route path="inbox" element={<NotificationCenterPage />} />
            <Route path="pipelines" element={<NotificationCenterPage />} />
            <Route path="notifications" element={<NotificationCenterPage />} />
            {/*页面 A「客户端分发」按 channel.read / channel.write / dist.publish 任一放行（R29：委派角色可进）。 */}
            <Route path="client-channels" element={<RequirePermissions nodes={['channel.read', 'channel.write', 'dist.publish']}><ClientChannelsPage /></RequirePermissions>} />
            {/*页面 B「客户端分发运维」新路由（7 Tab，观测 + 研判处置合并）；按 dist.ops.read/write 任一放行。 */}
            <Route path="client-dist-ops" element={<RequirePermissions nodes={['dist.ops.read', 'dist.ops.write']}><ProtectionCenterPage /></RequirePermissions>} />
            {/*旧安全中心路由 → 页面 B 参数翻译重定向（透传 query，不包守卫，仅 Navigate）。 */}
            <Route path="client-dist-security" element={<ClientDistRedirect source="security" />} />
            <Route path="client-channels/:id/publish" element={<ClientPublishPage />} />
            <Route path="logs" element={<LogsPage />} />
            {/* 观测·统计页（建路由已补齐实质内容）。 */}
            <Route path="statistics" element={<StatisticsPage />} />
            {/*旧监控路由改重定向到页面 B「客户端分发运维」（观测入口已并入）。 */}
            <Route path="client-dist-monitor" element={<ClientDistRedirect source="monitor" />} />
            {/* 观测域同义旧链接重定向兼容：避免外部/手输旧路径 404。
                必须用 RedirectKeepQuery 而不是 Navigate：旧深链常带 ?instance=<uuid>，
                裸 Navigate 会把参数吞掉，用户点进来看到的是全平台而不是他那台。 */}
            <Route path="monitoring" element={<RedirectKeepQuery to="/monitor" />} />
            <Route path="stats" element={<RedirectKeepQuery to="/statistics" />} />
            <Route path="observability" element={<RedirectKeepQuery to="/monitor" />} />
            <Route path="storage" element={<StoragePage />} />
            <Route path="settings" element={<SettingsPage />} />
            {/* AI 助手配置：供应商/模型/默认模型，仅平台管理员。 */}
            <Route
              path="settings/ai"
              element={
                <RequirePlatformAdmin>
                  <AssistantSettingsPage />
                </RequirePlatformAdmin>
              }
            />
            {/* AI 助手独立页：对话 + 建议问题 + 运维摘要卡。
                不包守卫：与原首页一致，所有登录用户可见，页内按权限裁剪摘要。 */}
            <Route path="assistant" element={<AssistantHomePage />} />
            {/* 对话历史（543）：检索 + 编辑 + 回退。
                不包 RequirePlatformAdmin：历史是**每个用户自己的**会话内容，
                判据是会话归属（后端已按 owner 过滤），不需要管理员权限。 */}
            <Route path="assistant/history" element={<AssistantHistoryPage />} />
            <Route path="database" element={<RequirePlatformAdmin><DatabasePage /></RequirePlatformAdmin>} />
            <Route path="system-update" element={<RequirePlatformAdmin><SystemUpdatePage /></RequirePlatformAdmin>} />
            <Route path="agent-tokens" element={<RequirePlatformAdmin><AgentTokensPage /></RequirePlatformAdmin>} />
            {/* 登录后可查本人申请，审批队列和决策由后端分别鉴权。 */}
            <Route path="approvals" element={<ApprovalsPage />} />
            <Route path="mcp-activity" element={<RequirePlatformAdmin><McpActivityPage /></RequirePlatformAdmin>} />
            {/* 端点无状态化后会话维度视图已无数据源，旧链接重定向到按 Token 聚合的活动视图。 */}
            <Route path="mcp-sessions" element={<Navigate to="/mcp-activity" replace />} />
            {/* 我的令牌：所有登录用户都能管理自己的 jmut_ 令牌，不加管理员守卫。 */}
            <Route path="my-tokens" element={<UserTokensPage />} />
            <Route path="oauth-grants" element={<OAuthGrantsPage />} />
            <Route path="agent-call-logs" element={<RequirePlatformAdmin><AgentCallLogsPage /></RequirePlatformAdmin>} />
            <Route path="about" element={<AboutPage />} />
            <Route path="licenses" element={<RequirePlatformAdmin><LicensesPage /></RequirePlatformAdmin>} />
            <Route path="*" element={<WorkspaceEmpty />} />
          </Routes>
        </Suspense>
      </div>
    </div>
  )
}


function GitOpsLanding() {
  const { t } = useTranslation()
  const loaded = usePermissionsStore(s => s.loaded)
  const { workspaces } = useWorkspaceNavigation()
  const ws = workspaces.find(item => item.key === 'gitops')
  const landing = ws && landingPathOf(ws)
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  return landing ? <RedirectKeepQuery to={landing} /> : <p role="alert">{t('gitOpsDeliveries.denied')}</p>
}
