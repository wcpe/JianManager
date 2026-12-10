/** 
 * 监控页指标定义表 + 序列装配纯逻辑。把「哪张图画哪些 metricKey、用什么单位/格式」
 * 收敛成与 React 无关的数据，便于 vitest 单测，也让平台/节点/实例三 target 共用同一骨架。
 *
 * 消费既有节点/实例指标及节点级共享 Bot Worker 指标（见 internal/controlplane/model/metric.go）。
 * 数据里没有的维度（如 load5/load15、磁盘读写速率、进程 TOP10）一律不画、不留占位（按决定）。
 */

/** 一条原始序列（来自 /metrics/series 或 overview.trends）。 */
export interface RawSeries {
  metricKey: string
  world?: string
  points: { ts: string; value: number | null }[]
}

/** 图表里的一条曲线。 */
export interface PlotSeries {
  key: string
  name: string
  /** 线色，默认按序取 --chart-1..5（与 TimeSeriesChart 一致）。 */
  color?: string
  /** 该序列的数值格式（对比图据此选 Y 轴/hover 格式器；缺省由调用方统一格式化）。 */
  format?: ValueFormat
  /** 指标含义简述（FR-587）：hover/钉住面板里以信息图标+说明呈现，走 i18n 文案。 */
  description?: string
  points: { ts: string; value: number | null }[]
}

/** 数值格式化器标识：渲染层据此取对应函数（保持本模块纯数据可测）。 */
export type ValueFormat = 'pct' | 'bytes' | 'bytesPerSec' | 'load' | 'count' | 'tps' | 'ms' | 'rate'

/** 一张监控图的定义。 */
export interface MetricChartDef {
  /** 稳定 id（也用作 i18n key 后缀与 React key）。 */
  id: string
  /** 标题 i18n key。 */
  titleKey: string
  /** 数值格式标识。 */
  format: ValueFormat
  /** Y 轴范围；占比类传 [0,100] 更直观，其余自适应。 */
  yDomain?: [number, number]
  /** 
   * 该图的序列来源。每项 = 一条曲线的 metricKey + 名称 i18n key。
   * 占比派生（mem%/disk%）通过 derive 字段表达，渲染层据此用 used/total 两条原始序列算百分比。
   */
  sources: { metricKey: string; nameKey: string }[]
  /** 派生占比：用 numerator/denominator 两个 metricKey 逐点算 numerator/denominator*100。 */
  derive?: { kind: 'ratioPct'; numerator: string; denominator: string; nameKey: string }
}

/** 字节 → G/M/K（与 OverviewPage/MetricsSegment 现有口径一致）。 */
export function formatBytes(b: number): string {
  if (!Number.isFinite(b) || b <= 0) return '0'
  if (b >= 1e9) return `${(b / 1024 / 1024 / 1024).toFixed(1)}G`
  if (b >= 1e6) return `${(b / 1024 / 1024).toFixed(0)}M`
  return `${(b / 1024).toFixed(0)}K`
}

/** 据格式标识取数值格式化函数。 */
export function formatterFor(fmt: ValueFormat): (v: number) => string {
  switch (fmt) {
    case 'pct':
      return (v) => `${v.toFixed(0)}%`
    case 'bytes':
      return formatBytes
    case 'bytesPerSec':
      return (v) => `${formatBytes(v)}/s`
    case 'load':
      return (v) => v.toFixed(2)
    case 'ms':
      return (v) => `${v.toFixed(1)}ms`
    case 'tps':
      return (v) => v.toFixed(1)
    case 'rate':
      // 速率：每秒事件数。小值保留两位（桥正常时拒绝率往往是 0.x 量级），
      // 大值才取整——否则「0/s」会把“每秒丢 0.4 条”这种真信号抹平。
      return (v) => (v !== 0 && Math.abs(v) < 10 ? `${v.toFixed(2)}/s` : `${v.toFixed(0)}/s`)
    case 'count':
    default:
      return (v) => v.toFixed(0)
  }
}

/** 
 * 混合量纲的紧凑数值缩写（多指标对比）：叠加序列单位不同（TPS vs 字节 vs %）时
 * Y 轴无法用单一单位格式器，退而用十进制 SI 缩写压短大数（≥1e9→G、≥1e6→M、≥1e3→K，
 * 保留 1 位小数、整数位省略 .0），避免字节量级原始数字在窄 Y 轴里被截断。
 */
