import type { TabKey } from './instance-console-tabs'
import { TAB_KEYS, normalizeTabKey } from './instance-console-tabs'

/** 实例详情页的默认入口模式。 */
export type InstanceTabPreferenceMode = 'follow-last' | 'fixed'

/** 持久化的实例页签偏好：入口模式 + 页签显示顺序。 */
export interface InstanceTabPreferences {
  mode: InstanceTabPreferenceMode
  fixedTab: TabKey
  lastTab: TabKey
  /** 页签栏完整显示顺序；空间不足时由视图按实际宽度动态收纳到「更多」。 */
  tabOrder: TabKey[]
}

export const DEFAULT_INSTANCE_TAB_ORDER: TabKey[] = [...TAB_KEYS]

const STORAGE_PREFIX = 'jm.instances.consoleTabPreferences.v1.user.'
export const DEFAULT_INSTANCE_TAB_PREFERENCES: InstanceTabPreferences = {
  mode: 'follow-last',
  fixedTab: 'overview',
  lastTab: 'overview',
  tabOrder: [...DEFAULT_INSTANCE_TAB_ORDER],
}

function normalizeTab(value: unknown, fallback: TabKey): TabKey {
  return normalizeTabKey(value) ?? fallback
}

function normalizeTabList(value: unknown): TabKey[] {
  if (!Array.isArray(value)) return []
  const result: TabKey[] = []
  for (const item of value) {
    const tab = normalizeTabKey(item)
    if (tab && !result.includes(tab)) result.push(tab)
  }
  return result
}

/** 归一化顺序：兼容旧版两区字段，保持用户顺序、去重，并补齐新页签。 */
function normalizeTabOrder(raw: Record<string, unknown>): TabKey[] {
  const direct = Array.isArray(raw.tabOrder) ? normalizeTabList(raw.tabOrder) : []
  const legacy = direct.length > 0
    ? direct
    : [...normalizeTabList(raw.pinnedTabs), ...normalizeTabList(raw.moreTabs)]
  const order = legacy.length > 0 ? legacy : [...TAB_KEYS]
  for (const key of TAB_KEYS) {
    if (!order.includes(key)) order.push(key)
  }
  return order
}

function normalizePreferences(value: unknown): InstanceTabPreferences {
  if (!value || typeof value !== 'object') return DEFAULT_INSTANCE_TAB_PREFERENCES
  const raw = value as Record<string, unknown>
  if (raw.mode !== 'fixed' && raw.mode !== 'follow-last') return DEFAULT_INSTANCE_TAB_PREFERENCES
  const fixedTab = normalizeTab(raw.fixedTab, 'overview')
  const lastTab = normalizeTab(raw.lastTab, 'overview')
  return { mode: raw.mode, fixedTab, lastTab, tabOrder: normalizeTabOrder(raw) }
}

function storageKey(userId: number | null | undefined): string {
  return `${STORAGE_PREFIX}${userId && userId > 0 ? userId : 'anonymous'}`
}

const memoryPreferences = new Map<string, InstanceTabPreferences>()

/** 安全读取用户页签偏好，存储损坏或不可用时回退默认值。 */
export function readInstanceTabPreferences(userId: number | null | undefined): InstanceTabPreferences {
  const key = storageKey(userId)
  try {
    const stored = typeof localStorage === 'undefined' ? null : localStorage.getItem(key)
    if (stored != null) {
      const parsed = normalizePreferences(JSON.parse(stored))
      memoryPreferences.set(key, parsed)
      return parsed
    }
  } catch {
    // 隐私模式、存储损坏或配额异常时退化为内存默认值，不阻断实例页。
  }
  return memoryPreferences.get(key) ?? DEFAULT_INSTANCE_TAB_PREFERENCES
}

