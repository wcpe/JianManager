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
  it.each(['/user/tokens', '/assistant/runs/1/confirmations', '/instances/1/players/events'])(
    '%s 未登录不能读取', async (path) => {
      expect((await fetch(base + path)).status).toBe(401)
    },
  )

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