export function compactFormatter(v: number): string {
  if (!Number.isFinite(v)) return '0'
  const trim1 = (n: number) => {
    const s = n.toFixed(1)
    return s.endsWith('.0') ? s.slice(0, -2) : s
  }
  const abs = Math.abs(v)
  if (abs >= 1e9) return `${trim1(v / 1e9)}G`
  if (abs >= 1e6) return `${trim1(v / 1e6)}M`
  if (abs >= 1e3) return `${trim1(v / 1e3)}K`
  return trim1(v)
}

/** 
 * 平台/节点监控指标定义（design §4.2）。
 * 受限于现有指标：负载只有 1 分钟（node_load），磁盘/网络 IO 用现有占用/速率指标，
 * 「资源使用率」= CPU% + 内存% + 磁盘%（占比同图对比）。
 */
export const NODE_CHART_DEFS: MetricChartDef[] = [
  {
    id: 'resource',
    titleKey: 'monitor.chart.resource',
    format: 'pct',
    yDomain: [0, 100],
    sources: [{ metricKey: 'node_cpu_pct', nameKey: 'monitor.metric.cpu' }],
    // 内存/磁盘占比由 used/total 派生（见 buildNodeChartSeries）。
  },
  {
    id: 'load',
    titleKey: 'monitor.chart.load',
    format: 'load',
    sources: [{ metricKey: 'node_load', nameKey: 'monitor.metric.load1' }],
  },
  {
    id: 'cpu',
    titleKey: 'monitor.chart.cpu',
    format: 'pct',
    yDomain: [0, 100],
    sources: [{ metricKey: 'node_cpu_pct', nameKey: 'monitor.metric.cpu' }],
  },
  {
    id: 'memory',
    titleKey: 'monitor.chart.memory',
    format: 'bytes',
    sources: [
      { metricKey: 'node_mem_used', nameKey: 'monitor.metric.memUsed' },
      { metricKey: 'node_mem_total', nameKey: 'monitor.metric.memTotal' },
    ],
  },
  {
    id: 'disk',
    titleKey: 'monitor.chart.disk',
    format: 'bytes',
    sources: [
      { metricKey: 'node_disk_used', nameKey: 'monitor.metric.diskUsed' },
      { metricKey: 'node_disk_total', nameKey: 'monitor.metric.diskTotal' },
    ],
  },
  {
    id: 'network',
    titleKey: 'monitor.chart.network',
    format: 'bytesPerSec',
    sources: [
      { metricKey: 'node_net_rx_rate', nameKey: 'monitor.metric.netRx' },
      { metricKey: 'node_net_tx_rate', nameKey: 'monitor.metric.netTx' },
    ],
  },
  {
    id: 'bot-runtime-memory',
    titleKey: 'monitor.chart.botRuntimeMemory',
    format: 'bytes',
    sources: [
      { metricKey: 'bot_worker_rss_bytes', nameKey: 'monitor.metric.botWorkerRss' },
      { metricKey: 'worker_process_rss_bytes', nameKey: 'monitor.metric.workerProcessRss' },
    ],
  },
  {
    id: 'bot-runtime-cpu',
    titleKey: 'monitor.chart.botRuntimeCpu',
    format: 'pct',
    yDomain: [0, 100],
    sources: [
      { metricKey: 'bot_worker_cpu_pct', nameKey: 'monitor.metric.botWorkerCpu' },
      { metricKey: 'worker_process_cpu_pct', nameKey: 'monitor.metric.workerProcessCpu' },
    ],
  },
  {
    id: 'bot-runtime-bots',
    titleKey: 'monitor.chart.botRuntimeBots',
    format: 'count',
    sources: [
      { metricKey: 'bot_active_count', nameKey: 'monitor.metric.botActive' },
      { metricKey: 'bot_connecting_count', nameKey: 'monitor.metric.botConnecting' },
      { metricKey: 'bot_capacity_max', nameKey: 'monitor.metric.botCapacity' },
    ],
  },
  {
    id: 'bot-runtime-event-loop',
    titleKey: 'monitor.chart.botRuntimeEventLoop',
    format: 'ms',
    sources: [{ metricKey: 'bot_event_loop_p95_ms', nameKey: 'monitor.metric.botEventLoopP95' }],
  },
]

