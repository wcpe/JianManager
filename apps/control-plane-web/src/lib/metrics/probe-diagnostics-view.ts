import type { ProbeDetails } from '@/api/probeDiagnostics'

/** 线程详情中的单条线程（只使用 API 投影字段）。 */
export type ProbeThread = Extract<ProbeDetails, { category: 'threads' }>['threads'][number]
/** 日志详情中的单行摘要。 */
export type ProbeLogLine = Extract<ProbeDetails, { category: 'logs' }>['lines'][number]
/** 取证详情中的单条报文摘要。 */
export type ProbePacket = Extract<ProbeDetails, { category: 'evidence' }>['records'][number]

export interface ThreadSummary {
  count: number
  cpuTotalNanos: number
  /** 至少有一条线程返回了 CPU 时间；全为 null 时不应把累计值伪装成 0。 */
  cpuKnown: boolean
  /** 按数量降序、状态名升序排列的状态分布。 */
  states: Array<{ state: string; count: number }>
}

/** 线程按累计 CPU 降序排列；无 CPU 时间的线程排在最后。不修改入参。 */
export function sortThreadsByCpu(threads: ProbeThread[]): ProbeThread[] {
  return threads
    .map((thread, index) => ({ thread, index }))
    .sort((left, right) => {
      const a = left.thread.cpuTimeNanos
      const b = right.thread.cpuTimeNanos
      if (a == null && b == null) return left.index - right.index
      if (a == null) return 1
      if (b == null) return -1
      return b - a || left.index - right.index
    })
    .map(({ thread }) => thread)
}

/** 汇总有界的线程列表，供概览卡与占比条共用。 */
export function summarizeThreads(threads: ProbeThread[]): ThreadSummary {
  const stateCounts = new Map<string, number>()
  let cpuTotalNanos = 0
  let cpuKnown = false
  for (const thread of threads) {
    stateCounts.set(thread.state, (stateCounts.get(thread.state) ?? 0) + 1)
    if (thread.cpuTimeNanos != null) {
      cpuKnown = true
      cpuTotalNanos += thread.cpuTimeNanos
    }
  }
  const states = [...stateCounts.entries()]
    .map(([state, count]) => ({ state, count }))
    .sort((left, right) => right.count - left.count || left.state.localeCompare(right.state))
  return { count: threads.length, cpuTotalNanos, cpuKnown, states }
}

/** 线程相对返回集合的 CPU 占比；无 CPU 时间或总耗时为 0 时返回 null。 */
export function cpuSharePercent(cpuTimeNanos: number | null, totalNanos: number): number | null {
  if (cpuTimeNanos == null || !Number.isFinite(cpuTimeNanos) || totalNanos <= 0) return null
  return (Math.max(0, cpuTimeNanos) / totalNanos) * 100
}

/** 将纳秒耗时格式化为毫秒（保留两位小数）。 */
export function formatCpuMillis(nanos: number): string {
  return `${(Math.max(0, nanos) / 1e6).toFixed(2)} ms`
}

/** 百分比文案最多保留一位小数，整数不补 `.0`。 */
export function formatPercent(value: number): string {
  const safe = Number.isFinite(value) ? Math.max(0, Math.min(100, value)) : 0
  return `${Number(safe.toFixed(1))}%`
}

function clampPercent(value: number): number {
  if (!Number.isFinite(value)) return 0
  return Math.max(0, Math.min(100, value))
}

export interface PacketBucket {
  packetType: string
  count: number
  bytes: number
  /** 按字节数占全部报文的比例；全部为 0 字节时为 0。 */
  share: number
}

export interface EvidenceSummary {
  recordCount: number
  ingressCount: number
  egressCount: number
  totalBytes: number
  /** 按字节数降序、条数降序、类型名升序聚合的报文类型分布。 */
  packets: PacketBucket[]
}

/** 汇总网络取证的有界报文列表。 */
export function summarizeEvidence(records: ProbePacket[]): EvidenceSummary {
  let ingressCount = 0
  let egressCount = 0
  let totalBytes = 0
  const buckets = new Map<string, { count: number; bytes: number }>()
  for (const record of records) {
    if (record.direction === 'INGRESS') ingressCount += 1
    else egressCount += 1
    totalBytes += record.length
    const current = buckets.get(record.packetType) ?? { count: 0, bytes: 0 }
    current.count += 1
    current.bytes += record.length
    buckets.set(record.packetType, current)
  }
  const packets = [...buckets.entries()]
    .map(([packetType, value]) => ({
      packetType,
      count: value.count,
      bytes: value.bytes,
      share: totalBytes > 0 ? clampPercent((value.bytes / totalBytes) * 100) : 0,
    }))
    .sort((left, right) =>
      right.bytes - left.bytes ||
      right.count - left.count ||
      left.packetType.localeCompare(right.packetType),
    )
  return { recordCount: records.length, ingressCount, egressCount, totalBytes, packets }
}

export interface HighlightSegment {
  text: string
  match: boolean
}

/** 将文本按关键词切成安全片段，供 React 直接渲染 `<mark>`，不拼 HTML。 */
export function splitHighlight(text: string, query: string): HighlightSegment[] {
  const needle = query.trim()
  if (!text) return []
  if (!needle) return [{ text, match: false }]
  const lowerText = text.toLowerCase()
  const lowerNeedle = needle.toLowerCase()
  const segments: HighlightSegment[] = []
  let cursor = 0
  while (cursor < text.length) {
    const index = lowerText.indexOf(lowerNeedle, cursor)
    if (index < 0) break
    if (index > cursor) segments.push({ text: text.slice(cursor, index), match: false })
    segments.push({ text: text.slice(index, index + needle.length), match: true })
    cursor = index + needle.length
  }
  if (cursor < text.length) segments.push({ text: text.slice(cursor), match: false })
  return segments.length > 0 ? segments : [{ text, match: false }]
}
