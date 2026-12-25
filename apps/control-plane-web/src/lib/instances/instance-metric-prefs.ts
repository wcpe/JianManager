import type { TabKey } from './instance-console-tabs'
import { normalizeTabKey } from './instance-console-tabs'

/** 实例工作区指标卡样式；与设置页的四种预览一致。 */
export type InstanceMetricStyle = 'labels' | 'curve' | 'capsule' | 'large'

/** 顶部状态栏可配置的读数。 */
export type InstanceMetricKey = 'tps' | 'mspt' | 'online' | 'cpu' | 'memory' | 'netRx' | 'netTx'

/** 概览多系列图表可勾选的系列；与状态栏读数显隐相互独立。 */
export type InstanceChartMetricKey = 'tps' | 'mspt' | 'online' | 'cpu' | 'memory'

export interface InstanceMetricPreferences {
  style: InstanceMetricStyle
  /** 顶部状态栏自己配置的读数显隐。 */
  visible: Record<InstanceMetricKey, boolean>
  /** 概览图表的系列显隐；默认只展示 TPS、MSPT 与在线玩家。 */
  chartVisible: Record<InstanceChartMetricKey, boolean>
}

export const INSTANCE_METRIC_KEYS: readonly InstanceMetricKey[] = ['tps', 'mspt', 'online', 'cpu', 'memory', 'netRx', 'netTx']
export const INSTANCE_CHART_METRIC_KEYS: readonly InstanceChartMetricKey[] = ['tps', 'mspt', 'online', 'cpu', 'memory']

export const DEFAULT_INSTANCE_CHART_VISIBLE: Record<InstanceChartMetricKey, boolean> = {
  tps: true,
  mspt: true,
  online: true,
  cpu: false,
  memory: false,
}

export const DEFAULT_INSTANCE_METRIC_PREFERENCES: InstanceMetricPreferences = {
  style: 'curve',
  visible: {
    tps: true,
    mspt: true,
    online: true,
    cpu: true,
    memory: true,
    netRx: true,
    netTx: true,
  },
  chartVisible: { ...DEFAULT_INSTANCE_CHART_VISIBLE },
}

const PREF_KEY_PREFIX = 'jm.instances.metricPreferences.v1.user.'
const LAST_TAB_BY_INSTANCE_KEY = 'jm.instances.lastTabByInstance.v1.user.'
const memoryPreferences = new Map<string, InstanceMetricPreferences>()
const memoryInstanceTabs = new Map<string, Partial<Record<number, TabKey>>>()

function storageKey(userId: number | null | undefined): string {
  return `${PREF_KEY_PREFIX}${userId && userId > 0 ? userId : 'anonymous'}`
}

function lastTabKey(userId: number | null | undefined): string {
  return `${LAST_TAB_BY_INSTANCE_KEY}${userId && userId > 0 ? userId : 'anonymous'}`
}

function normalizePreferences(value: unknown): InstanceMetricPreferences {
  if (!value || typeof value !== 'object') return DEFAULT_INSTANCE_METRIC_PREFERENCES
  const raw = value as Record<string, unknown>
  const style: InstanceMetricStyle =
    raw.style === 'labels' || raw.style === 'curve' || raw.style === 'capsule' || raw.style === 'large'
      ? raw.style
      : DEFAULT_INSTANCE_METRIC_PREFERENCES.style
  const rawVisible = raw.visible && typeof raw.visible === 'object' ? raw.visible as Record<string, unknown> : {}
  const visible = { ...DEFAULT_INSTANCE_METRIC_PREFERENCES.visible }
  for (const key of INSTANCE_METRIC_KEYS) {
    if (typeof rawVisible[key] === 'boolean') visible[key] = rawVisible[key] as boolean
  }
  const rawChartVisible = raw.chartVisible && typeof raw.chartVisible === 'object' ? raw.chartVisible as Record<string, unknown> : {}
  const chartVisible = { ...DEFAULT_INSTANCE_CHART_VISIBLE }
  for (const key of INSTANCE_CHART_METRIC_KEYS) {
    if (typeof rawChartVisible[key] === 'boolean') chartVisible[key] = rawChartVisible[key] as boolean
  }
  return { style, visible, chartVisible }
}

