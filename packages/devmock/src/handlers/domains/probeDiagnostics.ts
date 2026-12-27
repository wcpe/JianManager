import { HttpResponse, type HttpResponseResolver } from 'msw'
import { requireAuth } from '@jianmanager/devmock/auth-middleware'
import { capabilityProfileFor } from '@jianmanager/devmock/capability-profile'
import { db } from '@jianmanager/devmock/db'
import { domainRoute } from '@jianmanager/devmock/inject'
import type { MockInstance } from './instance'
import { sessionPermissions } from './rbac'

const ROOT = '/instances/:id/probe/diagnostics'
const CATEGORIES = ['threads', 'player', 'logs', 'evidence'] as const
type Category = typeof CATEGORIES[number]
const headers = { 'Cache-Control': 'no-store' }
const invalid = () => HttpResponse.json({ error: 'INVALID_REQUEST' }, { status: 400, headers })
const forbidden = () => HttpResponse.json({ error: 'FORBIDDEN' }, { status: 403, headers })
function reply(data: unknown, truncated = false, reasonCode = '') {
  return HttpResponse.json({ available: !reasonCode, reasonCode, data, collectedAt: new Date().toISOString(), truncated }, { headers })
}

const threads = [
  { id: 41, name: 'Server thread', state: 'RUNNABLE', cpuTimeNanos: 1840000000, stack: ['ServerLoop.tick', 'ServerLoop.run'] },
  { id: 52, name: 'Worker pool', state: 'WAITING', cpuTimeNanos: 34000000, stack: ['WorkerPool.await'] },
]
const lines = [
  { lineNumber: 1, offset: 0, text: 'WARN · Tick delay' },
  { lineNumber: 2, offset: 64, text: '[REDACTED]' },
  { lineNumber: 3, offset: 120, text: 'WARN · Task delay' },
]

function integer(value: unknown, min = 1): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= min
}
function term(value: unknown, max: number): value is string {
  return typeof value === 'string' && !!value.trim() && Array.from(value).length <= max
}

/** 只使用合成读数。输入只用于校验和筛选，不写回集合，也不拼入摘要。 */
function detail(category: Category, body: Record<string, unknown>) {
  const only = (...keys: string[]) => Object.keys(body).every((key) => keys.includes(key))
  const { mode, threadId, limit = 50, offset = 0, query, direction, sinceMs, untilMs } = body
  if (!integer(limit) || limit > 200) return invalid()
  switch (category) {
    case 'threads': {
      if (!only('mode', 'limit', 'threadId') || (mode !== 'top' && mode !== 'dump' && mode !== 'deadlocks')) return invalid()
      if (threadId !== undefined && (mode !== 'dump' || !integer(threadId))) return invalid()
      const rows = mode === 'deadlocks' ? [] : threads.filter((row) => threadId === undefined || row.id === threadId)
      return reply({ threads: rows.slice(0, limit).map((row) => mode === 'dump' ? row : { ...row, stack: [] }) }, rows.length > limit)
    }
    case 'player': {
      if (!only('name') || !term(body.name, 64)) return invalid()
      const online = body.name.trim() !== 'offline'
      return reply(online
        ? { online, ping: 36, health: 18, foodLevel: 20, xpLevel: 12, gameMode: 'SURVIVAL', inventoryCount: 6 }
        : { online, ping: null, health: null, foodLevel: null, xpLevel: null, gameMode: '', inventoryCount: null })
    }
    case 'logs': {
      if (mode === 'tail' && only('mode', 'limit')) {
        const page = lines.slice(-limit).map(({ lineNumber, text }) => ({ lineNumber, offset: null, text }))
        const truncated = lines.length > limit || page.some((line) => line.text === '[REDACTED]')
        return reply({ lines: page, nextOffset: null, lineNumbersExact: false }, truncated)
      }
      if (mode !== 'search' || !only('mode', 'limit', 'query', 'offset') || !term(query, 256) || !integer(offset, 0)) return invalid()
      const matches = lines.filter((line) => line.offset >= offset && line.text.toLowerCase().includes(query.trim().toLowerCase()))
      const page = matches.slice(0, limit).map(({ offset, text }) => ({ lineNumber: null, offset, text }))
      // 脱敏和分页都可能导致截断，但只有字节游标前进才能继续翻页。
      const candidate = matches[limit]?.offset
      const nextOffset = candidate != null && candidate > offset ? candidate : null
      const truncated = matches.length > limit || page.some((line) => line.text === '[REDACTED]')
      return reply({ lines: page, nextOffset, lineNumbersExact: false }, truncated)
    }
    case 'evidence': {
      if (!only('sinceMs', 'untilMs', 'direction', 'limit') || !integer(sinceMs) || !integer(untilMs) ||
        untilMs <= sinceMs || untilMs - sinceMs > 3600000 ||
        (direction !== undefined && direction !== 'INGRESS' && direction !== 'EGRESS')) return invalid()
      const now = Date.now()
      const records = [
        { capturedAtMs: now - 5000, direction: 'INGRESS', packetType: 'KEEP_ALIVE', length: 32 },
        { capturedAtMs: now - 8000, direction: 'EGRESS', packetType: 'PING', length: 8 },
      ].filter((item) => (!direction || item.direction === direction) && item.capturedAtMs >= sinceMs && item.capturedAtMs <= untilMs)
      return reply({ records: records.slice(0, limit), hasNextPage: records.length > limit }, records.length > limit)
    }
  }
}

function diagnostic(category?: Category): HttpResponseResolver {
  return async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const nodes = sessionPermissions(info)?.nodes
    if (!nodes?.includes('instance.read') || !nodes.includes('monitor.read')) return forbidden()
    const categories = CATEGORIES.filter((item) => item === 'threads' || nodes.includes(item === 'player' ? 'player.read' : 'log.read'))
    if (category && !categories.includes(category)) return forbidden()
    const id = Number(info.params.id)
    if (!integer(id) || new URL(info.request.url).search) return invalid()
    const instance = db<MockInstance>('instances').get(id)
    if (!instance) return HttpResponse.json({ error: 'NOT_FOUND' }, { status: 404, headers })
    if (instance.status !== 'RUNNING') return reply(null, false, 'INSTANCE_STOPPED')
    if (!capabilityProfileFor(instance.type, instance.role).sources?.metrics?.includes('probe')) return reply(null, false, 'PROBE_NOT_DEPLOYED')
    if (!category) return reply({ categories })
    const text = await info.request.text()
    if (new TextEncoder().encode(text).length > 4096) return invalid()
    let body: unknown
    try { body = JSON.parse(text) } catch { return invalid() }
    return body && typeof body === 'object' && !Array.isArray(body) ? detail(category, body as Record<string, unknown>) : invalid()
  }
}

export const handlers = [
  domainRoute('get', ROOT, diagnostic()),
  ...CATEGORIES.map((item) => domainRoute('post', `${ROOT}/${item}`, diagnostic(item))),
]
// 即使调试面板打开了请求日志，也不能让模拟拦截器向控制台输出查询词和详情。
for (const handler of handlers) handler.log = async () => {}
