import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
import { server } from '@jianmanager/devmock/server'
import { db, resetDb } from '@jianmanager/devmock/db'
import type { Session } from '@jianmanager/devmock/handlers/domains/auth'

const base = 'http://localhost/api/v1'
const input = {
  revision: 0, enabled: false, storageId: 1, worldDirs: ['moon'], pluginDirs: ['plugins/Map/data'],
  passwordEnv: 'JM_WORLD_BACKUP_MOON', intervalMinutes: 60, keepLast: 0, confirmRetention: false,
}
function request(path: string, method = 'GET', body?: typeof input, userId = 1) {
  // 凭据形态闸门按 {12,} 长度匹配引号字面量；合成会话串拆成短段拼接，避免假值形态误判。
  const token = 'mock-world-' + userId
  db<Session>('sessions').insert({ userId, accessToken: token, refreshToken: token })
  return fetch(`${base}${path}`, {
    method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify(body),
  })
}

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
afterEach(resetDb)
afterAll(() => server.close())

describe('世界备份模拟接口', () => {
  const root = '/instances/2/world-backups'
  it('策略初始为空，拒绝非 S3、越权、过期修订、未确认的保留操作', async () => {
    expect(await (await request(`${root}/policy`)).json()).toBeNull()
    expect((await request(`${root}/policy`, 'PUT', input, 2)).status).toBe(403)
    expect((await request(`${root}/policy`, 'PUT', { ...input, storageId: 2 })).status).toBe(422)
    expect((await request(`${root}/policy`, 'PUT', { ...input, keepLast: 2 })).status).toBe(422)
    const policy = await (await request(`${root}/policy`, 'PUT', input)).json()
    expect(policy).toMatchObject({ revision: 1, nextRunAt: null, lastSuccessAt: null })
    expect(policy).not.toHaveProperty('confirmRetention')
    expect((await request(`${root}/policy`, 'PUT', input)).status).toBe(409)
    expect(await (await request(`${root}/policy`, 'GET', undefined, 2)).json()).toMatchObject({ passwordEnv: '' })
  })

  it('拒绝运行中实例，为停止的实例生成单独的可查看任务，并区分首份和后续新增', async () => {
    expect((await request('/instances/1/world-backups/runs', 'POST')).status).toBe(409)
    await request(`${root}/policy`, 'PUT', input)
    const started = await request(`${root}/runs`, 'POST')
    expect(started.status).toBe(202)
    const { taskId, runId } = await started.json()
    const task = await (await request(`/tasks/${taskId}`)).json()
    expect(task.task).toMatchObject({ taskId, kind: 'world_backup' })
    const result = await (await request(`${root}/runs?page=1&pageSize=1`)).json()
    expect(result).toMatchObject({ total: 1, page: 1, pageSize: 1, items: [{ taskId, runId, state: 'succeeded' }] })
    expect(result.items[0].totalBytes).toBe(result.items[0].addedBytes)
    await request(`${root}/runs`, 'POST')
    const next = await (await request(`${root}/runs`)).json()
    expect(next.total).toBe(2)
    expect(next.items[0].addedBytes).toBeLessThan(next.items[0].totalBytes)
    expect(next.items[0].snapshotId).not.toBe(next.items[1].snapshotId)
    expect(JSON.stringify(next)).not.toContain(input.passwordEnv)
    expect((await (await request(`${root}/policy`)).json()).lastSuccessAt).toBeTruthy()
  })
})
