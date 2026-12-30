import type { LucideIcon } from 'lucide-react'
import {
  Activity as ActivityIcon,
  Bot,
  Coins,
  DatabaseBackup,
  FileCog,
  FolderTree,
  LayoutDashboard,
  Network,
  Puzzle,
  Settings,
  TerminalSquare,
  Users,
} from 'lucide-react'
import type { CardType } from '@/lib/console/workspace-card'
import type { Capability } from './capabilities'

/** 
 * 服务器控制台的页签注册表与深链解析。
 * 从应用侧 `InstanceConsolePage` 拆出的纯逻辑：常量表 + 三个纯函数，无 React 与取数依赖。
 */

/** 控制台页签键。 */
export type TabKey = 'overview' | 'terminal' | 'resource' | 'plugins' | 'config' | 'monitor' | 'players' | 'business' | 'bot' | 'backup' | 'bcTopology' | 'settings'

/** 页签 → 工作台卡片类型（供「在编排台打开」用）。 */
export const TAB_CARD_TYPE: Partial<Record<TabKey, CardType>> = {
  terminal: 'terminal',
  plugins: 'plugins',
  business: 'business',
  bot: 'bot',
}

/** 需要固定视口并把内容滚动收口到页签内部的实例工具页。 */
export const INSTANCE_TOOL_TABS = ['terminal', 'resource', 'plugins', 'config', 'monitor', 'business', 'bot'] as const

export function isInstanceToolTab(value: string | null | undefined): boolean {
  return value != null && (INSTANCE_TOOL_TABS as readonly string[]).includes(value)
}

// Tab 全量登记表（448）：这是「有哪些 Tab、顺序如何、图标标签是什么」的唯一登记处；
// **实际渲染的可见集合由能力画像 `capabilities` 过滤**（见 useInstanceCapabilities），不再硬编码角色分支。
// Tab 重组：原「环境变量」页签并入「设置」页签；监控、进程、健康检查合并为「监控」页签，组内以二级锚点切换。
export const TAB_KEYS: TabKey[] = ['overview', 'terminal', 'resource', 'plugins', 'config', 'monitor', 'players', 'business', 'bot', 'backup', 'bcTopology', 'settings']

/** 页签职能分组键。 */
export type TabGroupKey = 'run' | 'config' | 'observe' | 'ops' | 'network' | 'system'

/** 页签 → 职能分组：分组小标签按「可见集合中每组首个页签」渲染（见视图层），
    能力收窄导致组首不可见时标签自动挪到组内下一个可见页签，不留孤儿成员。 */
export const TAB_GROUP: Record<TabKey, TabGroupKey> = {
  overview: 'run',
  terminal: 'run',
  resource: 'config',
  plugins: 'config',
  config: 'config',
  monitor: 'observe',
  players: 'observe',
  business: 'ops',
  bot: 'ops',
  backup: 'ops',
  bcTopology: 'network',
  settings: 'system',
}

/** 分组键 → 文案 i18n key。 */
export const TAB_GROUP_LABEL_KEY: Record<TabGroupKey, string> = {
  run: 'serverConsole.tabGroupRun',
  config: 'serverConsole.tabGroupConfig',
  observe: 'serverConsole.tabGroupObserve',
  ops: 'serverConsole.tabGroupOps',
  network: 'serverConsole.tabGroupNetwork',
  system: 'serverConsole.tabGroupSystem',
}

export const TAB_LABEL_KEY: Record<TabKey, string> = {
  overview: 'serverConsole.overview',
  terminal: 'serverConsole.console',
  resource: 'serverConsole.filesConfig',
  plugins: 'serverConsole.plugins',
  config: 'serverConsole.config',
  monitor: 'serverConsole.monitor',
  players: 'serverConsole.players',
  business: 'serverConsole.business',
  bot: 'serverConsole.bot',
  backup: 'serverConsole.backupSchedule',
  bcTopology: 'serverConsole.bcTopology',
  settings: 'serverConsole.settings',
}

export const TAB_ICON: Record<TabKey, LucideIcon> = {
  overview: LayoutDashboard,
  terminal: TerminalSquare,
  resource: FolderTree,
  plugins: Puzzle,
  config: FileCog,
  monitor: ActivityIcon,
  players: Users,
  business: Coins,
  bot: Bot,
  backup: DatabaseBackup,
  bcTopology: Network,
  settings: Settings,
}

/** 
 * 能力 → Tab 映射：画像 `capabilities` 中的每项**若对应一个 Tab**则落成 Tab。
 * 注意 `files` 能力对应 `resource` Tab（页签名「文件配置」），二者命名不同是历史包袱。
 * 动作级能力（如 `clone`：可克隆，用于行菜单显隐）刻意**不登记**，故为 Partial，
 * 会被 `visibleTabsFor` 过滤掉，不产生幽灵页签。
 */
export const CAPABILITY_TAB: Partial<Record<Capability, TabKey>> = {
  overview: 'overview',
  terminal: 'terminal',
  files: 'resource',
  plugins: 'plugins',
  metrics: 'monitor',
  players: 'players',
  business: 'business',
  bot: 'bot',
  backup: 'backup',
  bcTopology: 'bcTopology',
  process: 'monitor',
  health: 'monitor',
  config: 'config',
  settings: 'settings',
}

/** 将接口、深链和旧持久化值归一为当前页签键；未知值返回 null。 */
export function normalizeTabKey(value: unknown): TabKey | null {
  if (typeof value !== 'string') return null
  if (value === 'env') return 'settings'
  if (value === 'metrics' || value === 'process' || value === 'health') return 'monitor'
  return TAB_KEYS.includes(value as TabKey) ? (value as TabKey) : null
}

/** 按画像能力集合推导有序可见 Tab（画像为空回退全量，保证非白屏）。
    顺序恒取 TAB_KEYS 规范序过滤——能力数组自身的声明顺序不影响页签序，
    否则各画像数组排序不一致会把职能分组撕裂（教训：backup 在 backend 数组里
    声明在 settings 之后，运营组被系统组拦腰截断、组标签重复出现）。 */
export function visibleTabsFor(capabilities: Capability[]): TabKey[] {
  const tabSet = new Set(capabilities.map((c) => CAPABILITY_TAB[c]).filter((k): k is TabKey => !!k))
  const ordered = TAB_KEYS.filter((k) => tabSet.has(k))
  return ordered.length > 0 ? ordered : TAB_KEYS
}

/** 解析深链 `?tab=` 为活跃页签（未知值回退 overview）。 */
export function readActiveTab(searchParams: URLSearchParams): TabKey {
  return normalizeTabKey(searchParams.get('tab')) ?? 'overview'
}
