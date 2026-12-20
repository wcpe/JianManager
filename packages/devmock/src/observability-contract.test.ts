import { describe, it, expect, beforeAll, afterAll, afterEach, vi } from 'vitest'
import { server } from '@jianmanager/devmock/server'
import { db, resetDb } from '@jianmanager/devmock/db'

/** 
 * 平台全景观测**经 mock handler** 的契约测试。
 *
 * 存在的理由：这两个端点是平台首页与总览页的读模型。此前 devmock **完全没有**对应 handler——
 * 前端请求不被 MSW 拦截、透传 vite proxy 后报 ECONNREFUSED，E2E（navigation-benchmark /
 * metrics-probe）随之失败。补 handler 时又踩过一次坑：mock 的 collection 只有
 * `list(pred?)`/`find(pred)`，**没有 `filter()`**，写成 `db(...).filter(...)` 会在请求时抛错。
 * 本文件一律打真 mock 路由并断言结构，杜绝「handler 写了但运行时崩」这类静默损坏。
 */

const BASE = 'http://localhost/api/v1'

async function login(): Promise<string> {
  const r = await fetch(`${BASE}/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: 'admin', password: 'admin123' }),
  })
  expect(r.status).toBe(200)
  return ((await r.json()) as { accessToken: string }).accessToken
}

/** 健康墙单格（对齐前端 HealthWallNode 的关键字段）。 */
interface WallNode {
  nodeId: number
  nodeUuid: string
  name: string
  freshness: string
  cpuPct: number | null
  memPct: number | null
  diskPct: number | null
  running: number
  crashed: number
  stopped: number
  level: string
  href: string
}

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
afterEach(() => {
  server.resetHandlers()
  resetDb()
})
afterAll(() => server.close())

describe('实例实时指标的区域投影', () => {
  it('只在显式请求时返回已观测区域；示例为脱敏的两世界数据，普通后端没有伪区域', async () => {
    const token = await login()
    const get = async (id: number, query = '') => {
      const response = await fetch(`${BASE}/instances/${id}/metrics${query}`, { headers: { Authorization: `Bearer ${token}` } })
      expect(response.status).toBe(200)
      return response.json()
    }
    expect(await get(11)).not.toHaveProperty('observedRegions')
    expect(await get(11, '?observedRegions=false')).not.toHaveProperty('observedRegionWorlds')
    const snapshot = await get(11, '?observedRegions=true')
    expect(snapshot).toMatchObject({
      observedRegionsFreshness: 'fresh', observedRegionsAvailable: true,
      observedRegionsCollectedAtMs: expect.any(Number), observedRegionsTruncated: false,
      observedRegions: [
        expect.objectContaining({ observed: true, foliaRegionId: expect.any(String), regionSequence: expect.any(String) }),
        expect.objectContaining({ observed: true, tpsP99: null }),
      ],
      observedRegionWorlds: [expect.objectContaining({ activeRegions: 1 }), expect.objectContaining({ activeRegions: 1 })],
    })
    expect(JSON.stringify(snapshot.observedRegionWorlds)).not.toMatch(/regionSequence|foliaRegionId|lastSeenMs/)
    expect(JSON.stringify([snapshot.observedRegionWorlds, snapshot.observedRegions])).not.toMatch(/uuid|playerNames|chunk[XYZ]|password|token/i)
    expect(await get(1, '?observedRegions=true')).toMatchObject({
      observedRegionsFreshness: 'not_folia', observedRegionsAvailable: false, observedRegions: [], observedRegionWorlds: [],
    })
  })
})

describe('平台全景观测 overview', () => {
  it('返回健康/资源/Bot/告警/任务/异常六大段且数值来自种子集合', async () => {
    const token = await login()
    const r = await fetch(`${BASE}/observability/overview`, { headers: { Authorization: `Bearer ${token}` } })
    expect(r.status).toBe(200)
    const body = (await r.json()) as {
      sampledAt: string | null
      health: Record<string, number>
      resources: { freshness: string }
      bots: { sharedRuntime: boolean; nodeCount: number }
      alerts: unknown[]
      tasks: unknown[]
      exceptions: unknown[]
    }
    expect(body.sampledAt).toBeTruthy()
    expect(body.health.nodeCount).toBeGreaterThan(0)
    expect(body.health.onlineNodeCount).toBeGreaterThan(0)
    // 在线 + 离线 = 总数（自洽）
    expect(body.health.onlineNodeCount + body.health.offlineNodeCount).toBe(body.health.nodeCount)
    expect(['fresh', 'stale', 'offline', 'unavailable']).toContain(body.resources.freshness)
    // Bot Worker 为节点级共享进程，契约显式声明
    expect(body.bots.sharedRuntime).toBe(true)
    expect(body.bots.nodeCount).toBe(body.health.nodeCount)
    expect(Array.isArray(body.alerts)).toBe(true)
    expect(Array.isArray(body.tasks)).toBe(true)
    expect(Array.isArray(body.exceptions)).toBe(true)
  })
})

describe('健康墙 health-wall', () => {
  it('逐节点返回快照，字段齐全、level 合法、href 可下钻', async () => {
    const token = await login()
    const r = await fetch(`${BASE}/observability/health-wall?sort=level`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    expect(r.status).toBe(200)
    const body = (await r.json()) as { nodes: WallNode[] }
    expect(body.nodes.length).toBeGreaterThan(0)
    for (const n of body.nodes) {
      expect(typeof n.nodeId).toBe('number')
      expect(n.nodeUuid).toBeTruthy()
      expect(n.name).toBeTruthy()
      expect(['fresh', 'stale', 'offline']).toContain(n.freshness)
      expect(['offline', 'stale', 'degraded', 'healthy']).toContain(n.level)
      expect(typeof n.running).toBe('number')
      expect(typeof n.crashed).toBe('number')
      expect(typeof n.stopped).toBe('number')
      expect(n.href).toContain('/monitoring?node=')
    }
  })

  it('sort=cpu 时按 cpuPct 降序（与真后端排序键一致）', async () => {
    const token = await login()
    const r = await fetch(`${BASE}/observability/health-wall?sort=cpu`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const body = (await r.json()) as { nodes: WallNode[] }
    const cpus = body.nodes.map((n) => n.cpuPct ?? 0)
    const sorted = [...cpus].sort((a, b) => b - a)
    expect(cpus).toEqual(sorted)
  })
})

interface SnapshotMetric {
  resolution: 'raw' | '5m' | '1h'
  sampledAt: string
}

interface SnapshotInstance {
  instanceId: number
  instanceUuid: string
  instanceDeleted?: boolean
}

async function requestSnapshot(at?: string) {
  const token = await login()
  const url = new URL(`${BASE}/metrics/cluster-snapshot`)
  if (at !== undefined) url.searchParams.set('at', at)
  return fetch(url, { headers: { Authorization: `Bearer ${token}` } })
}

async function snapshot(at: string) {
  const response = await requestSnapshot(at)
  expect(response.status).toBe(200)
  return (await response.json()) as {
    at: string
    nodes: (SnapshotMetric & { nodeUuid: string; memUsedBytes: number; memTotalBytes: number })[]
    topProcesses: (SnapshotInstance & { nodeUuid: string; rssBytes: number; cpuPercent: number; sampledAt: string })[]
    burningAlerts: { targetId: number; level: string; firedAt: string }[]
    playerInstances: (SnapshotMetric & SnapshotInstance & { name: string; players: number })[]
  }
}

describe('历史时刻集群拆解 cluster-snapshot', () => {
  afterEach(() => vi.useRealTimers())

  it.each([
    undefined, '', 'invalid', '2026-07-28', '2026-07-28T14:20:00',
    '2026-02-29T00:00:00Z', '2026-07-28T24:00:00Z', '2026-07-28T14:20:00+25:00',
    '0001-01-01T00:00:00Z', '0001-01-01T08:00:00.000+08:00',
  ])('at 为 %j 时返回 400 INVALID_AT', async (at) => {
    const response = await requestSnapshot(at)
    expect(response.status).toBe(400)
    expect(await response.json()).toEqual({
      error: 'INVALID_AT',
      message: at ? 'at 必须为非零 RFC3339 时间' : 'at 缺失，必须为 RFC3339 时间',
    })
  })

  it.each([
    ['2024-02-29T01:02:03+08:00', '2024-02-28T17:02:03Z'],
    ['2026-07-28T23:00:00.123456700-05:30', '2026-07-29T04:30:00.1234567Z'],
    ['0001-01-01T00:00:00.000000001Z', '0001-01-01T00:00:00.000000001Z'],
  ])('at 为 %s 时按 UTC 回显并保留纳秒精度', async (input, utc) => {
    expect((await snapshot(input)).at).toBe(utc)
  })

  it.each([
    ['2026-07-30T00:00:00Z', 'raw', '2026-07-30T00:00:00Z'],
    ['2026-07-28T14:23:45Z', '5m', '2026-07-28T14:20:00Z'],
    ['2026-06-01T10:47:12Z', '1h', '2026-06-01T10:00:00Z'],
  ])('at 为 %s 时节点和玩家标注 %s 精度，采样和告警均不晚于截止时刻', async (at, resolution, sampledAt) => {
    vi.setSystemTime(new Date('2026-08-01T00:00:00Z'))
    const body = await snapshot(at)
    expect(body.nodes.length).toBeGreaterThan(0)
    for (const row of [...body.nodes, ...body.playerInstances]) {
      expect(row).toMatchObject({ resolution, sampledAt })
    }
    for (const row of body.topProcesses) expect(Date.parse(row.sampledAt)).toBeLessThanOrEqual(Date.parse(at))
    for (const row of body.burningAlerts) expect(Date.parse(row.firedAt)).toBeLessThanOrEqual(Date.parse(at))
  })

  it('进程与实例、所属节点匹配，内存按整数字节返回并声明进程指标可用性', async () => {
    const { nodes, topProcesses } = await snapshot('2026-07-28T14:20:00Z')
    const instances = db<{ id: number; uuid: string; nodeId: number }>('instances')
    const nodeRows = db<{ id: number; uuid: string }>('nodes')
    for (const node of nodes) {
      expect(Number.isSafeInteger(node.memUsedBytes)).toBe(true)
      expect(Number.isSafeInteger(node.memTotalBytes)).toBe(true)
    }
    expect(topProcesses.length).toBeLessThanOrEqual(5)
    expect(new Set(topProcesses.map((row) => row.nodeUuid)).size).toBeGreaterThan(1)
    const cpu = topProcesses.map((row) => row.cpuPercent)
    expect(cpu).toEqual([...cpu].sort((a, b) => b - a))
    for (const row of topProcesses) {
      const instance = instances.get(row.instanceId)!
      expect(row.instanceUuid).toBe(instance.uuid)
      expect(row.nodeUuid).toBe(nodeRows.get(instance.nodeId)?.uuid)
      expect(row).toMatchObject({ cpuAvailable: true, rssAvailable: true, pid: expect.any(Number) })
      expect(Number.isSafeInteger(row.rssBytes)).toBe(true)
      expect(row).not.toHaveProperty('instanceDeleted')
    }
  })

  it('种子中标记下线的实例保留玩家和进程归属，缺少所属节点时不伪造进程', async () => {
    const instances = db<{ id: number; nodeId: number; deletedAt?: string }>('instances')
    const [removed, orphan] = instances.list()
    instances.update(removed!.id, { deletedAt: '2026-07-29T00:00:00Z' })
    instances.update(orphan!.id, { nodeId: -1 })
    const body = await snapshot('2026-07-28T14:20:00Z')
    for (const rows of [body.topProcesses, body.playerInstances]) {
      expect(rows.find((row) => row.instanceId === removed!.id)).toMatchObject({ instanceDeleted: true })
    }
    expect(body.topProcesses.some((row) => row.instanceId === orphan!.id)).toBe(false)
  })

  it('告警使用后端级别和事件字段，目标 ID 对应实例名', async () => {
    const { burningAlerts } = await snapshot('2026-07-28T14:20:00Z')
    expect(burningAlerts.map((row) => row.level)).toEqual(['critical', 'warn'])
    for (const alert of burningAlerts) {
      const instance = db<{ id: number; name: string }>('instances').get(alert.targetId)!
      expect(alert).toMatchObject({
        id: expect.any(Number), ruleId: expect.any(Number), instanceName: instance.name,
        message: expect.any(String), triggerType: 'metric', value: expect.any(Number), count: 1,
        rule: { targetType: 'instance', name: expect.any(String) }, resolved: false, resolvedAt: null,
      })
    }
  })

  it('无种子时与真实路由的空快照响应一致', async () => {
    for (const name of ['nodes', 'instances']) {
      const rows = db(name)
      for (const row of rows.list()) rows.remove(row.id)
    }
    expect(await snapshot('2026-12-14T14:20:00Z')).toEqual({
      at: '2026-12-14T14:20:00Z', burningAlerts: [], nodes: [], playerInstances: [], topProcesses: [],
    })
  })

  it('响应含 at/节点水位/Top 进程/当时告警/玩家分布五段，玩家分布降序且不超过 8 条', async () => {
    const body = await snapshot('2026-07-28T14:20:00Z')
    expect(body.at).toBe('2026-07-28T14:20:00Z')
    expect(Array.isArray(body.nodes)).toBe(true)
    expect(Array.isArray(body.topProcesses)).toBe(true)
    expect(Array.isArray(body.burningAlerts)).toBe(true)
    expect(Array.isArray(body.playerInstances)).toBe(true)

    // 玩家分布契约：字段齐全、人数降序、最多 8 条（与真后端 limit 8 对齐）。
    expect(body.playerInstances.length).toBeGreaterThan(0)
    expect(body.playerInstances.length).toBeLessThanOrEqual(8)
    for (const p of body.playerInstances) {
      expect(typeof p.instanceId).toBe('number')
      expect(p.instanceUuid).toBeTruthy()
      expect(p.name).toBeTruthy()
      expect(typeof p.players).toBe('number')
      expect(p.sampledAt).toBeTruthy()
    }
    const counts = body.playerInstances.map((p) => p.players)
    expect(counts).toEqual([...counts].sort((a, b) => b - a))
  })
})
