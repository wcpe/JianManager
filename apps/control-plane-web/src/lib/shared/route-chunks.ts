/** 
 * 路由 chunk 表（阶段 6 补丁）：**路由表与预取的唯一真源**。
 *
 * 【为什么要有这张表】
 * 切页等待的大头是目标页 JS chunk 的下载（构建产物里 `InstancesPage-*.js` 108 kB、
 * `NodesPage-*.js` 96 kB），而 `React.lazy` 只在首次渲染时才发起 import——用户点下去才开始下载。
 * 想把下载提前到「用户还在犹豫」的那段时间，就必须能在**不动路由表**的前提下按路径找到同一个
 * import。若在 `Workspace.tsx` 与预取模块各写一份 `import('@/pages/X')`，两处一旦漂移
 * （改名、换目录、漏加路由），预取会静默下载另一个 chunk，白花流量且毫无效果。
 * 因此：`Workspace.tsx` 的 `lazy()` 与预取器都从本表取加载器。
 *
 * 【键的形态】
 * 与 `Workspace.tsx` 的 `<Route path>` 同形（动态段写成 `:id`），不含前导 query。
 * 具体路径（`/instances/42`）由 {@link matchRouteKey} 归一到某个键。
 *
 * 【为什么不用 React Router 自带的预取】
 * `<Link prefetch>` 与 `route.lazy` 只对 data router（`createBrowserRouter`）生效；本应用是
 * `BrowserRouter` + `React.lazy` 的路由表（`Workspace.tsx`），迁移路由形态的收益远小于风险。
 * 手写在这里等价的「同 specifier 动态 import」：Vite dev 下同一 URL、构建产物下同一 chunk，
 * 预取器只在模块兑现后向路由提供同步入口。
 */

const loadNetworks = () => import('@/pages/NetworksPage')