/** 
 * 平台（集群聚合）监控的指标定义。受限于 /metrics/overview 仅聚合 4 条跨节点曲线
 * （node_cpu_pct 均值 / node_load 均值 / node_mem_used 合计 / inst_players_online 合计），
 * 平台视图只画这 4 张图——没有的维度（内存占比/磁盘/网络 IO）不画、不留占位。
 * 这是「同一骨架、三 target 可切」中平台 target 的 def 子集，与节点/实例共用 MonitorSkeleton。
 */
export const PLATFORM_CHART_DEFS: MetricChartDef[] = [
  {
    id: 'cpu',
    titleKey: 'monitor.chart.cpu',
    format: 'pct',
    yDomain: [0, 100],
    sources: [{ metricKey: 'node_cpu_pct', nameKey: 'monitor.metric.cpu' }],
  },
  {
    id: 'load',
    titleKey: 'monitor.chart.load',
    format: 'load',
    sources: [{ metricKey: 'node_load', nameKey: 'monitor.metric.load1' }],
  },
  {
    id: 'memory',
    titleKey: 'monitor.chart.memory',
    format: 'bytes',
    sources: [{ metricKey: 'node_mem_used', nameKey: 'monitor.metric.memUsed' }],
  },
  {
    id: 'players',
    titleKey: 'monitor.chart.players',
    format: 'count',
    sources: [{ metricKey: 'inst_players_online', nameKey: 'monitor.metric.players' }],
  },
]

/** 实例监控的指标定义（TPS/MSPT/堆/线程/玩家/区块——均现有指标）。 */
export const INSTANCE_CHART_DEFS: MetricChartDef[] = [
  { id: 'tps', titleKey: 'monitor.chart.tps', format: 'tps', sources: [{ metricKey: 'inst_tps', nameKey: 'monitor.metric.tps' }] },
  { id: 'mspt', titleKey: 'monitor.chart.mspt', format: 'ms', sources: [{ metricKey: 'inst_mspt', nameKey: 'monitor.metric.mspt' }] },
  {
    id: 'heap',
    titleKey: 'monitor.chart.heap',
    format: 'bytes',
    sources: [
      { metricKey: 'inst_heap_used', nameKey: 'monitor.metric.heapUsed' },
      { metricKey: 'inst_heap_max', nameKey: 'monitor.metric.heapMax' },
    ],
  },
  { id: 'threads', titleKey: 'monitor.chart.threads', format: 'count', sources: [{ metricKey: 'inst_threads', nameKey: 'monitor.metric.threads' }] },
  { id: 'players', titleKey: 'monitor.chart.players', format: 'count', sources: [{ metricKey: 'inst_players_online', nameKey: 'monitor.metric.players' }] },
  // 区块为分世界序列（world!=''），由渲染层按 world 拆线（buildWorldSeries）。
  { id: 'chunks', titleKey: 'monitor.chart.chunks', format: 'count', sources: [{ metricKey: 'world_loaded_chunks', nameKey: 'monitor.metric.chunks' }] },
  // ── 业务桥（ServerProbe ↔ JM）中转链路 ────────────────────
  //
  // 为何与 TPS/内存并列放在实例页：上面那些回答「服务器怎么样」，
  // 这三张回答「**事件发得出去吗**」。两者会各自出问题——TPS 正常但桥堵了，
  // 业务事件就积压/丢失，而实例页看起来一切健康。
  //
  // 数据缺失时曲线自然断线（老探针不上报），不做零值填充：
  // 零值会被读成「队列空、零丢失」，而那恰恰是要区分开的情况。
  {
    id: 'bridge-queue',
    titleKey: 'monitor.chart.bridgeQueue',
    format: 'count',
    sources: [
      { metricKey: 'bridge_reliable_queue', nameKey: 'monitor.metric.bridgeReliableQueue' },
      { metricKey: 'bridge_best_effort_queue', nameKey: 'monitor.metric.bridgeBestEffortQueue' },
    ],
  },
  {
    id: 'bridge-rejected',
    titleKey: 'monitor.chart.bridgeRejected',
    format: 'rate',
    sources: [{ metricKey: 'bridge_rejected_rate', nameKey: 'monitor.metric.bridgeRejectedRate' }],
  },
  {
    id: 'bridge-health',
    titleKey: 'monitor.chart.bridgeHealth',
    format: 'rate',
    sources: [{ metricKey: 'bridge_write_failures', nameKey: 'monitor.metric.bridgeWriteFailures' }],
  },
]