/** 读取当前用户的实例指标卡偏好。 */
export function readInstanceMetricPreferences(userId: number | null | undefined): InstanceMetricPreferences {
  const key = storageKey(userId)
  try {
    const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(key)
    if (raw) {
      const parsed = normalizePreferences(JSON.parse(raw))
      memoryPreferences.set(key, parsed)
      return parsed
    }
  } catch {
    // 存储不可用时使用内存默认值，不影响实例页渲染。
  }
  return memoryPreferences.get(key) ?? DEFAULT_INSTANCE_METRIC_PREFERENCES
}

/** 保存当前用户的实例指标卡偏好。 */
export function writeInstanceMetricPreferences(
  userId: number | null | undefined,
  preferences: InstanceMetricPreferences,
): void {
  const key = storageKey(userId)
  const normalized = normalizePreferences(preferences)
  memoryPreferences.set(key, normalized)
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(key, JSON.stringify(normalized))
  } catch {
    // 内存值已保存。
  }
}

/** 更新读数显示/隐藏，至少保留一项可选，避免空状态无法恢复。 */
export function toggleInstanceMetric(
  preferences: InstanceMetricPreferences,
  metric: InstanceMetricKey,
): InstanceMetricPreferences {
  const nextVisible = { ...preferences.visible, [metric]: !preferences.visible[metric] }
  if (!INSTANCE_METRIC_KEYS.some((key) => nextVisible[key])) return preferences
  return { ...preferences, visible: nextVisible }
}

/** 更新概览图表系列显隐，不影响状态栏读数配置；至少保留一个系列。 */
export function toggleInstanceChartMetric(
  preferences: InstanceMetricPreferences,
  metric: InstanceChartMetricKey,
): InstanceMetricPreferences {
  const nextChartVisible = { ...preferences.chartVisible, [metric]: !preferences.chartVisible[metric] }
  if (!INSTANCE_CHART_METRIC_KEYS.some((key) => nextChartVisible[key])) return preferences
  return { ...preferences, chartVisible: nextChartVisible }
}

/** 切换样式；不修改当前读数显隐。 */
export function setInstanceMetricStyle(
  preferences: InstanceMetricPreferences,
  style: InstanceMetricStyle,
): InstanceMetricPreferences {
  return { ...preferences, style }
}

/** 恢复默认样式、状态栏读数与概览图表系列。 */
export function resetInstanceMetricPreferences(): InstanceMetricPreferences {
  return {
    style: DEFAULT_INSTANCE_METRIC_PREFERENCES.style,
    visible: { ...DEFAULT_INSTANCE_METRIC_PREFERENCES.visible },
    chartVisible: { ...DEFAULT_INSTANCE_CHART_VISIBLE },
  }
}

function normalizeLastTab(value: unknown): TabKey | null {
  return normalizeTabKey(value)
}

/** 读取某台实例最后一次手动打开的页签（用于侧栏快速跳转）。 */
export function readLastTabForInstance(userId: number | null | undefined, instanceId: number): TabKey | null {
  const key = lastTabKey(userId)
  try {
    const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(key)
    if (raw) {
      const parsed = JSON.parse(raw) as Record<string, unknown>
      const map = memoryInstanceTabs.get(key) ?? {}
      for (const [id, tab] of Object.entries(parsed)) {
        const normalized = normalizeLastTab(tab)
        if (normalized && Number(id) > 0) map[Number(id)] = normalized
      }
      memoryInstanceTabs.set(key, map)
    }
  } catch {
    // 损坏的本地存储回落到内存值。
  }
  return memoryInstanceTabs.get(key)?.[instanceId] ?? null
}

/** 记录某台实例最后一次手动打开的页签。 */
export function rememberLastTabForInstance(userId: number | null | undefined, instanceId: number, tab: TabKey): void {
  const key = lastTabKey(userId)
  if (memoryInstanceTabs.get(key)?.[instanceId] === tab) return
  const map = { ...(memoryInstanceTabs.get(key) ?? {}), [instanceId]: tab }
  memoryInstanceTabs.set(key, map)
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(key, JSON.stringify(map))
  } catch {
    // 内存值已保存。
  }
}