/** 共享页面的入口使用同一个加载器，预取与实际渲染按加载器身份配对。 */
export const ROUTE_CHUNKS = {
  '/': () => import('@/pages/OverviewPage'),
  // AI 助手独立页：对话 + 建议问题 + 运维摘要卡。
  '/assistant': () => import('@/pages/AssistantHomePage'),
  // 对话历史（543）：检索 + 编辑 + 回退。
  '/assistant/history': () => import('@/pages/AssistantHistoryPage'),
  '/monitor': () => import('@/pages/MonitoringPage'),
  '/nodes': () => import('@/pages/NodesPage'),
  '/instances': () => import('@/pages/InstancesPage'),
  '/instances/new': () => import('@/pages/InstanceWizardPage'),
  '/instances/:id': () => import('@/pages/InstanceDetailPage'),
  '/instances/:id/files/trash': () => import('@/pages/InstanceTrashPage'),
  '/instances/:id/files': () => import('@/pages/InstanceFilesPage'),
  '/gitops/source': () => import('@/pages/GitHubSourcePage'),
  '/gitops/guide': () => import('@/pages/GitOpsGuidePage'),
  '/gitops/fleet': () => import('@/pages/GitOpsFleetPage'),
  '/gitops/workbench': () => import('@/pages/GitOpsDeskPage'),
  '/gitops/workspaces': () => import('@/pages/GitOpsWorkspacePage'),
  '/gitops/managed': () => import('@/pages/GitOpsImportPage'),
  '/gitops/plugins': () => import('@/pages/GitOpsImportPage'),
  '/gitops/drift': () => import('@/pages/GitOpsImportPage'),
  '/gitops/manifests': () => import('@/pages/GitOpsManifestsPage'),
  '/gitops/manifests/:id': () => import('@/pages/GitOpsManifestsPage'),
  '/gitops/rollback': () => import('@/pages/GitOpsRollbackPage'),
  '/gitops/rollback/:id': () => import('@/pages/GitOpsRollbackPage'),
  '/gitops/imports': () => import('@/pages/GitOpsImportPage'),
  '/gitops/deliveries': () => import('@/pages/GitOpsDeliveriesPage'),
  '/gitops/deliveries/:id': () => import('@/pages/GitOpsDeliveriesPage'),
  '/config-baselines': () => import('@/pages/ConfigBaselinesPage'),
  // 分层配置：配置文件列表与层版本编辑/有效值预览。
  '/config-files': () => import('@/pages/ConfigFilesPage'),
  '/config-files/:id': () => import('@/pages/ConfigFileDetailPage'),
  // 配置纳管与配置交付编排（532）：纳管是「登记磁盘现状」，
  // 交付是「把某一层版本分批下发并观察」，两者是配置生命周期的不同阶段，各自一页。
  '/config-adopt': () => import('@/pages/ConfigAdoptPage'),
  '/config-deliveries': () => import('@/pages/ConfigDeliveriesPage'),
  '/config-deliveries/:id': () => import('@/pages/ConfigDeliveryDetailPage'),
  // 探针托管：管的是**探针进程自己的 config.yml**（探针侧定档表决定的 66 个键），
  // 与上面几页「配置文件在实例磁盘上的形态」是两套对象。
  // 结构：单页 3 Tab（配置与下发 / 对账矩阵 / 下发历史），挂在两级路由 /probe/managed 下。
  // 两个子键指向被复用的既有页面组件，供总控页内部懒加载。
  '/probe/managed': () => import('@/pages/ManagedConfigPage'),
  '/probe/managed/matrix': () => import('@/pages/ManagedMatrixPage'),
  // 旧路径保留为别名，避免已收藏的链接失效（Workspace 里做重定向）。
  '/managed-configs': () => import('@/pages/ProbeManagedPage'),
  '/managed-matrix': () => import('@/pages/ProbeManagedPage'),
  '/networks': loadNetworks,
  // 拓扑与分组管理同属 NetworkPage（同 chunk），但两个入口都要能被预取，故两个键指向同一 import。
  '/networks/topology': loadNetworks,
  '/players': () => import('@/pages/PlayersPage'),
  '/bots': () => import('@/pages/BotsPage'),
  '/bots/sessions/:id': () => import('@/pages/BotLoadSessionPage'),
  '/alerts': () => import('@/pages/AlertsPage'),
  '/users': () => import('@/pages/UsersPage'),
  '/permissions': () => import('@/pages/PermissionsPage'),
  '/groups': () => import('@/pages/GroupsPage'),
  '/templates': () => import('@/pages/TemplatesPage'),
  '/runtime-assets': () => import('@/pages/RuntimeAssetsPage'),
  '/runtime-assets/versions': () => import('@/pages/ArtifactCatalogPage'),
  '/schedules': () => import('@/pages/SchedulesPage'),
  '/backups': () => import('@/pages/BackupsPage'),
  '/backup-storages': () => import('@/pages/BackupStoragesPage'),
  '/artifact-storages': () => import('@/pages/ArtifactStoragesPage'),
  '/artifact-versions': () => import('@/pages/ArtifactVersionsPage'),
  '/audit': () => import('@/pages/AuditPage'),
  '/tasks': () => import('@/pages/TasksPage'),
  '/notifications': () => import('@/pages/InboxPage'),
  '/inbox': () => import('@/pages/InboxPage'),
  '/pipelines': () => import('@/pages/InboxPage'),
  '/client-channels': () => import('@/pages/ClientChannelsPage'),
  '/client-channels/:id/publish': () => import('@/pages/ClientPublishPage'),
  '/client-dist-ops': () => import('@/pages/ProtectionCenterPage'),
  // 旧链接重定向页：两条旧路由共用一个组件，也就共用一个 chunk。
  '/client-dist-security': () => import('@/pages/ClientDistRedirect'),
  '/client-dist-monitor': () => import('@/pages/ClientDistRedirect'),
  '/logs': () => import('@/pages/LogsPage'),
  '/statistics': () => import('@/pages/StatisticsPage'),
  '/storage': () => import('@/pages/StoragePage'),
  '/settings': () => import('@/pages/SettingsPage'),
  '/settings/ai': () => import('@/pages/AssistantSettingsPage'),
  '/database': () => import('@/pages/DatabasePage'),
  '/system-update': () => import('@/pages/SystemUpdatePage'),
  '/agent-tokens': () => import('@/pages/AgentTokensPage'),
  // 我的令牌：用户自助的人类凭证，所有登录用户可访问。
  '/my-tokens': () => import('@/pages/UserTokensPage'),
  // OAuth 授权管理：外部客户端被允许代表我访问 JM 的委派授权，可在此撤销。
  '/oauth-grants': () => import('@/pages/OAuthGrantsPage'),
  // 平台审批中心。
  '/approvals': () => import('@/pages/ApprovalsPage'),
  '/mcp-activity': () => import('@/pages/McpActivityPage'),
  '/agent-call-logs': () => import('@/pages/AgentCallLogsPage'),
  '/about': () => import('@/pages/AboutPage'),
  '/licenses': () => import('@/pages/LicensesPage'),
  // 全幅工具页（Workspace 里走独立的整屏分支，不在带内边距的工作区壳内）。
  '/super': () => import('@/components/console/SuperWorkbenchPage'),
  '/director': () => import('@/components/console/DirectorConsolePage'),
} satisfies Record<string, () => Promise<unknown>>

/** 宽类型视图：运行期按字符串查表时用（键的精确类型仍由上面保留给 `lazy()`）。 */
export const ROUTE_LOADERS: Record<string, () => Promise<unknown>> = ROUTE_CHUNKS

/** 路由表键集合（导航覆盖度自检用）。 */
export const ROUTE_KEYS: readonly string[] = Object.keys(ROUTE_CHUNKS)

function isRouteKey(path: string): path is keyof typeof ROUTE_CHUNKS {
  return Object.prototype.hasOwnProperty.call(ROUTE_CHUNKS, path)
}

/** 
 * 把具体路径归一到路由表键：先精确命中，再逐个动态段换成 `:id` 重试。
 *
 * 逐段替换足以覆盖本项目全部动态路由（`/instances/42`、`/instances/42/files`、
 * `/bots/sessions/abc`、`/client-channels/x/publish`），比引入完整路径匹配器便宜得多。
 * 未命中返回 `null`——预取是尽力而为，未知路径必须静默忽略而不是抛错。
 */
export function matchRouteKey(path: string): keyof typeof ROUTE_CHUNKS | null {
  if (isRouteKey(path)) return path
  const segments = path.split('/').filter(Boolean)
  for (let index = 0; index < segments.length; index += 1) {
    const candidate = `/${segments.map((segment, at) => (at === index ? ':id' : segment)).join('/')}`
    if (isRouteKey(candidate)) return candidate
  }
  return null
}
