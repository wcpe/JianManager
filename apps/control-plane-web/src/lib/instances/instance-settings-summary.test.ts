import { describe, expect, it } from 'vitest'
import {
  classifyProbeStatus,
  formatInstanceUptime,
  instanceStatusReason,
  summarizeConfigSurface,
} from './instance-settings-summary'

describe('instance-settings-summary', () => {
  describe('formatInstanceUptime', () => {
    const now = Date.parse('2026-12-24T12:00:00Z')

    it('格式化天、小时和分钟，并对未来时间归零', () => {
      expect(formatInstanceUptime('2026-12-22T08:37:48Z', now)).toBe('2天 3小时')
      expect(formatInstanceUptime('2026-12-24T11:52:08Z', now)).toBe('7分 52秒')
      expect(formatInstanceUptime('2026-12-24T12:01:00Z', now)).toBe('0秒')
    })

    it('缺省或非法启动时间返回占位符', () => {
      expect(formatInstanceUptime(undefined, now)).toBe('—')
      expect(formatInstanceUptime(null, now)).toBe('—')
      expect(formatInstanceUptime('not-a-date', now)).toBe('—')
    })
  })

  describe('instanceStatusReason', () => {
    it('保留后端返回的失败原因并清理首尾空白', () => {
      expect(instanceStatusReason({ status: 'CRASHED', statusReason: '  端口被占用  ' })).toBe('端口被占用')
    })

    it('缺省原因按状态提供中文兜底', () => {
      expect(instanceStatusReason({ status: 'RUNNING' })).toBe('运行中')
      expect(instanceStatusReason({ status: 'STOPPED', statusReason: '   ' })).toBe('已停止')
      expect(instanceStatusReason({ status: 'DAMAGED' })).toBe('实例异常')
    })
  })

  describe('summarizeConfigSurface', () => {
    it('过滤 startup.*，统计文件引用和预览错误', () => {
      expect(summarizeConfigSurface([
        { itemKey: 'startup.jar', source: 'file', previewError: '不应计入' },
        { itemKey: 'server.motd', source: 'inline' },
        { itemKey: 'server.port', source: 'file' },
        { itemKey: 'server.level', source: 'file', previewError: '文件不存在' },
        { itemKey: 'server.empty', source: 'file', previewError: '   ' },
      ])).toEqual({ total: 4, fileReferences: 3, previewErrors: 1 })
    })

    it('缺省配置列表按空统计处理', () => {
      expect(summarizeConfigSurface()).toEqual({ total: 0, fileReferences: 0, previewErrors: 0 })
      expect(summarizeConfigSurface(null)).toEqual({ total: 0, fileReferences: 0, previewErrors: 0 })
    })
  })

  describe('classifyProbeStatus', () => {
    it('按连接通道优先级分类正常状态', () => {
      expect(classifyProbeStatus({ probeConnected: true, metricsActive: true, versionId: 1 })).toBe('connected')
      expect(classifyProbeStatus({ probeConnected: false, metricsActive: true, versionId: 1 })).toBe('metrics-only')
      expect(classifyProbeStatus({ probeConnected: false, metricsActive: false, versionId: 0 })).toBe('not-installed')
      expect(classifyProbeStatus({ probeConnected: false, metricsActive: false, versionId: 1 })).toBe('disconnected')
    })

    it('缺省数据未知，下发目标解析失败不能掩盖运行状态', () => {
      expect(classifyProbeStatus()).toBe('unknown')
      expect(classifyProbeStatus({ connectionUnknown: true, metricsActive: true })).toBe('unknown')
      expect(classifyProbeStatus(null)).toBe('unknown')
      expect(classifyProbeStatus({ probeConnected: true, versionError: '制品解析失败' })).toBe('connected')
      expect(classifyProbeStatus({ metricsActive: true, versionError: '制品解析失败' })).toBe('metrics-only')
      expect(classifyProbeStatus({ versionError: '制品解析失败' })).toBe('error')
    })
  })
})