/** 逐点把两条序列做 numerator/denominator*100（缺测或分母≤0 处为 null）。按时间戳对齐。 */
export function ratioPctSeries(
  numerator: { ts: string; value: number | null }[],
  denominator: { ts: string; value: number | null }[],
): { ts: string; value: number | null }[] {
  const denByTs = new Map<string, number | null>()
  for (const p of denominator) denByTs.set(p.ts, p.value)
  return numerator.map((p) => {
    const d = denByTs.get(p.ts)
    if (p.value == null || d == null || d <= 0) return { ts: p.ts, value: null }
    return { ts: p.ts, value: (p.value / d) * 100 }
  })
}

/** 实际时间优先；非日期测试/遗留键仍有确定的字典序。 */
function compareTimestamp(a: string, b: string): number {
  const delta = Date.parse(a) - Date.parse(b)
  return Number.isFinite(delta) && delta !== 0 ? delta : a.localeCompare(b)
}

/** 新时点优先，同刻按数值降序打破平局；缺测排在真实值后。 */
function comparePoint(a: RawSeries['points'][number], b: RawSeries['points'][number]): number {
  const time = compareTimestamp(b.ts, a.ts)
  if (time !== 0) return time
  const av = a.value != null && Number.isFinite(a.value) ? a.value : -Infinity
  const bv = b.value != null && Number.isFinite(b.value) ? b.value : -Infinity
  return av === bv ? 0 : av > bv ? -1 : 1
}

/**
 * 合并同 metricKey/world 的全部序列，保留时间并集。
 * 迁移时优先选择最新有效时刻更近的原始序列（尾部 null 不代表活跃）。
 * 活跃时刻相同则按完整点时间/数值确定性排序，不依赖后端枚举顺序或点的顺序。
 */
function pointsOf(raw: RawSeries[], metricKey: string, world = ''): { ts: string; value: number | null }[] {
  const ranked = raw
    .filter((s) => s.metricKey === metricKey && (s.world ?? '') === world)
    .map((s) => {
      const points = [...s.points].sort(comparePoint)
      const latest = points.find((p) => p.value != null && Number.isFinite(p.value))
      return { points, latest }
    })
    .sort((a, b) => {
      if (a.latest && b.latest) {
        const time = compareTimestamp(b.latest.ts, a.latest.ts)
        if (time !== 0) return time
      } else if (a.latest || b.latest) {
        return a.latest ? -1 : 1
      }
      for (let i = 0; i < Math.min(a.points.length, b.points.length); i++) {
        const order = comparePoint(a.points[i]!, b.points[i]!)
        if (order !== 0) return order
      }
      return b.points.length - a.points.length
    })
  const byTs = new Map<string, number | null>()
  for (const s of ranked) {
    for (const p of s.points) {
      const seen = byTs.get(p.ts)
      // 高优先级序列的真实值不可被旧值覆盖；缺测允许由其它序列补齐。
      if (seen !== undefined && !(seen === null && p.value != null)) continue
      byTs.set(p.ts, p.value)
    }
  }
  return [...byTs.entries()].map(([ts, value]) => ({ ts, value })).sort((a, b) => compareTimestamp(a.ts, b.ts))
}

/** 每个时刻独立选择可计算占比，否则使用落库百分比；不反推 total。 */
function resourcePctSeries(raw: RawSeries[], resource: 'mem' | 'disk'): RawSeries['points'] {
  const used = pointsOf(raw, `node_${resource}_used`)
  const total = pointsOf(raw, `node_${resource}_total`)
  const fallback = pointsOf(raw, `node_${resource}_pct`)
  const ratios = new Map(ratioPctSeries(used, total).map((p) => [p.ts, p.value]))
  const percentages = new Map(fallback.map((p) => [p.ts, p.value]))
  const times = new Set([...used, ...total, ...fallback].map((p) => p.ts))
  return [...times].sort(compareTimestamp).map((ts) => ({
    ts,
    value: ratios.get(ts) ?? percentages.get(ts) ?? null,
  }))
}

