import { describe, expect, it, beforeAll, afterEach, afterAll } from 'vitest'
import { server } from '@jianmanager/devmock/server'
import { db, resetDb } from '@jianmanager/devmock/db'
import type { User } from '@jianmanager/devmock/handlers/domains/auth'

const base = 'http://localhost/api/v1'
beforeAll(() => server.listen({ onUnhandledFrame: 'error' }))
afterEach(() => {
  server.resetHandlers()
  resetDb()
})
afterAll(() => server.close())

async function signIn() {
  const user = db<User>('users').get(1)!
  const response = await fetch(base + '/auth/login', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: user.username, password: user.password }),
  })
  expect(response.status).toBe(200)
  const { accessToken } = await response.json() as { accessToken: string }
  return { Authorization: 'Bearer ' + accessToken, 'Content-Type': 'application/json' }
}

describe('浏览器页面依赖的读取接口', () => {
  it.each(['/nodes/startup-progress', '/nodes/enroll-tokens', '/user/tokens', '/assistant/runs/1/confirmations', '/instances/1/players/events'])(
    '%s 未登录不能读取', async (path) => {
      expect((await fetch(base + path)).status).toBe(401)
    },
  )

  it('首页健康快照与服务器列表统计相同的全部实例', async () => {
    const headers = await signIn()
    const summary = await fetch(base + '/instances/aggregate', { headers })
    const overview = await fetch(base + '/observability/overview', { headers })
    const { total } = await summary.json() as { total: number }
    expect(total).toBeGreaterThan(0)
    expect(await overview.json()).toMatchObject({ health: { totalInstanceCount: total } })
  })

  it('资源明细按请求限制返回活跃节点，离线节点没有伪造读数', async () => {
    const headers = await signIn()
    const response = await fetch(base + '/metrics/resource-attribution?sort=memory&limit=5', { headers })
    const snapshot = await response.json() as {
      nodes: { name: string; status: string }[]
      topProcesses: { rssBytes: number }[]
    }
    expect(snapshot.nodes.length).toBeLessThanOrEqual(5)
    expect(snapshot.nodes.find(n => n.name === 'beta')).toMatchObject({
      status: 'offline', cpuPct: null, loadPct: null, memoryUsedBytes: null,
    })
    expect(snapshot.nodes.map(n => n.name)).not.toContain('gamma-archived')
    const memory = snapshot.topProcesses.map(p => p.rssBytes)
    expect(memory.length).toBeGreaterThan(0)
    expect(memory).toEqual([...memory].sort((a, b) => b - a))
    const wall = await fetch(base + '/observability/health-wall', { headers })
    const { nodes } = await wall.json() as { nodes: { name: string }[] }
    expect(nodes.find(n => n.name === 'beta')).toMatchObject({
      freshness: 'offline', cpuPct: null, memPct: null, diskPct: null,
    })
  })

  it('节点启动进度和接入记录走独立接口，不被节点 ID 路由截获', async () => {
    const headers = await signIn()
    const progress = await fetch(base + '/nodes/startup-progress', { headers })
    expect(progress.status).toBe(200)
    expect(await progress.json()).toEqual({ items: [] })
    const tokens = await fetch(base + '/nodes/enroll-tokens', { headers })
    expect(tokens.status).toBe(200)
    expect(await tokens.json()).toEqual(expect.any(Array))
    expect((await fetch(base + '/nodes/98765432', { headers })).status).toBe(404)
  })

  it('个人令牌初始为空，助手区分运行不存在和无需确认', async () => {
    const headers = await signIn()
    const response = await fetch(base + '/user/tokens', { headers })
    expect(await response.json()).toEqual({ tokens: [], count: 0 })
    const missing = await fetch(base + '/assistant/runs/98765432/confirmations', { headers })
    expect(missing.status).toBe(404)
    const list = base + '/assistant/conversations'
    const created = await fetch(list, { method: 'POST', headers, body: '{}' })
    expect(created.status).toBe(201)
    const { id } = await created.json() as { id: number }
    try {
      const run = await fetch(list + '/' + id + '/runs', {
        method: 'POST', headers, body: JSON.stringify({ text: '查询状态' }),
      })
      expect(run.status).toBe(202)
      const { runId } = await run.json() as { runId: number }
      const result = await fetch(base + '/assistant/runs/' + runId + '/confirmations', { headers })
      expect(result.status).toBe(200)
      expect(await result.json()).toEqual({ items: [] })
    } finally {
      await fetch(list + '/' + id, { method: 'DELETE', headers })
    }
  })

  it('订阅玩家事件前验证实例是否存在', async () => {
    const headers = await signIn()
    const response = await fetch(base + '/instances/98765432/players/events', { headers })
    expect(response.status).toBe(404)
    expect(await response.json()).toMatchObject({ error: 'NOT_FOUND' })
  })
})
