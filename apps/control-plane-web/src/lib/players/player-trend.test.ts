import { describe, expect, it } from 'vitest'
import { resolvePlayerPeak, type PlayerTrendResult } from './player-trend'

/**
 * 玩家峰值统一口径的回归锁。
 *
 * 背景（X3）：KPI 副标签此前把 peakValue / 曲线最大值 / 当前在线一起取 max，
 * 而「玩家在线」读数卡只认 peakValue —— 同一屏可出现 26 与 12 两个「峰值」。
 * 统一后两处共用 `resolvePlayerPeak`：三方取最大，平手时优先能讲清发生时刻的来源。
 */
function makeTrend(over: Partial<PlayerTrendResult> = {}): PlayerTrendResult {
  return {
    resolution: 'raw',
    timezone: 'UTC',
    trend: [],
    hourlyDist: [],
    peakValue: 0,
    peakAt: null,
    dailyAvg: 0,
    ...over,
  }
}

describe('resolvePlayerPeak 统一口径', () => {
  it('无任何可用输入时返回 null（不知道，不是 0）', () => {
    expect(resolvePlayerPeak(undefined, undefined)).toBeNull()
    expect(resolvePlayerPeak(null, null)).toBeNull()
    expect(resolvePlayerPeak(makeTrend({ peakValue: Number.NaN }), null)).toBeNull()
  })

  it('后端峰值与曲线一致：source=peak，携带后端 peakAt', () => {
    const trend = makeTrend({
      trend: [
        { ts: '2020-06-01T10:00:00Z', avg: 10, min: 10, max: 10 },
        { ts: '2020-06-01T10:01:00Z', avg: 12, min: 12, max: 12 },
      ],
      peakValue: 12,
      peakAt: '2020-06-01T10:01:00Z',
    })
    expect(resolvePlayerPeak(trend, 8)).toEqual({
      value: 12,
      at: '2020-06-01T10:01:00Z',
      source: 'peak',
    })
  })

  it('当前在线高于后端峰值：两处都取当前在线，source=current 且无发生时刻', () => {
    const trend = makeTrend({
      trend: [
        { ts: '2020-06-01T10:00:00Z', avg: 10, min: 10, max: 10 },
        { ts: '2020-06-01T10:01:00Z', avg: 12, min: 12, max: 12 },
      ],
      peakValue: 12,
      peakAt: '2020-06-01T10:01:00Z',
    })
    // 旧实现：KPI 副标签 26、读数卡 12 —— 现在统一为 26。
    expect(resolvePlayerPeak(trend, 26)).toEqual({ value: 26, at: null, source: 'current' })
  })

  it('曲线最大点高于后端 peakValue：取曲线最大值并回推该点 ts', () => {
    const trend = makeTrend({
      trend: [
        { ts: '2020-06-01T10:00:00Z', avg: 18, min: 18, max: 18 },
        { ts: '2020-06-01T10:01:00Z', avg: 9, min: 9, max: 9 },
      ],
      peakValue: 12,
      peakAt: '2020-06-01T10:01:00Z',
    })
    expect(resolvePlayerPeak(trend, 8)).toEqual({
      value: 18,
      at: '2020-06-01T10:00:00Z',
      source: 'series',
    })
  })

  it('平手时优先后端峰值（有发生时刻），其次曲线点', () => {
    const trend = makeTrend({
      trend: [{ ts: '2020-06-01T10:00:00Z', avg: 12, min: 12, max: 12 }],
      peakValue: 12,
      peakAt: '2020-06-01T10:00:00Z',
    })
    expect(resolvePlayerPeak(trend, 12)).toEqual({
      value: 12,
      at: '2020-06-01T10:00:00Z',
      source: 'peak',
    })
    // 后端没给 peakAt 时退回曲线最大点 ts（仍能说出发生时刻）
    const noPeakAt = makeTrend({
      trend: [{ ts: '2020-06-01T10:00:00Z', avg: 12, min: 12, max: 12 }],
      peakValue: 12,
      peakAt: null,
    })
    expect(resolvePlayerPeak(noPeakAt, 5)).toEqual({
      value: 12,
      at: '2020-06-01T10:00:00Z',
      source: 'peak',
    })
  })

  it('忽略缺测点（avg=null）与非有限值，不把 null 当 0', () => {
    const trend = makeTrend({
      trend: [
        { ts: '2020-06-01T10:00:00Z', avg: null, min: null, max: null },
        { ts: '2020-06-01T10:01:00Z', avg: 7, min: 7, max: 7 },
      ],
      peakValue: Number.NaN,
      peakAt: null,
    })
    expect(resolvePlayerPeak(trend, null)).toEqual({
      value: 7,
      at: '2020-06-01T10:01:00Z',
      source: 'series',
    })
  })
})
