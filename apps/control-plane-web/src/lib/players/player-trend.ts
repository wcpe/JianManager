import type { SeriesPoint } from '@/lib/metrics/metric-series'

/** 
 * 玩家在线趋势的契约。
 *
 * 归包理由：趋势卡要按它渲染曲线与时段分布，应用侧 API 层改从包 import。
 */
export interface PlayerTrendResult {
  resolution: string
  timezone: string
  trend: SeriesPoint[]
  hourlyDist: number[]
  peakValue: number
  peakAt: string | null
  dailyAvg: number
}

/** 玩家峰值的统一口径结果。 */
export interface PlayerPeak {
  /** 峰值人数。 */
  value: number
  /** 峰值发生时刻（ISO）；无法确定（例如峰值取自「当前在线」）时为 null。 */
  at: string | null
  /**
   * 峰值来自哪个来源，供界面在需要时说清口径：
   * - `peak`：后端 `peakValue`（通常带 `peakAt`）；
   * - `series`：趋势曲线上的最大点（可回推发生时刻）；
   * - `current`：`/metrics/overview` 的当前在线（此刻即峰值，没有历史时刻）。
   */
  source: 'peak' | 'series' | 'current'
}

/**
 * 统一玩家峰值口径（首页 KPI 副标签与「玩家在线」读数卡共用）。
 *
 * 【为什么需要】此前两处各算各的：
 * - KPI 副标签把 `trend.peakValue`、曲线最大值与 `/metrics/overview` 的当前在线一起取 max；
 * - 「玩家在线」卡的峰值读数只认 `trend.peakValue`。
 * 输入相同却可能显示不同数字（当前在线大于后端峰值时最明显），同一屏上自相矛盾。
 *
 * 统一后：后端峰值、曲线各点、当前在线三方取最大。平手时优先「能讲清发生时刻」的来源
 * （后端峰值带 `peakAt`）→ 曲线最大点（有 `ts`）→ 最后才是当前在线（无历史时刻）。
 * 没有任何有限数值时返回 `null`（「不知道」而不是 0）。
 */
export function resolvePlayerPeak(
  trend?: PlayerTrendResult | null,
  currentPlayers?: number | null,
): PlayerPeak | null {
  const samples: { value: number; ts: string }[] = []
  for (const point of trend?.trend ?? []) {
    if (typeof point.avg === 'number' && Number.isFinite(point.avg)) {
      samples.push({ value: point.avg, ts: point.ts })
    }
  }
  const seriesMax = samples.length > 0 ? Math.max(...samples.map((s) => s.value)) : null
  const seriesPeak = seriesMax == null ? null : (samples.find((s) => s.value === seriesMax) ?? null)
  const peakValue =
    typeof trend?.peakValue === 'number' && Number.isFinite(trend.peakValue) ? trend.peakValue : null
  const current =
    typeof currentPlayers === 'number' && Number.isFinite(currentPlayers) ? currentPlayers : null

  const candidates = [peakValue, seriesMax, current].filter((v): v is number => v != null)
  if (candidates.length === 0) return null
  const value = Math.max(...candidates)

  // 平手优先级：后端峰值（有 peakAt）> 曲线最大点（有 ts）> 当前在线（无时刻）。
  if (peakValue != null && value === peakValue) {
    return { value, at: trend?.peakAt ?? seriesPeak?.ts ?? null, source: 'peak' }
  }
  if (seriesMax != null && value === seriesMax) {
    return { value, at: seriesPeak?.ts ?? null, source: 'series' }
  }
  return { value, at: null, source: 'current' }
}
