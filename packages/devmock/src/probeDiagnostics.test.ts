import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { db, resetDb } from './db'
import type { Session } from './handlers/domains/auth'
import type { UserPermissionOverrideRow } from './handlers/domains/rbac'
import { server } from './server'

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
beforeEach(() => {
  db<Session>('sessions').insert({ accessToken: 'mock-diagnostics', refreshToken: '', userId: 2 })
})
afterEach(() => { resetDb(); server.resetHandlers() })
afterAll(() => server.close())

function call(id = 1, route = '', data?: unknown, auth = true) {
  return fetch(`http://localhost/api/v1/instances/${id}/probe/diagnostics${route}`, {
    method: data ? 'POST' : 'GET',
    headers: { 'Content-Type': 'application/json', Authorization: auth ? 'Bearer mock-diagnostics' : '' },
    body: data ? JSON.stringify(data) : undefined,
  })
}

describe('实例诊断模拟接口', () => {
  it('复用会话权限，分项拒绝同时作用于目录与详情', async () => {
    expect((await call(1, '', undefined, false)).status).toBe(401)
    expect((await call(67890)).status).toBe(404)
    const deny = (node: string) => db<UserPermissionOverrideRow>('rbac_overrides').insert({ userId: 2, node, effect: 'deny' })
    deny('log.read')
    deny('player.read')
    expect(await (await call()).json()).toMatchObject({ available: true, data: { categories: ['threads'] } })
    for (const item of ['player', 'logs', 'evidence']) expect((await call(1, `/${item}`, {})).status).toBe(403)
    deny('monitor.read')
    expect((await call()).status).toBe(403)
    expect((await call(1, '/threads', { mode: 'top' })).status).toBe(403)
  })

  it('停止、能力不适配分别不可用，不把无结果冒充探针离线', async () => {
    expect(await (await call(21)).json()).toMatchObject({ available: false, reasonCode: 'INSTANCE_STOPPED', data: null })
    expect(await (await call(10)).json()).toMatchObject({ available: false, reasonCode: 'PROBE_NOT_DEPLOYED', data: null })
    expect(await (await call(1, '/threads', { mode: 'dump', threadId: 800 })).json()).toMatchObject({ available: true, data: { threads: [] } })
  })

  it('日志尾部只给行号，检索只给字节偏移；隐藏行标为截断但不虚构下一页', async () => {
    const tail = await (await call(1, '/logs', { mode: 'tail' })).json()
    expect(tail.truncated).toBe(true)
    expect(tail.data.nextOffset).toBeNull()
    expect(tail.data.lines).toContainEqual({ lineNumber: 2, offset: null, text: '[REDACTED]' })
    for (const row of tail.data.lines) {
      expect(row.lineNumber).toBeGreaterThan(0)
      expect(row.offset).toBeNull()
    }
    const hidden = await (await call(1, '/logs', { mode: 'search', query: 'REDACTED' })).json()
    expect(hidden).toMatchObject({
      truncated: true,
      data: { lines: [{ lineNumber: null, offset: 64, text: '[REDACTED]' }], lineNumbersExact: false, nextOffset: null },
    })
    const first = await (await call(1, '/logs', { mode: 'search', query: 'WARN', limit: 1 })).json()
    expect(first.data.lineNumbersExact).toBe(false)
    expect(first.data.lines[0]).toMatchObject({ lineNumber: null, offset: 0 })
    expect(first.data.nextOffset).toBeGreaterThan(first.data.lines[0].offset)
    const next = await (await call(1, '/logs', { mode: 'search', query: 'WARN', offset: first.data.nextOffset })).json()
    expect(next.data.lines[0]).toMatchObject({ lineNumber: null, offset: first.data.nextOffset })
    expect(next.data.nextOffset).toBeNull()
    expect(next.truncated).toBe(false)
  })

  it('不回显名称或搜索词，不缓存，支持方向筛选', async () => {
    const sensitive = 'only-in-body'
    const player = await call(1, '/player', { name: sensitive })
    expect(player.headers.get('Cache-Control')).toContain('no-store')
    const summary = await player.json()
    expect(summary).toMatchObject({ available: true, data: { online: true } })
    expect(JSON.stringify(summary)).not.toContain(sensitive)
    const none = await (await call(1, '/logs', { mode: 'search', query: sensitive })).json()
    expect(none.data.lines).toEqual([])
    expect(JSON.stringify(none)).not.toContain(sensitive)
    const untilMs = Date.now()
    const evidence = await (await call(1, '/evidence', { sinceMs: untilMs - 1800000, untilMs, direction: 'INGRESS' })).json()
    expect(evidence.data.records.length).toBeGreaterThan(0)
    for (const item of evidence.data.records) {
      expect(item.direction).toBe('INGRESS')
      expect(Object.keys(item).sort()).toEqual(['capturedAtMs', 'direction', 'length', 'packetType'])
    }
  })

  it('错误响应不含输入，拒绝未知键、错误模式和超限查询', async () => {
    for (const [route, body] of [
      ['/threads', { mode: 'dump', tool: 'only-in-body' }], ['/threads', { mode: 'top', threadId: 1 }],
      ['/logs', { mode: 'tail', query: 'only-in-body' }], ['/logs', { mode: 'search', query: '   ' }],
      ['/logs', { mode: 'search', query: 'only-in-body', offset: -1 }], ['/logs', { mode: 'tail', limit: 201 }],
      ['/player', { name: 'a'.repeat(65) }], ['/evidence', { sinceMs: 123, untilMs: 3600124 }],
    ] as const) {
      const response = await call(1, route, body)
      expect(response.status).toBe(400)
      expect(await response.text()).not.toContain('only-in-body')
    }
  })
})
