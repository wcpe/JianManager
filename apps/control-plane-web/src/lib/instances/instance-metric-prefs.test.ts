import { afterEach, beforeEach, vi, describe, expect, it } from 'vitest'

import {
  DEFAULT_INSTANCE_METRIC_PREFERENCES,
  readInstanceMetricPreferences,
  readLastTabForInstance,
  rememberLastTabForInstance,
  toggleInstanceChartMetric,
  toggleInstanceMetric,
  writeInstanceMetricPreferences,
} from './instance-metric-prefs'

const store = new Map<string, string>()
beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => void store.set(key, String(value)),
    removeItem: (key: string) => void store.delete(key),
    clear: () => store.clear(),
  })
})
afterEach(() => {
  vi.unstubAllGlobals()
  store.clear()
})

describe('实例指标偏好', () => {
  it('概览图表默认只启用 TPS、MSPT 与在线玩家', () => {
    expect(DEFAULT_INSTANCE_METRIC_PREFERENCES.chartVisible).toEqual({
      tps: true,
      mspt: true,
      online: true,
      cpu: false,
      memory: false,
    })
  })

  it('切换概览图表系列不影响状态栏读数显隐', () => {
    const next = toggleInstanceChartMetric(DEFAULT_INSTANCE_METRIC_PREFERENCES, 'cpu')
    expect(next.chartVisible.cpu).toBe(true)
    expect(next.visible.cpu).toBe(true)
    const hidden = toggleInstanceMetric(next, 'cpu')
    expect(hidden.visible.cpu).toBe(false)
    expect(hidden.chartVisible.cpu).toBe(true)
  })

  it('状态栏与图表偏好分别持久化并兼容旧存储', () => {
    const next = toggleInstanceMetric(DEFAULT_INSTANCE_METRIC_PREFERENCES, 'memory')
    writeInstanceMetricPreferences(7, next)
    const loaded = readInstanceMetricPreferences(7)
    expect(loaded.visible.memory).toBe(false)
    expect(loaded.chartVisible.memory).toBe(false)

    store.set('jm.instances.metricPreferences.v1.user.8', JSON.stringify({
      style: 'capsule',
      visible: { tps: false },
    }))
    const legacy = readInstanceMetricPreferences(8)
    expect(legacy.style).toBe('capsule')
    expect(legacy.visible.tps).toBe(false)
    expect(legacy.chartVisible).toEqual(DEFAULT_INSTANCE_METRIC_PREFERENCES.chartVisible)
  })

  it('最近页签读取时归一旧监控类页签', () => {
    store.set('jm.instances.lastTabByInstance.v1.user.12', JSON.stringify({
      1: 'metrics',
      2: 'process',
      3: 'health',
      4: 'config',
      5: 'env',
      6: 'unknown',
    }))
    expect(readLastTabForInstance(12, 1)).toBe('monitor')
    expect(readLastTabForInstance(12, 2)).toBe('monitor')
    expect(readLastTabForInstance(12, 3)).toBe('monitor')
    expect(readLastTabForInstance(12, 4)).toBe('config')
    expect(readLastTabForInstance(12, 5)).toBe('settings')
    expect(readLastTabForInstance(12, 6)).toBeNull()
  })

  it('清除存储后同时忘记指标偏好和实例页签', () => {
    writeInstanceMetricPreferences(31, toggleInstanceMetric(DEFAULT_INSTANCE_METRIC_PREFERENCES, 'memory'))
    rememberLastTabForInstance(31, 1, 'monitor')
    localStorage.clear()
    expect(readLastTabForInstance(31, 1)).toBeNull()
    expect(readInstanceMetricPreferences(31)).toEqual(DEFAULT_INSTANCE_METRIC_PREFERENCES)
  })

  it('外部替换页签记录后不合回已删除的实例，也不丢失其他窗口写入的页签', () => {
    const key = 'jm.instances.lastTabByInstance.v1.user.32'
    rememberLastTabForInstance(32, 1, 'monitor')
    localStorage.setItem(key, JSON.stringify({ 2: 'config' }))
    rememberLastTabForInstance(32, 3, 'settings')
    expect(readLastTabForInstance(32, 1)).toBeNull()
    expect(readLastTabForInstance(32, 2)).toBe('config')
    expect(readLastTabForInstance(32, 3)).toBe('settings')
    expect(JSON.parse(store.get(key)!)).toEqual({ 2: 'config', 3: 'settings' })
  })
})
