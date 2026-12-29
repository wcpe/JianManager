/** 
 * 实例实时指标的契约。
 *
 * 归包理由：监控段的直探卡、健康条与来源标注都要读它，应用侧 API 层改从包 import，
 * 避免两处各写一份。
 */

/** 探针用负值表示没有对应的 TPS / MSPT。真实的零值仍是有效读数。 */
export function tickValue(value: number | null | undefined): number | null {
  return value != null && Number.isFinite(value) && value >= 0 ? value : null
}

/** 探针在线不代表两个指标都可采集。卡片着色和关注事项使用同一组有效值及阈值。 */
export function readTickMetrics(metrics?: { probeAvailable: boolean; tps: number; msptMillis?: number }) {
  const tps = metrics?.probeAvailable ? tickValue(metrics.tps) : null
  const msptMillis = metrics?.probeAvailable ? tickValue(metrics.msptMillis) : null
  return {
    tps,
    msptMillis,
    tpsLow: tps !== null && tps < 18,
    msptHigh: msptMillis !== null && msptMillis > 50,
  }
}

/** 旧面板未提供可用位时仍显示原有读数。新面板可区分缺测与真实零值。 */
export function readInstanceCpu(metrics?: { cpuAvailable?: boolean; cpuPercent?: number }): number | undefined {
  const value = metrics?.cpuPercent
  return metrics?.cpuAvailable !== false && value != null && Number.isFinite(value) && value >= 0 && value <= 100
    ? value : undefined
}

/** 单个世界的实时统计。 */
export interface WorldMetric {
  name: string
  loadedChunks: number
  entities: number
  tileEntities: number
}

/** 区域与按世界汇总的共同读数；缺测不等同于真实的零。 */
export interface ObservedRegionStats {
  worldName: string
  playerCount: number | null
  entityCount: number | null
  chunkCount: number | null
  sampleCount: number | null
  tpsAvg: number | null
  tpsP95: number | null
  tpsP99: number | null
  msptAvg: number | null
  msptP95: number | null
  msptP99: number | null
}

/** 区域与代次是十进制长整数，必须保留字符串，不能转成 JS 数值。 */
export interface ObservedRegionMetric extends ObservedRegionStats {
  foliaRegionId: string
  regionSequence: string
  observed: true
  lastSeenMs: number | null
}

/** 只汇总该世界内被实际观测到的区域。 */
export interface ObservedRegionWorldMetric extends ObservedRegionStats {
  activeRegions: number | null
}

/** 仅指标面板按需获取；普通响应和旧版控制面可能没有这些字段。 */
export interface ObservedRegionSnapshot {
  observedRegions?: ObservedRegionMetric[]
  observedRegionWorlds?: ObservedRegionWorldMetric[]
  observedRegionsAvailable?: boolean
  observedRegionsFreshness?: 'fresh' | 'stale' | 'unavailable' | 'not_folia'
  observedRegionsTruncated?: boolean
  observedRegionsCollectedAtMs?: number | null
}

/** 实例实时指标一拍。 */
export interface InstanceMetricsData extends ObservedRegionSnapshot {
  tps: number
  onlinePlayers: number
  memoryMb: number
  msptMillis: number
  threads: number
  cpuAvailable?: boolean
  cpuPercent: number
  heapMaxMb: number
  uptimeSeconds: number
  worlds: WorldMetric[] | null
  probeAvailable: boolean
  // === MC 直探（SLP / Query）补充字段与显式可用性位 ===
  // 采集优先级链 `探针 → SLP → Query → 不可用`：`*Available=false` 即「不可用」，
  // 前端据此渲染「不可用」而非 `0` / `-1` / `--` 伪值（消除「0 人在线」回归）。
  playersAvailable: boolean
  motd: string
  motdAvailable: boolean
  version: string
  versionAvailable: boolean
  /** 
   * 服务端图标（`data:image/png;base64,...`，可达 ~50KB）。**预留字段**：后端 SLP → Worker →
   * `MetricsData.favicon` 已端到端回传，前端当前仅声明未渲染；若要展示应在实例详情页 MOTD
   * 卡片按需渲染，避免把大 base64 注入卡片列表（审计项 7）。
   */
  favicon: string
  maxPlayers: number
  maxPlayersAvailable: boolean
  playerNames: string[] | null
  playerNamesAvailable: boolean
  /** true=名单取自 SLP sample（弱信息，可能不完整，非实名）。 */
  playerNamesPartial: boolean
  plugins: string[] | null
  pluginsAvailable: boolean
  map: string
  mapAvailable: boolean
  slpAvailable: boolean
  queryAvailable: boolean
  /** 本拍命中来源位：1=探针 2=SLP 4=Query（与后端 `metrics.SourceMask` 对齐）。 */
  sourceMask: number
}
