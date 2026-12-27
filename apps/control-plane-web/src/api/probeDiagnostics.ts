import { isAxiosError } from 'axios'
import api from './client'

const PROBE_CATEGORIES = ['threads', 'player', 'logs', 'evidence'] as const
export type ProbeCategory = typeof PROBE_CATEGORIES[number]
export type Direction = 'INGRESS' | 'EGRESS'
export type ProbeQuery =
  | { category: 'threads'; mode: 'top' | 'deadlocks' }
  | { category: 'threads'; mode: 'dump'; threadId: number }
  | { category: 'player'; name: string }
  | { category: 'logs'; mode: 'search'; query: string; offset?: number }
  | { category: 'logs'; mode: 'tail' }
  | { category: 'evidence'; sinceMs: number; untilMs: number; direction?: Direction }

type Thread = { id: number; name: string; state: string; cpuTimeNanos: number | null; stack: string[] }
type Line = { lineNumber: number | null; offset: number | null; text: string }
type Packet = { capturedAtMs: number; direction: Direction; packetType: string; length: number }
export type ProbeDetails =
  | { category: 'threads'; mode: 'top' | 'dump' | 'deadlocks'; threads: Thread[] }
  | { category: 'player'; online: boolean; ping: number | null; health: number | null; foodLevel: number | null;
      xpLevel: number | null; gameMode: string; inventoryCount: number | null }
  | { category: 'logs'; lines: Line[]; nextOffset: number | null; lineNumbersExact: boolean }
  | { category: 'evidence'; records: Packet[] }

const REASONS = [
  'INSTANCE_STOPPED', 'PROBE_NOT_DEPLOYED', 'PROBE_DISCONNECTED', 'UNSUPPORTED_TOOL', 'TIMEOUT', 'UPSTREAM_ERROR', 'UNAVAILABLE',
] as const
export type ProbeProblem = typeof REASONS[number] | 'FORBIDDEN' | 'NOT_FOUND' | 'INVALID_REQUEST' | 'EMPTY'
export type ProbeReply<T> =
  | { available: true; data: T; collectedAt: number; truncated: boolean }
  | { available: false; reasonCode: ProbeProblem }

type Fields = Record<string, unknown>
function check(valid: unknown): asserts valid {
  if (!valid) throw new Error('UNAVAILABLE')
}
function fields(value: unknown): Fields {
  check(value && typeof value === 'object' && !Array.isArray(value))
  return value as Fields
}
function rows(value: unknown) {
  check(Array.isArray(value) && value.length <= 200)
  return value.map(fields)
}
function numberOrNull(value: unknown) {
  if (value == null) return null
  check(typeof value === 'number' && Number.isFinite(value))
  return value
}
function integer(value: unknown, min = 0) {
  check(typeof value === 'number' && Number.isSafeInteger(value) && value >= min)
  return value
}
function text(value: unknown) {
  check(typeof value === 'string' && !/[\r\n]/.test(value))
  return value
}

/** 只保留契约中的摘要字段；不把请求体、探针附加属性或原始异常带入组件状态。 */
function project(query: ProbeQuery, data: Fields): ProbeDetails {
  switch (query.category) {
    case 'threads': {
      const threads = rows(data.threads)
        .filter((row) => query.mode !== 'dump' || row.id === query.threadId)
        .map((row) => {
          const stack = query.mode === 'dump' ? row.stack : []
          check(Array.isArray(stack))
          return { id: integer(row.id, 1), name: text(row.name), state: text(row.state),
            cpuTimeNanos: numberOrNull(row.cpuTimeNanos), stack: stack.map(text) }
        })
      return { category: 'threads', mode: query.mode, threads }
    }
    case 'player': {
      check(typeof data.online === 'boolean')
      return { category: 'player', online: data.online, ping: numberOrNull(data.ping), health: numberOrNull(data.health),
        foodLevel: numberOrNull(data.foodLevel), xpLevel: numberOrNull(data.xpLevel), inventoryCount: numberOrNull(data.inventoryCount),
        gameMode: text(data.gameMode ?? '') }
    }
    case 'logs': {
      const lines = rows(data.lines).map((row) => ({
        lineNumber: numberOrNull(row.lineNumber), offset: numberOrNull(row.offset), text: text(row.text),
      }))
      const next = query.mode === 'search' && data.nextOffset != null ? integer(data.nextOffset) : null
      const nextOffset = query.mode === 'search' && next != null && next > (query.offset ?? 0) ? next : null
      return { category: 'logs', lines, lineNumbersExact: data.lineNumbersExact === true, nextOffset }
    }
    case 'evidence': {
      const records = rows(data.records).map((row): Packet => {
        check(row.direction === 'INGRESS' || row.direction === 'EGRESS')
        const capturedAtMs = integer(row.capturedAtMs, 1)
        check(Number.isFinite(new Date(capturedAtMs).getTime()))
        return { capturedAtMs, direction: row.direction, packetType: text(row.packetType), length: integer(row.length) }
      })
      return { category: 'evidence', records }
    }
  }
}

/** 会话内的瞬时读取不进入查询或变更缓存，目录与详情都不重试、不轮询。 */
async function read<T>(instanceId: number, signal: AbortSignal, select: (data: Fields) => T, query?: ProbeQuery): Promise<ProbeReply<T>> {
  const root = `/instances/${instanceId}/probe/diagnostics`
  const config = { signal, headers: { 'Cache-Control': 'no-store' } }
  try {
    const { category, ...body } = query ?? { category: null }
    const response = category
      ? await api.post<Fields>(`${root}/${category}`, body, config)
      : await api.get<Fields>(root, config)
    const raw = response.data
    if (raw.available !== true) {
      return { available: false, reasonCode: REASONS.find((reason) => reason === raw.reasonCode) ?? 'UNAVAILABLE' }
    }
    const data = fields(raw.data)
    const collectedAt = Date.parse(text(raw.collectedAt))
    check(Number.isFinite(collectedAt))
    return { available: true, data: select(data), collectedAt, truncated: raw.truncated === true || data.hasNextPage === true }
  } catch (error) {
    let reasonCode: ProbeProblem = 'UNAVAILABLE'
    if (isAxiosError(error)) {
      const status = error.response?.status
      if (status === 401 || status === 403) reasonCode = 'FORBIDDEN'
      else if (status === 404) reasonCode = 'NOT_FOUND'
      else if (status === 400) reasonCode = 'INVALID_REQUEST'
      else if (status === 408 || status === 504 || error.code === 'ECONNABORTED' || error.code === 'ETIMEDOUT') reasonCode = 'TIMEOUT'
    }
    return { available: false, reasonCode }
  }
}

export function readProbeDirectory(instanceId: number, signal: AbortSignal) {
  return read(instanceId, signal, ({ categories }) => {
    check(Array.isArray(categories))
    return PROBE_CATEGORIES.filter((category) => categories.includes(category))
  })
}

export function queryProbe(instanceId: number, query: ProbeQuery, signal: AbortSignal) {
  return read(instanceId, signal, (data) => project(query, data), query)
}
