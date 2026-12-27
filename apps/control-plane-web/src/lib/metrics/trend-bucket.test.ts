import { describe, expect, it } from 'vitest'
import {
  isoOneNanosecondBefore,
  trendBucketBounds,
  trendBucketDrilldownAt,
  trendBucketDurationMs,
} from './trend-bucket'

/**
 * 趋势桶 → 时刻拆解快照上界（at）换算的回归锁。
 *
 * 背景（#169 + #172 联验阻断）：趋势点 ts 是桶起点，而 cluster-snapshot 的 at 是精确上界
 * （sampledAt ≤ at 的最近一拍）。把桶起点当 at 请求，会拿到上一个桶甚至空快照。
 * 换算规则：min(桶结束 − 1ns, 当前时间)，且绝不越过当前时间（不读未来样本）。
 */
describe('趋势桶长与后端 overviewBucket 对齐', () => {
  it('raw=1 分钟、5m=5 分钟、1h=1 小时', () => {
    expect(trendBucketDurationMs('raw')).toBe(60_000)
    expect(trendBucketDurationMs('5m')).toBe(5 * 60_000)
    expect(trendBucketDurationMs('1h')).toBe(60 * 60_000)
  })

  it('缺失或未知分辨率返回 null（不擅自猜桶长）', () => {
    expect(trendBucketDurationMs(undefined)).toBeNull()
    expect(trendBucketDurationMs(null)).toBeNull()
    expect(trendBucketDurationMs('')).toBeNull()
    expect(trendBucketDurationMs('auto')).toBeNull()
    expect(trendBucketDurationMs('30s')).toBeNull()
  })
})

describe('trendBucketBounds 桶区间', () => {
  it('给出 [起点, 结束) 的毫秒区间', () => {
    const ts = '2020-06-01T10:05:00Z'
    const startMs = Date.parse(ts)
    expect(trendBucketBounds(ts, '5m')).toEqual({ startMs, endMs: startMs + 5 * 60_000 })
    expect(trendBucketBounds(ts, 'raw')).toEqual({ startMs, endMs: startMs + 60_000 })
  })

  it('非法 ts 或未知分辨率返回 null', () => {
    expect(trendBucketBounds('not-a-date', 'raw')).toBeNull()
    expect(trendBucketBounds('2020-06-01T10:05:00Z', 'auto')).toBeNull()
  })
})

describe('isoOneNanosecondBefore 纳秒精度格式', () => {
  it('对齐整秒时回退一秒并落在 .999999999Z', () => {
    expect(isoOneNanosecondBefore(Date.parse('2020-06-01T10:05:00Z'))).toBe('2020-06-01T10:04:59.999999999Z')
  })

  it('毫秒未对齐时仍落在同一秒内', () => {
    expect(isoOneNanosecondBefore(Date.parse('2020-06-01T10:05:00.500Z'))).toBe('2020-06-01T10:05:00.499999999Z')
  })
})

describe('trendBucketDrilldownAt 换算已结束的桶', () => {
  const now = Date.parse('2020-06-01T12:00:00Z')

  it('5m 桶：上界 = 桶结束前 1ns，而不是桶起点', () => {
    const at = trendBucketDrilldownAt('2020-06-01T10:05:00Z', '5m', now)
    expect(at).toBe('2020-06-01T10:09:59.999999999Z')
    // 与桶起点（旧错误行为）明确不同：不会把请求打到上一桶/空采样。
    expect(at).not.toBe('2020-06-01T10:05:00.000Z')
  })

  it('raw 桶：1 分钟结束前 1ns', () => {
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'raw', now)).toBe('2020-06-01T10:05:59.999999999Z')
  })

  it('1h 桶：小时结束前 1ns', () => {
    expect(trendBucketDrilldownAt('2020-06-01T10:00:00Z', '1h', now)).toBe('2020-06-01T10:59:59.999999999Z')
  })

  it('now 恰在桶结束时刻：仍取结束前 1ns（不包含下一桶首个样本）', () => {
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'raw', Date.parse('2020-06-01T10:06:00Z'))).toBe(
      '2020-06-01T10:05:59.999999999Z',
    )
  })
})

describe('trendBucketDrilldownAt 桶尚未结束（不读未来样本）', () => {
  it('桶进行中：上界截到当前时间', () => {
    const now = Date.parse('2020-06-01T10:05:30.500Z')
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'raw', now)).toBe('2020-06-01T10:05:30.500Z')
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', '5m', now)).toBe('2020-06-01T10:05:30.500Z')
  })

  it('紧邻桶结束前 1ms：仍以当前时间为上界（小于桶结束前的纳秒时刻）', () => {
    const now = Date.parse('2020-06-01T10:05:59.999Z')
    const at = trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'raw', now)
    expect(at).toBe('2020-06-01T10:05:59.999Z')
    expect(Date.parse(at as string)).toBeLessThan(Date.parse('2020-06-01T10:06:00Z'))
  })

  it('点击未来桶（clock skew）也不越过当前时间', () => {
    const now = Date.parse('2020-06-01T10:05:30.500Z')
    expect(trendBucketDrilldownAt('2020-06-01T10:10:00Z', 'raw', now)).toBe('2020-06-01T10:05:30.500Z')
  })

  it('接受 Date 形式的 now', () => {
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'raw', new Date('2020-06-01T10:05:30.500Z'))).toBe(
      '2020-06-01T10:05:30.500Z',
    )
  })
})

describe('trendBucketDrilldownAt 无法换算时返回 null', () => {
  it('非法 ts / 未知分辨率 / 非法 now', () => {
    expect(trendBucketDrilldownAt('not-a-date', 'raw', Date.now())).toBeNull()
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'auto', Date.now())).toBeNull()
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', undefined, Date.now())).toBeNull()
    expect(trendBucketDrilldownAt('2020-06-01T10:05:00Z', 'raw', Number.NaN)).toBeNull()
  })
})