/** 
 * 装配一张图的曲线集合。
 * - 「资源使用率」图特判：CPU% + 内存%（mem_used/mem_total）+ 磁盘%（disk_used/disk_total）三线对比。
 * - 区块图特判：按 world 拆成多条线；worldFilter 非空时只画该世界（下钻到世界）。
 * - 其余按 def.sources 直接取序列。
 * nameOf 为 i18n 翻译函数（注入以保持本模块纯逻辑、不依赖 i18next）。
 */
export function buildChartSeries(
  def: MetricChartDef,
  raw: RawSeries[],
  nameOf: (key: string) => string,
  worldFilter?: string,
): PlotSeries[] {
  if (def.id === 'resource') {
    const out: PlotSeries[] = []
    const cpu = pointsOf(raw, 'node_cpu_pct')
    if (cpu.length) out.push({ key: 'node_cpu_pct', name: nameOf('monitor.metric.cpu'), points: cpu })
    const memPts = resourcePctSeries(raw, 'mem')
    if (memPts.some((p) => p.value != null)) out.push({ key: 'mem_pct', name: nameOf('monitor.metric.mem'), points: memPts })
    const diskPts = resourcePctSeries(raw, 'disk')
    if (diskPts.some((p) => p.value != null)) out.push({ key: 'disk_pct', name: nameOf('monitor.metric.disk'), points: diskPts })
    return out
  }

  if (def.id === 'chunks') {
    // 分世界：同一 metricKey 下每个 world 一条线；下钻聚焦时只保留该世界。
    // 每个世界只出一条线：实例迁移后同一 world 会有旧/新节点两条序列，直接 map 会产出
    // 重复 key（React 重复 key + 后一条覆盖前一条）。这里按 world 合并时间线。
    const worlds = [...new Set(
      raw
        .filter((x) => x.metricKey === 'world_loaded_chunks' && (x.world ?? '') !== '')
        .filter((x) => !worldFilter || x.world === worldFilter)
        .map((s) => s.world as string),
    )]
    return worlds
      .map((world) => ({ key: world, name: world, points: pointsOf(raw, 'world_loaded_chunks', world) }))
      .filter((s) => s.points.length > 0)
  }

  return def.sources
    .map((src) => ({ key: src.metricKey, name: nameOf(src.nameKey), points: pointsOf(raw, src.metricKey) }))
    .filter((s) => s.points.length > 0)
}

// =====时序剖析增强：指标目录 + 关键指标概览 + 多指标对比 =====

/** 一个可选/可对比的指标项（名称 + 单位格式）。概览/对比据此枚举与取值。 */
export interface MetricCatalogItem {
  metricKey: string
  nameKey: string
  format: ValueFormat
}

/** 
 * 各 target 的指标目录（仅列「单序列、可直接取当前值」的指标——派生占比/分世界不入目录，
 * 它们在主图网格里已有专门处理）。用于「关键指标概览」与「多指标对比」枚举可选项。
 * 严格对齐既有指标键（model/metric.go），不新增后端字段。
 */
export const NODE_METRIC_CATALOG: MetricCatalogItem[] = [
  { metricKey: 'node_cpu_pct', nameKey: 'monitor.metric.cpu', format: 'pct' },
  { metricKey: 'node_load', nameKey: 'monitor.metric.load1', format: 'load' },
  { metricKey: 'node_mem_used', nameKey: 'monitor.metric.memUsed', format: 'bytes' },
  { metricKey: 'node_disk_used', nameKey: 'monitor.metric.diskUsed', format: 'bytes' },
  { metricKey: 'node_net_rx_rate', nameKey: 'monitor.metric.netRx', format: 'bytesPerSec' },
  { metricKey: 'node_net_tx_rate', nameKey: 'monitor.metric.netTx', format: 'bytesPerSec' },
  { metricKey: 'bot_worker_rss_bytes', nameKey: 'monitor.metric.botWorkerRss', format: 'bytes' },
  { metricKey: 'worker_process_rss_bytes', nameKey: 'monitor.metric.workerProcessRss', format: 'bytes' },
  { metricKey: 'bot_worker_cpu_pct', nameKey: 'monitor.metric.botWorkerCpu', format: 'pct' },
  { metricKey: 'worker_process_cpu_pct', nameKey: 'monitor.metric.workerProcessCpu', format: 'pct' },
  { metricKey: 'bot_active_count', nameKey: 'monitor.metric.botActive', format: 'count' },
  { metricKey: 'bot_connecting_count', nameKey: 'monitor.metric.botConnecting', format: 'count' },
  { metricKey: 'bot_capacity_max', nameKey: 'monitor.metric.botCapacity', format: 'count' },
  { metricKey: 'bot_event_loop_p95_ms', nameKey: 'monitor.metric.botEventLoopP95', format: 'ms' },
]

