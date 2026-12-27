import { describe, expect, it } from 'vitest'
import { Activity, Cpu, HeartPulse, Server, Stethoscope } from 'lucide-react'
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
    expect(MONITOR_SECTIONS).toEqual(['metrics', 'server', 'diagnostics', 'process', 'health'])
    expect(MONITOR_SECTION_LABEL_KEY).toEqual({
      metrics: 'serverConsole.monitorSections.metrics',
      server: 'serverConsole.monitorSections.server',
      diagnostics: 'serverConsole.monitorSections.diagnostics',
      process: 'serverConsole.monitorSections.process',
      health: 'serverConsole.monitorSections.health',
    })
    expect(MONITOR_SECTION_HINT_KEY).toEqual({
      metrics: 'serverConsole.monitorSectionHints.metrics',
      server: 'serverConsole.monitorSectionHints.server',
      diagnostics: 'serverConsole.monitorSectionHints.diagnostics',
      process: 'serverConsole.monitorSectionHints.process',
      health: 'serverConsole.monitorSectionHints.health',
    })
    expect(MONITOR_SECTION_ICON).toEqual({
      metrics: Activity, server: Server, diagnostics: Stethoscope, process: Cpu, health: HeartPulse,
    })
    expect(monitorSectionAnchorId('metrics')).toBe('monitor-section-metrics')
    expect(monitorSectionAnchorId('server')).toBe('monitor-section-server')
    expect(monitorSectionAnchorId('diagnostics')).toBe('monitor-section-diagnostics')
    expect(monitorSectionAnchorId('process')).toBe('monitor-section-process')
    expect(monitorSectionAnchorId('health')).toBe('monitor-section-health')
  })

  it('空能力回退 backend 分区，metrics 保持 backend 分区，proxy/generic 展示 process/health', () => {
    expect(visibleMonitorSections([])).toEqual(['metrics', 'server', 'diagnostics'])
    expect(visibleMonitorSections(['overview', 'metrics', 'process'])).toEqual(['metrics', 'server', 'diagnostics'])
    expect(visibleMonitorSections(['process', 'health', 'overview'])).toEqual(['process', 'health'])
    expect(visibleMonitorSections(['overview', 'terminal'])).toEqual([])
  })

  it('解析新分区与旧别名，不可见或空集合时安全回退', () => {
    expect(readMonitorSection('metrics', ['metrics', 'server', 'diagnostics'])).toBe('metrics')
    expect(readMonitorSection('server', ['metrics', 'server', 'diagnostics'])).toBe('server')
    expect(readMonitorSection('diagnostics', ['metrics', 'server', 'diagnostics'])).toBe('diagnostics')
    expect(readMonitorSection('process', ['metrics', 'server', 'diagnostics'])).toBe('metrics')
    expect(readMonitorSection('health', ['metrics', 'server', 'diagnostics'])).toBe('server')
    expect(readMonitorSection('process', ['process', 'health'])).toBe('process')
    expect(readMonitorSection('health', ['process', 'health'])).toBe('health')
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
  expect(legacyMonitorTabToSection('health', ['process', 'health'])).toBe('health')
  expect(legacyMonitorTabToSection('process', ['process', 'health'])).toBe('process')
    expect(legacyMonitorTabToSection('monitor')).toBeNull()
    expect(legacyMonitorTabToSection('config')).toBeNull()
    expect(legacyMonitorTabToSection('server')).toBeNull()
    expect(legacyMonitorTabToSection('diagnostics')).toBeNull()
    expect(legacyMonitorTabToSection(null)).toBeNull()
    expect(legacyMonitorTabToSection(undefined)).toBeNull()
  })
})
