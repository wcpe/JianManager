/**
 * 趋势桶 → 「时刻拆解」快照查询上界（`at`）的换算。
 *
 * 【为什么需要】`/metrics/overview` 与 `/metrics/players/trend` 的每个点 `ts` 是**桶起点**
 * （后端 `service.aggregateTrend` 把桶内最早样本时刻截断到桶起点），而
 * `/metrics/cluster-snapshot` 的 `at` 是**精确上界**（取 `sampledAt ≤ at` 的最近一拍）。
 * 直接把桶起点当 `at` 去请求，会落在「上一个桶」甚至「无采样」——例如 14:20 的 1 分钟桶
 * 真实样本上报在 14:20:21，请求 `at=14:20:00` 只能拿到更早的数据，首点永远是空。
 *
 * 【怎么换算】点击桶 `ts` 时取**桶结束前 1ns** 作上界：既覆盖桶内全部样本，又不会读到
 * 下一个桶（下一桶起点恰好等于本桶结束）。桶尚未结束时以「当前时间」为上限，避免把
 * 未来样本读出来。`at` 仍然是精确上界语义——这里只是把「用户选中的桶」翻译成正确的上界，
 * 服务端比较逻辑（`sampledAt ≤ at`）完全不变。
 *
 * 【为什么是 1ns 而不是 1ms】样本时间戳可带纳秒；用 1ms 会漏掉落在桶末最后 1ms 内的样本。
 * 用 RFC3339 纳秒精度字符串（`.999999999Z`）表达，Go 侧 `time.RFC3339Nano` 可直接解析。
 */

/**
 * 各分辨率档位的对外桶长（毫秒），与后端 `overviewBucket` 严格对齐：
 * `raw`=1 分钟、`5m`=5 分钟、`1h`=1 小时。
 *
 * 注意 `raw` 的桶长是 1 分钟而不是原始采样节奏（30s）：`aggregateTrend` 的
 * `overviewBucket("raw")` 返回 `time.Minute`，趋势点的 `ts` 按分钟对齐。
 */
const TREND_BUCKET_MS: Record<string, number> = {
  raw: 60_000,
  '5m': 5 * 60_000,
  '1h': 60 * 60_000,
}

/** 分辨率档位的对外桶长；未知/缺失返回 `null`（不擅自猜测桶长）。 */
export function trendBucketDurationMs(resolution: string | null | undefined): number | null {
  if (!resolution) return null
  return TREND_BUCKET_MS[resolution] ?? null
}

/** 一个趋势桶覆盖的毫秒区间 `[startMs, endMs)`。 */
export interface TrendBucketBounds {
  startMs: number
  /** 桶结束时刻（不含）——也就是下一桶的起点。 */
  endMs: number
}

/** 由趋势点 `ts` 与分辨率求桶区间；`ts` 非法或分辨率未知时返回 `null`。 */
export function trendBucketBounds(
  ts: string,
  resolution: string | null | undefined,
): TrendBucketBounds | null {
  const startMs = Date.parse(ts)
  const duration = trendBucketDurationMs(resolution)
  if (!Number.isFinite(startMs) || duration == null) return null
  return { startMs, endMs: startMs + duration }
}

/**
 * 把「某个毫秒时刻」写成其 **前 1ns** 的 RFC3339 纳秒串（UTC）。
 *
 * `Date` 只有毫秒精度，故手工拼纳秒部分：
 * - 毫秒未对齐整秒（`ms > 0`）：1ns 前仍在同一秒内，纳秒 = ms×1e6 − 1；
 * - 毫秒对齐整秒（`ms === 0`）：回退一秒并取 `.999999999Z`（桶边界都是整分钟，走这条）。
 */
export function isoOneNanosecondBefore(epochMs: number): string {
  const sec = Math.floor(epochMs / 1000)
  const ms = epochMs - sec * 1000
  if (ms > 0) {
    const nanos = String(ms * 1_000_000 - 1).padStart(9, '0')
    return `${new Date(sec * 1000).toISOString().slice(0, 19)}.${nanos}Z`
  }
  return `${new Date((sec - 1) * 1000).toISOString().slice(0, 19)}.999999999Z`
}

/**
 * 趋势桶点 → 快照查询上界 `at`：`min(桶结束 − 1ns, 当前时间)`。
 *
 * 返回 `null` 表示无法换算（`ts` 非法或分辨率未知）：调用方应回退为原始 `ts`，
 * 不擅自猜测桶长（宁可维持旧行为，也不引入新的时间错位）。
 *
 * @param now 当前时间（可注入，便于测试断言「未结束的桶不得越过当前时间」）。
 */
export function trendBucketDrilldownAt(
  ts: string,
  resolution: string | null | undefined,
  now: Date | number = Date.now(),
): string | null {
  const bounds = trendBucketBounds(ts, resolution)
  if (!bounds) return null
  const nowMs = typeof now === 'number' ? now : now.getTime()
  if (!Number.isFinite(nowMs)) return null
  // 桶尚未结束：上界只能到「现在」，不能把桶内未来时刻（乃至下一桶）的样本读出来。
  if (nowMs < bounds.endMs) return new Date(nowMs).toISOString()
  return isoOneNanosecondBefore(bounds.endMs)
}
