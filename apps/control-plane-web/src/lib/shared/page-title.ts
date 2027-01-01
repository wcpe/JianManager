/** 
 * 路由 → 页面标题 i18n key 映射（全局顶栏轻量标题）。
 * 仅做「当前在哪个区」的轻量标题，不展开的统一页头/面包屑全量。
 * 纯函数，便于单测；子路由（如 /instances/:id）按首段归并到所属区。
 */

const gitOpsTitles: Record<string, string> = {
  guide: 'nav.gitGuide', fleet: 'nav.gitFleet', workbench: 'nav.releaseDesk', source: 'nav.gitHubSource', workspaces: 'nav.gitOpsWorkspace', imports: 'nav.gitOpsImport',
  managed: 'nav.gitManaged', plugins: 'nav.gitPlugins', drift: 'nav.gitDrift',
  manifests: 'nav.gitManifests', deliveries: 'nav.gitOpsDeliveries', rollback: 'nav.gitRollback',
}

/** 路由首段 → 标题 i18n key。与 `Workspace.tsx` 的路由表、`ConsoleSidebar` 的 nav.* 对齐。 */
const SEGMENT_TITLE_KEYS: Record<string, string> = {
  monitor: 'nav.monitoring',
  nodes: 'nav.nodes',
  instances: 'nav.allInstances',
  'config-files': 'nav.configFiles',
  networks: 'nav.networkTopology',
  players: 'nav.players',
  bots: 'nav.bots',
  alerts: 'nav.alerts',
  logs: 'nav.logs',
  statistics: 'nav.statistics',
  inbox: 'nav.inbox',
  pipelines: 'nav.pipelines',
  tasks: 'nav.tasks',
  notifications: 'nav.notifications',
  users: 'nav.users',
  groups: 'nav.groups',
  templates: 'nav.templates',
  'runtime-assets': 'nav.runtimeAssets',
  schedules: 'nav.schedules',
  backups: 'nav.backups',
  'backup-storages': 'nav.backupStorages',
  audit: 'nav.audit',
  'client-channels': 'nav.clientChannels',
  storage: 'nav.storage',
  settings: 'nav.systemSettings',
  database: 'nav.database',
  'system-update': 'nav.systemUpdate',
  'agent-tokens': 'nav.agentTokens',
  'mcp-activity': 'nav.mcpActivity',
  'my-tokens': 'nav.myTokens',
  'oauth-grants': 'nav.oauthGrants',
  'agent-call-logs': 'nav.agentCallLogs',
  about: 'nav.about',
  licenses: 'licenses.title',
}

/** 
 * 据 pathname 取页面标题 i18n key：
 * 根路径 → 平台首页；已知首段 → 对应区标题；未知 → 空串（调用方回退到通用「控制台」）。
 */
export function consoleTitleKey(pathname: string): string {
  const segs = pathname.split('/').filter(Boolean)
  if (segs[0] === 'gitops') return gitOpsTitles[segs[1] ?? ''] ?? 'nav.workspaceGitOps'
  if (segs[0] === 'runtime-assets' && segs[1] === 'versions') return 'artifactCatalog.title'
  if (segs[0] === 'networks') return segs[1] === 'topology' ? 'nav.networkTopology' : 'nav.groupManagement'
  const seg = segs[0]
  if (!seg) return 'nav.platformHome'
  return SEGMENT_TITLE_KEYS[seg] ?? ''
}
