import type { LucideIcon } from 'lucide-react'
import { Activity, Server, Stethoscope } from 'lucide-react'
import type { Capability } from './capabilities'

/** 监控页签内的分区键。 */
export type MonitorSectionKey = 'metrics' | 'server' | 'diagnostics'

/** 监控页签分区的规范顺序。 */
export const MONITOR_SECTIONS: readonly MonitorSectionKey[] = ['metrics', 'server', 'diagnostics']

/** 分区 → 标题 i18n key。 */
export const MONITOR_SECTION_LABEL_KEY: Record<MonitorSectionKey, string> = {
  metrics: 'serverConsole.monitorSections.metrics',
  server: 'serverConsole.monitorSections.server',
  diagnostics: 'serverConsole.monitorSections.diagnostics',
}

/** 分区 → 提示文案 i18n key。 */
export const MONITOR_SECTION_HINT_KEY: Record<MonitorSectionKey, string> = {
  metrics: 'serverConsole.monitorSectionHints.metrics',
  server: 'serverConsole.monitorSectionHints.server',
  diagnostics: 'serverConsole.monitorSectionHints.diagnostics',
}

/** 分区 → 图标。 */
export const MONITOR_SECTION_ICON: Record<MonitorSectionKey, LucideIcon> = {
  metrics: Activity,
  server: Server,
  diagnostics: Stethoscope,
}

/** 生成分区锚点 DOM id。 */
export function monitorSectionAnchorId(section: MonitorSectionKey): string {
  return `monitor-section-${section}`
}

/**
 * 推导监控页签可见分区：
 * 能力为空时回退全部分区保持非白屏；具备 metrics 能力时展示全部分区；
 * 其余画像（如 proxy/beacon）只展示 KPI 顶栏，不渲染空分区导航。
 */
export function visibleMonitorSections(capabilities: readonly Capability[]): MonitorSectionKey[] {
  if (capabilities.length === 0) return [...MONITOR_SECTIONS]
  return capabilities.includes('metrics') ? [...MONITOR_SECTIONS] : []
}

/** 解析当前分区：旧别名 process→metrics、health→server，不可见时回退首个可见分区。 */
export function readMonitorSection(
  raw: string | null | undefined,
  visible: readonly MonitorSectionKey[],
): MonitorSectionKey {
  if (visible.length === 0) return 'metrics'
  const normalized = raw === 'process' ? 'metrics' : raw === 'health' ? 'server' : raw
  const matched = MONITOR_SECTIONS.find((section) => section === normalized && visible.includes(section))
  return matched ?? visible[0] ?? 'metrics'
}

/** 旧顶级页签键到监控分区的兼容映射。 */
export function legacyMonitorTabToSection(tab: string | null | undefined): MonitorSectionKey | null {
  if (tab === 'metrics' || tab === 'process') return 'metrics'
  if (tab === 'health') return 'server'
  return null
}
