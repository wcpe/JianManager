import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { server } from './server'
import { db, resetDb } from './db'
import type { Session, User } from './handlers/domains/auth'

const root = 'http://localhost/api/v1/gitops'
const request = (path: string, method = 'GET', body?: object, token = 'alice') => fetch(`${root}${path}`, {
  method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify(body),
})
const create = (branch = 'release/test') => request('/workspaces', 'POST', { sourceId: 1, branch })

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
afterAll(() => server.close())
afterEach(() => { server.resetHandlers(); resetDb() })
beforeEach(() => {
  const sessions = db<Session>('sessions')
  sessions.insert({ accessToken: 'alice', refreshToken: 'refresh-a', userId: 1 })
  sessions.insert({ accessToken: 'bob', refreshToken: 'refresh-b', userId: 2 })
})

describe('工作区模拟接口契约', () => {
  it('只返回当前操作员的数据，读权限不等于写权限', async () => {
    expect((await request('/workspaces', 'GET', undefined, 'absent')).status).toBe(401)
    expect((await create()).status).toBe(201)
    expect(await (await request('/workspaces', 'GET', undefined, 'bob')).json()).toEqual({ items: [], total: 0 })
    expect((await request('/workspaces/1/files', 'GET', undefined, 'bob')).status).toBe(404)
    db<User>('users').update(2, { role: 3 })
    db<{ id: number; roleId: number }>('rbac_bindings').update(2, { roleId: 3 })
    expect((await request('/workspaces', 'GET', undefined, 'bob')).status).toBe(200)
    expect((await request('/workspaces', 'POST', { sourceId: 1, branch: 'main' }, 'bob')).status).toBe(403)
  })

  it('多段文件名、过期修订、暂存和确认丢弃相互联动', async () => {
    await create()
    const path = 'environments/test/types/lobby/空 格#1.properties'
    const endpoint = `/workspaces/1/files/${path.split('/').map(encodeURIComponent).join('/')}`
    const write = () => request(endpoint, 'PUT', { revision: 0, content: 'port=1' })
    expect(await (await write()).json()).toMatchObject({ path, staged: false })
    expect((await write()).status).toBe(409)
    const select = { paths: [path] }
    expect(await (await request('/workspaces/1/stage', 'POST', select)).json()).toMatchObject({ changed: 1, staged: 1 })
    expect((await request('/workspaces/1/discard', 'POST', select)).ok).toBe(false)
    expect(await (await request('/workspaces/1/diff')).json()).toMatchObject({ items: [{ path, before: '', after: 'port=1', staged: true }] })
    expect(await (await request('/workspaces/1/discard', 'POST', { ...select, confirm: true })).json()).toMatchObject({ changed: 0 })
  })

  it('两名操作员的同路径草稿互不干扰，只在推送后生成可继续或取消的冲突', async () => {
    const first = await (await create()).json()
    const second = await (await request('/workspaces', 'POST', { sourceId: 1, branch: first.branch }, 'bob')).json()
    const path = 'environments/test/base/server.properties'
    const a = `/workspaces/${first.id}`, b = `/workspaces/${second.id}`
    const theirs = 'motd=first', ours = 'motd=second'
    await request(`${a}/files/${path}`, 'PUT', { content: theirs, revision: 1 })
    await request(`${b}/files/${path}`, 'PUT', { content: ours, revision: 1 }, 'bob')
    await request(`${a}/stage`, 'POST', { paths: [path] })
    const posted = await (await request(`${a}/commits`, 'POST', { message: '修改欢迎语', expectedHead: first.headCommit })).json()
    const bobRebase = () => request(`${b}/rebase`, 'POST', {}, 'bob')
    expect(await (await bobRebase()).json()).toMatchObject({ state: 'dirty' })
    expect((await request(`${a}/push`, 'POST', { expectedHead: posted.commit })).status).toBe(200)
    expect(await (await bobRebase()).json()).toMatchObject({ state: 'conflict' })
    expect(await (await request(`${b}/rebase/cancel`, 'POST', {}, 'bob')).json()).toMatchObject({ state: 'dirty' })
    expect(await (await request(`${b}/files`, 'GET', undefined, 'bob')).json()).toMatchObject({ items: [{ path, content: ours }] })
    await bobRebase()
    const { items } = await (await request(`${b}/conflicts`, 'GET', undefined, 'bob')).json()
    expect(items).toMatchObject([{ path, ours, theirs, baseContent: 'motd=Welcome', resolved: false }])
    expect((await request(`${b}/conflicts/resolve`, 'POST', { path, content: ours, revision: items[0].revision }, 'bob')).status).toBe(200)
    expect(await (await bobRebase()).json()).toMatchObject({ state: 'dirty', baseCommit: posted.commit })
    expect(await (await request(`${b}/diff`, 'GET', undefined, 'bob')).json()).toMatchObject({ items: [{ before: theirs, after: ours }] })
  })

  it('受保护分支与错误的专用引用都被阻断，绝不返回配置值', async () => {
    const { headCommit } = await (await create('main')).json()
    expect((await request('/workspaces/1/push', 'POST', { expectedHead: headCommit })).status).toBe(409)
    const preflight = (references: string[]) => request('/secrets/preflight', 'POST', { targetIds: [30], references })
    expect((await preflight(['JM_GITOPS_TOKEN_A'])).status).toBe(422)
    expect(await (await preflight(['JM_GITOPS_VALUE_MISSING'])).json()).toEqual({
      targetIds: [30], references: [{ name: 'JM_GITOPS_VALUE_MISSING', available: false }],
    })
  })
})
