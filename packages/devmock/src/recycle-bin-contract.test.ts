import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
import { server } from './server'
import { resetDb } from './db'
import { clearInjections } from './inject'

const BASE = 'http://localhost/api/v1'

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
afterEach(() => {
  server.resetHandlers()
  resetDb()
  clearInjections()
})
afterAll(() => server.close())

async function adminHeaders(): Promise<HeadersInit> {
  const response = await fetch(`${BASE}/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: 'admin', password: 'admin123' }),
  })
  const body = await response.json() as { accessToken: string }
  return { Authorization: `Bearer ${body.accessToken}` }
}

describe('开发模拟服务回收站契约', () => {
  it('文件删除进入回收站，恢复与永久清理分别保留正确语义', async () => {
    const headers = await adminHeaders()
    const deleted = await fetch(`${BASE}/instances/1/files`, {
      method: 'DELETE', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: 'plugins/config.yml' }),
    })
    expect(deleted.status).toBe(200)

    const trash = await fetch(`${BASE}/instances/1/files/trash`, { headers })
    expect(trash.status).toBe(200)
    const trashBody = await trash.json() as { items: Array<{ id: number; originalPath: string }> }
    expect(trashBody.items).toHaveLength(1)
    expect(trashBody.items[0].originalPath).toBe('plugins/config.yml')
    expect((await fetch(`${BASE}/instances/1/files?path=plugins`, { headers })).status).toBe(200)
    const listed = await (await fetch(`${BASE}/instances/1/files?path=plugins`, { headers })).json() as Array<{ name: string }>
    expect(listed.some((row) => row.name === 'config.yml')).toBe(false)

    const restored = await fetch(`${BASE}/instances/1/files/trash/${trashBody.items[0].id}/restore`, { method: 'POST', headers })
    expect(restored.status).toBe(204)
    expect((await fetch(`${BASE}/instances/1/files/read?path=plugins/config.yml`, { headers })).status).toBe(200)

    await fetch(`${BASE}/instances/1/files`, {
      method: 'DELETE', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: 'plugins/config.yml' }),
    })
    const secondTrash = await (await fetch(`${BASE}/instances/1/files/trash`, { headers })).json() as { items: Array<{ id: number }> }
    const purged = await fetch(`${BASE}/instances/1/files/trash/${secondTrash.items[0].id}`, { method: 'DELETE', headers })
    expect(purged.status).toBe(204)
    await expect((await fetch(`${BASE}/instances/1/files/trash`, { headers })).json()).resolves.toEqual({ items: [] })
  })

  it('恢复目标冲突时保留原文件和回收站条目', async () => {
    const headers = await adminHeaders()
    await fetch(`${BASE}/instances/1/files`, {
      method: 'DELETE', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: 'server.properties' }),
    })
    await fetch(`${BASE}/instances/1/files/write`, {
      method: 'POST', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: 'server.properties', content: 'current=true\n' }),
    })
    const body = await (await fetch(`${BASE}/instances/1/files/trash`, { headers })).json() as { items: Array<{ id: number }> }
    const response = await fetch(`${BASE}/instances/1/files/trash/${body.items[0].id}/restore`, { method: 'POST', headers })
    expect(response.status).toBe(409)
    expect(await (await fetch(`${BASE}/instances/1/files/read?path=server.properties`, { headers })).text()).toBe('current=true\n')
    expect((await (await fetch(`${BASE}/instances/1/files/trash`, { headers })).json() as { items: unknown[] }).items).toHaveLength(1)
  })

  it('配置文件软删后隐藏但保留层历史，恢复后可读，永久清理才删除历史', async () => {
    const headers = await adminHeaders()
    expect((await fetch(`${BASE}/config-files/1`, { headers })).status).toBe(200)
    expect((await fetch(`${BASE}/config-files/1/layers`, { headers })).status).toBe(200)
    expect((await fetch(`${BASE}/config-files/1`, { method: 'DELETE', headers })).status).toBe(204)
    expect((await fetch(`${BASE}/config-files/1`, { headers })).status).toBe(404)
    expect((await fetch(`${BASE}/config-files/1/layers`, { headers })).status).toBe(404)
    expect((await fetch(`${BASE}/config-files/trash`, { headers })).status).toBe(200)
    const trash = await (await fetch(`${BASE}/config-files/trash`, { headers })).json() as { files: Array<{ id: number }> }
    expect(trash.files.some((file) => file.id === 1)).toBe(true)

    expect((await fetch(`${BASE}/config-files/1/restore`, { method: 'POST', headers })).status).toBe(204)
    expect((await fetch(`${BASE}/config-files/1`, { headers })).status).toBe(200)
    expect((await fetch(`${BASE}/config-files/1/layers`, { headers })).status).toBe(200)
    expect((await fetch(`${BASE}/config-files/1`, { method: 'DELETE', headers })).status).toBe(204)
    expect((await fetch(`${BASE}/config-files/1/permanent`, { method: 'DELETE', headers })).status).toBe(204)
    expect((await fetch(`${BASE}/config-files/1/restore`, { method: 'POST', headers })).status).toBe(404)
  })

  it('有配置层的分组不能在开发模拟服务中被合并', async () => {
    const headers = await adminHeaders()
    const created = await fetch(`${BASE}/instance-groups`, {
      method: 'POST', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: '迁移目标' }),
    })
    expect(created.status).toBe(201)
    const target = await created.json() as { id: number }
    const response = await fetch(`${BASE}/instance-groups/1/merge`, {
      method: 'POST', headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ targetGroupId: target.id }),
    })
    expect(response.status).toBe(409)
    expect((await response.json() as { error: string }).error).toBe('INSTANCE_GROUP_HAS_LAYERS')
  })
})