/** 写入用户页签偏好；本地存储不可写时仍保留当前页面生命周期内的值。 */
export function writeInstanceTabPreferences(
  userId: number | null | undefined,
  preferences: InstanceTabPreferences,
): void {
  const key = storageKey(userId)
  const normalized = normalizePreferences(preferences)
  memoryPreferences.set(key, normalized)
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(key, JSON.stringify(normalized))
  } catch {
    // 内存值已保存，刷新页面时回到安全默认值。
  }
}

/** 资源页的旧分段指向设置表单。独立的 config 页签仍是结构化配置编辑器。 */
export function legacySettingsSection(params: URLSearchParams): 'env' | 'config' | null {
  const tab = params.get('tab')
  if (tab === 'env') return 'env'
  if (tab !== null && tab !== 'resource') return null
  const seg = params.get('seg')
  return seg === 'env' || seg === 'config' ? seg : null
}

/** 解析显式深链、旧资源深链和用户默认偏好的优先级。 */
export function resolveInstanceTab(args: {
  searchParams: URLSearchParams
  preferences: InstanceTabPreferences
  visibleTabs: readonly TabKey[]
  /** 可选：这台实例最后一次手动打开的页签，优先于账号级 lastTab。 */
  instanceLastTab?: TabKey | null
}): TabKey {
  const { searchParams, preferences, visibleTabs, instanceLastTab } = args
  if (visibleTabs.length === 0) return 'overview'

  const rawTab = searchParams.get('tab')
  const requested = legacySettingsSection(searchParams)
    ? 'settings'
    : rawTab !== null
      ? normalizeTab(rawTab, 'overview')
      : searchParams.has('seg') ? 'resource' : null
  if (requested != null) {
    const tab = TAB_KEYS.includes(requested as TabKey) ? (requested as TabKey) : 'overview'
    return visibleTabs.includes(tab) ? tab : 'overview'
  }

  const preferredRaw = preferences.mode === 'fixed'
    ? preferences.fixedTab
    : (instanceLastTab ?? preferences.lastTab)
  const preferred = normalizeTab(preferredRaw, 'overview')
  return visibleTabs.includes(preferred) ? preferred : 'overview'
}

/** 从当前实例路径构造跨实例入口，只继承实例控制台的 tab/seg 查询。 */
export function buildInstanceConsolePath(instanceId: number, currentPath: string, search: string): string {
  const params = new URLSearchParams(search)
  const isInstanceConsole = /^\/instances\/\d+$/.test(currentPath)
  if (!isInstanceConsole) return `/instances/${instanceId}`
  return params.toString() ? `/instances/${instanceId}?${params.toString()}` : `/instances/${instanceId}`
}

/** 记录手动页签选择；fixed 模式只保留最近选择，不改变固定入口。 */
export function rememberInstanceTab(
  userId: number | null | undefined,
  current: InstanceTabPreferences,
  tab: TabKey,
): InstanceTabPreferences {
  const next = { ...current, lastTab: tab }
  writeInstanceTabPreferences(userId, next)
  return next
}

/** 将当前页签设为固定默认入口。 */
export function fixInstanceTab(
  userId: number | null | undefined,
  current: InstanceTabPreferences,
  tab: TabKey,
): InstanceTabPreferences {
  const next = { ...current, mode: 'fixed' as const, fixedTab: tab, lastTab: tab }
  writeInstanceTabPreferences(userId, next)
  return next
}

/** 恢复跟随上次手动选择。 */
export function followLastInstanceTab(
  userId: number | null | undefined,
  current: InstanceTabPreferences,
): InstanceTabPreferences {
  const next = { ...current, mode: 'follow-last' as const }
  writeInstanceTabPreferences(userId, next)
  return next
}

/** 更新页签显示顺序，并整体写入本地偏好。 */
export function setInstanceTabOrder(
  userId: number | null | undefined,
  current: InstanceTabPreferences,
  tabOrder: TabKey[],
): InstanceTabPreferences {
  const next = normalizePreferences({ ...current, tabOrder })
  writeInstanceTabPreferences(userId, next)
  return next
}
