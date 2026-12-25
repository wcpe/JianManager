import { describe, expect, it } from 'vitest'
import { Activity, Server, Stethoscope } from 'lucide-react'
import {
  MONITOR_SECTIONS,
  MONITOR_SECTION_HINT_KEY,
  MONITOR_SECTION_ICON,
  MONITOR_SECTION_LABEL_KEY,
  legacyMonitorTabToSection,
  monitorSectionAnchorId,
  readMonitorSection,
  visibleMonitorSections,
} from './instance-monitor-sections'

describe('实例监控分区', () => {
  it('分区常量、标签、提示、图标和锚点契约保持稳定', () => {
    expect(MONITOR_SECTIONS).toEqual(['metrics', 'server', 'diagnostics'])
    expect(MONITOR_SECTION_LABEL_KEY).toEqual({
      metrics: 'serverConsole.monitorSections.metrics',
      server: 'serverConsole.monitorSections.server',
      diagnostics: 'serverConsole.monitorSections.diagnostics',
    })
    expect(MONITOR_SECTION_HINT_KEY).toEqual({
      metrics: 'serverConsole.monitorSectionHints.metrics',
      server: 'serverConsole.monitorSectionHints.server',
      diagnostics: 'serverConsole.monitorSectionHints.diagnostics',
    })
    expect(MONITOR_SECTION_ICON).toEqual({ metrics: Activity, server: Server, diagnostics: Stethoscope })
    expect(monitorSectionAnchorId('metrics')).toBe('monitor-section-metrics')
    expect(monitorSectionAnchorId('server')).toBe('monitor-section-server')
    expect(monitorSectionAnchorId('diagnostics')).toBe('monitor-section-diagnostics')
  })

  it('空能力回退全部分区，包含 metrics 能力展示全部分区，其余画像不显示分区', () => {
    expect(visibleMonitorSections([])).toEqual(['metrics', 'server', 'diagnostics'])
    expect(visibleMonitorSections(['overview', 'metrics', 'process'])).toEqual(['metrics', 'server', 'diagnostics'])
    expect(visibleMonitorSections(['process', 'health', 'overview'])).toEqual([])
    expect(visibleMonitorSections(['overview', 'terminal'])).toEqual([])
  })

  it('解析新分区与旧别名，不可见或空集合时安全回退', () => {
    expect(readMonitorSection('metrics', ['metrics', 'server', 'diagnostics'])).toBe('metrics')
    expect(readMonitorSection('server', ['metrics', 'server', 'diagnostics'])).toBe('server')
    expect(readMonitorSection('diagnostics', ['metrics', 'server', 'diagnostics'])).toBe('diagnostics')
    expect(readMonitorSection('process', ['metrics', 'server', 'diagnostics'])).toBe('metrics')
    expect(readMonitorSection('health', ['metrics', 'server', 'diagnostics'])).toBe('server')
    expect(readMonitorSection('health', ['metrics', 'diagnostics', 'server'])).toBe('server')
    expect(readMonitorSection('process', ['server', 'diagnostics'])).toBe('server')
    expect(readMonitorSection('bad', ['server', 'diagnostics'])).toBe('server')
    expect(readMonitorSection(null, ['diagnostics'])).toBe('diagnostics')
    expect(readMonitorSection('health', [])).toBe('metrics')
  })

  it('旧顶级页签映射到新分区，其余值返回 null', () => {
    expect(legacyMonitorTabToSection('metrics')).toBe('metrics')
    expect(legacyMonitorTabToSection('process')).toBe('metrics')
    expect(legacyMonitorTabToSection('health')).toBe('server')
    expect(legacyMonitorTabToSection('monitor')).toBeNull()
    expect(legacyMonitorTabToSection('config')).toBeNull()
    expect(legacyMonitorTabToSection('server')).toBeNull()
    expect(legacyMonitorTabToSection('diagnostics')).toBeNull()
    expect(legacyMonitorTabToSection(null)).toBeNull()
    expect(legacyMonitorTabToSection(undefined)).toBeNull()
  })
})
