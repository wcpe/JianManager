import { describe, expect, it } from 'vitest'
import { CAPABILITY_REGISTRY, UNIVERSAL_FALLBACK } from '@/lib/instances/capabilities'
import { canRequestObservedRegions, resolveMetricsTabStyle } from './metrics-source'

const backend = CAPABILITY_REGISTRY['minecraft_java:backend']
const beacon = CAPABILITY_REGISTRY['generic:beacon']

describe('区域投影仅对运行中且画像支持探针世界指标的实例启用', () => {
  it('运行态、世界语义、监控能力和探针来源缺一不可', () => {
    expect(canRequestObservedRegions(backend, 'RUNNING')).toBe(true)
    expect(canRequestObservedRegions(backend, 'STOPPED')).toBe(false)
    expect(canRequestObservedRegions(backend)).toBe(false)
    expect(canRequestObservedRegions({ ...backend, mcSemantics: false }, 'RUNNING')).toBe(false)
    expect(canRequestObservedRegions({ ...backend, capabilities: [] }, 'RUNNING')).toBe(false)
    expect(canRequestObservedRegions({ ...backend, sources: { metrics: ['direct'] } }, 'RUNNING')).toBe(false)
    expect(canRequestObservedRegions(UNIVERSAL_FALLBACK, 'RUNNING')).toBe(false)
  })
})

/** 
 *§2.1：metrics Tab 的探针有无两套样式判定。
 * 探针全量样式要求「画像声明 probe 来源」且「运行时探针可用」二者同时成立。
 */
describe('resolveMetricsTabStyle（探针有无两套样式判定）', () => {
  it.each(['STOPPED', 'CRASHED', 'DAMAGED'])('%s 时保留历史曲线，仍遵守能力和数据来源限制', (status) => {
    const signals = { status, probeAvailable: false }
    expect(resolveMetricsTabStyle(backend, signals)).toBe('probe')
    expect(resolveMetricsTabStyle({ ...backend, capabilities: [] }, signals)).toBe('lightweight')
    expect(resolveMetricsTabStyle(beacon, signals)).toBe('lightweight')
  })

  it('backend 画像 + 探针可用 → 探针全量样式', () => {
    expect(resolveMetricsTabStyle(backend, { probeAvailable: true })).toBe('probe')
  })

  it('backend 画像 + 探针不可用 → 轻量降级样式', () => {
    expect(resolveMetricsTabStyle(backend, { probeAvailable: false })).toBe('lightweight')
  })

  it('探针位缺省（undefined）视为不可用 → 轻量降级', () => {
    expect(resolveMetricsTabStyle(backend, {})).toBe('lightweight')
  })

  it('画像未声明 probe 为来源（beacon）→ 轻量降级，即便运行时探针被误置位', () => {
    expect(resolveMetricsTabStyle(beacon, { probeAvailable: true })).toBe('lightweight')
  })

  it('兜底画像（未知组合）无 metrics 来源 → 轻量降级', () => {
    expect(resolveMetricsTabStyle(UNIVERSAL_FALLBACK, { probeAvailable: true })).toBe('lightweight')
  })

  it('接入点：sourceAvailable.probe 优先于 probeAvailable', () => {
    expect(resolveMetricsTabStyle(backend, { probeAvailable: false, sourceAvailable: { probe: true } })).toBe('probe')
    expect(resolveMetricsTabStyle(backend, { probeAvailable: true, sourceAvailable: { probe: false } })).toBe('lightweight')
  })
})