export const INSTANCE_METRIC_CATALOG: MetricCatalogItem[] = [
  { metricKey: 'inst_tps', nameKey: 'monitor.metric.tps', format: 'tps' },
  { metricKey: 'inst_mspt', nameKey: 'monitor.metric.mspt', format: 'ms' },
  { metricKey: 'inst_players_online', nameKey: 'monitor.metric.players', format: 'count' },
  { metricKey: 'inst_heap_used', nameKey: 'monitor.metric.heapUsed', format: 'bytes' },
  { metricKey: 'inst_threads', nameKey: 'monitor.metric.threads', format: 'count' },
  { metricKey: 'inst_cpu_pct', nameKey: 'monitor.metric.cpu', format: 'pct' },
]

/** 平台聚合可得的指标（/metrics/overview 仅这 4 条跨节点曲线）。 */
export const PLATFORM_METRIC_CATALOG: MetricCatalogItem[] = [
  { metricKey: 'node_cpu_pct', nameKey: 'monitor.metric.cpu', format: 'pct' },
  { metricKey: 'node_load', nameKey: 'monitor.metric.load1', format: 'load' },
  { metricKey: 'node_mem_used', nameKey: 'monitor.metric.memUsed', format: 'bytes' },
  { metricKey: 'inst_players_online', nameKey: 'monitor.metric.players', format: 'count' },
]

/** 据 target 类型取指标目录。 */
export function catalogFor(kind: 'platform' | 'node' | 'instance'): MetricCatalogItem[] {
  if (kind === 'node') return NODE_METRIC_CATALOG
  if (kind === 'instance') return INSTANCE_METRIC_CATALOG
  return PLATFORM_METRIC_CATALOG
}

/** 取一条序列在 world='' 上的最后一个非空值（关键指标「当前值」）。无则 null。 */
export function latestValue(raw: RawSeries[], metricKey: string): number | null {
  const pts = pointsOf(raw, metricKey)
  for (let i = pts.length - 1; i >= 0; i--) {
    // i 恒在 [0, length-1]，元素必存在；判 undefined 仅为类型收窄
    const pt = pts[i]
    if (pt === undefined) continue
    const v = pt.value
    if (v != null && Number.isFinite(v)) return v
  }
  return null
}

/** 一个关键指标概览格：当前值 + 缩略趋势点。 */
export interface MetricSnapshot {
  metricKey: string
  nameKey: string
  format: ValueFormat
  current: number | null
  points: { ts: string; value: number | null }[]
}

/** 据目录与原始序列装配关键指标概览（当前值 + sparkline 点）。「关键指标概览」。 */
export function buildSnapshots(catalog: MetricCatalogItem[], raw: RawSeries[]): MetricSnapshot[] {
  return catalog.map((item) => ({
    metricKey: item.metricKey,
    nameKey: item.nameKey,
    format: item.format,
    current: latestValue(raw, item.metricKey),
    points: pointsOf(raw, item.metricKey),
  }))
}

/** 
 * 装配「多指标对比」叠加曲线：按 selected 的 metricKey 顺序各取一条序列叠加到同一图。
 * 跨指标量纲不同（如 TPS vs 字节），故对比图统一不约束 Y 轴（auto），按各自原值绘制——
 * 形状/趋势对比为主，绝对值看 hover。无匹配序列的 key 跳过。
 * 每条曲线带出目录里的 format，供渲染层选 Y 轴/hover 格式器（同量纲用单位格式、混合退紧凑缩写）。
 */
export function buildCompareSeries(
  selected: string[],
  catalog: MetricCatalogItem[],
  raw: RawSeries[],
  nameOf: (key: string) => string,
): PlotSeries[] {
  const byKey = new Map(catalog.map((c) => [c.metricKey, c]))
  return selected
    .map((key) => {
      const item = byKey.get(key)
      const points = pointsOf(raw, key)
      return { key, name: item ? nameOf(item.nameKey) : key, format: item?.format, points }
    })
    .filter((s) => s.points.length > 0)
}
