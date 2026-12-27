import type { LucideIcon } from 'lucide-react'
import { Activity, Cpu, HeartPulse, Server, Stethoscope } from 'lucide-react'
import type { Capability } from './capabilities'

/** 监控页签内的分区键。 */
export type MonitorSectionKey = 'metrics' | 'server' | 'diagnostics' | 'process' | 'health'

/** 监控页签分区的规范顺序。 */
export const MONITOR_SECTIONS: readonly MonitorSectionKey[] = ['metrics', 'server', 'diagnostics', 'process', 'health']

/** 分区 → 标题 i18n key。 */
export const MONITOR_SECTION_LABEL_KEY: Record<MonitorSectionKey, string> = {
  metrics: 'serverConsole.monitorSections.metrics',
  server: 'serverConsole.monitorSections.server',
  diagnostics: 'serverConsole.monitorSections.diagnostics',
  process: 'serverConsole.monitorSections.process',
  health: 'serverConsole.monitorSections.health',
}

/** 分区 → 提示文案 i18n key。 */
export const MONITOR_SECTION_HINT_KEY: Record<MonitorSectionKey, string> = {
  metrics: 'serverConsole.monitorSectionHints.metrics',
  server: 'serverConsole.monitorSectionHints.server',
  diagnostics: 'serverConsole.monitorSectionHints.diagnostics',
  process: 'serverConsole.monitorSectionHints.process',
  health: 'serverConsole.monitorSectionHints.health',
}

/** 分区 → 图标。 */
export const MONITOR_SECTION_ICON: Record<MonitorSectionKey, LucideIcon> = {
  metrics: Activity,
  server: Server,
  diagnostics: Stethoscope,
  process: Cpu,
  health: HeartPulse,
}

/** 生成分区锚点 DOM id。 */
export function monitorSectionAnchorId(section: MonitorSectionKey): string {
  return `monitor-section-${section}`
}

/**
 * 推导监控页签可见分区：
 * 能力为空时回退 backend 分区保持非白屏；具备 metrics 能力时展示 backend 分区；
 * proxy/generic 画像以 process/health 作为真实监控分区，不套用 TPS 或 Bukkit 状态。
 */
export function visibleMonitorSections(capabilities: readonly Capability[]): MonitorSectionKey[] {
  if (capabilities.length === 0 || capabilities.includes('metrics')) return ['metrics', 'server', 'diagnostics']
  return (['process', 'health'] as const).filter((section) => capabilities.includes(section))
}

/** 解析当前分区：backend 可见集合中兼容旧别名；proxy/generic 保留 process/health 原分区，不可见时回退首个可见分区。 */
export function readMonitorSection(
  raw: string | null | undefined,
  visible: readonly MonitorSectionKey[],
): MonitorSectionKey {
  if (visible.length === 0) return 'metrics'
  const normalized = raw === 'process' && !visible.includes('process')
    ? 'metrics'
    : raw === 'health' && !visible.includes('health')
      ? 'server'
      : raw
  const matched = MONITOR_SECTIONS.find((section) => section === normalized && visible.includes(section))
  return matched ?? visible[0] ?? 'metrics'
}

/** 旧顶级页签键到监控分区的兼容映射。 */
export function legacyMonitorTabToSection(
  tab: string | null | undefined,
  visible: readonly MonitorSectionKey[] = ['metrics', 'server', 'diagnostics'],
): MonitorSectionKey | null {
  if (tab === 'metrics') return visible.includes('metrics') ? 'metrics' : visible[0] ?? 'metrics'
  if (tab === 'process') return visible.includes('process') ? 'process' : visible.includes('metrics') ? 'metrics' : visible[0] ?? 'metrics'
  if (tab === 'health') return visible.includes('health') ? 'health' : visible.includes('server') ? 'server' : visible[0] ?? 'metrics'
  return null
}
