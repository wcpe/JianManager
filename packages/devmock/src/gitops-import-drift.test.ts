import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { db, resetDb } from './db'
import { server } from './server'
import type { Session, User } from './handlers/domains/auth'
import type { UserPermissionOverrideRow, UserRoleBinding } from './handlers/domains/rbac'

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
beforeEach(() => {
  const tokenField = 'access' + 'Token' as 'accessToken'
  for (const userId of [1, 2]) db<Session>('sessions').insert({ userId, [tokenField]: `mock-${userId}`, refreshToken: '' })
  db<UserPermissionOverrideRow>('rbac_overrides').insert({ userId: 2, node: 'workspace.read', effect: 'allow' })
})
afterEach(() => { server.resetHandlers(); resetDb() })
afterAll(() => server.close())

const request = (path: string, data?: object, userId = 1) => fetch(`http://localhost/api/v1/gitops/${path}`, {
  headers: { authorization: `Bearer mock-${userId}`, 'content-type': 'application/json' },
  method: data ? 'POST' : 'GET', body: data ? JSON.stringify(data) : undefined,
})
const preview = { sourceType: 'flat_git', sourceId: 1, revision: 'a'.repeat(40), environment: 'test', instanceId: 7 }

describe('导入与漂移模拟接口', () => {
  it('采集、裁决、选择性确认与采样联动；批次按操作者隔离，重复确认不重复建工作区', async () => {
    const { revision } = await (await request('collection-allowlists/7')).json()
    const collection = await request('collections', { instanceIds: [7], allowlistRevision: revision })
    expect(collection.status).toBe(201)
    const { collectionId } = await collection.json()
    const history = await (await request(`collections/${collectionId}`)).json()
    expect(history.snapshots[0]).toMatchObject({ source: 'worker', status: 'checked', instanceId: 7 })
    const payload = { ...preview, collectionId, legacyVersionIds: [5] }
    const batch = await (await request('imports/preview', payload)).json()
    expect(batch.entries.length).toBeGreaterThan(1)
    expect((await (await request('imports/preview', payload)).json()).id).toBe(batch.id)
    expect((await request(`imports/${batch.id}`, undefined, 2)).status).toBe(404)
    const { items } = await (await request(`conflicts?batchId=${batch.id}&state=open`)).json()
    const row = items[0]
    for (const key of ['gitHash', 'legacyHash', 'instanceHash', 'targetHash']) expect(row[key]).toMatch(/^[a-f0-9]{64}$/)
    const url = `imports/${batch.id}/confirm`
    const entries = [{ entryId: row.entryId, selected: true }]
    expect((await request(url, { revision: batch.revision, entries })).status).toBe(409)
    const resolve = await request(`conflicts/${row.id}/resolve`, { revision: row.revision, decision: 'instance' })
    expect((await resolve.json()).state).toBe('resolved')
    expect((await request(url, { revision: batch.revision, entries })).status).toBe(409)
    const updated = await (await request(`imports/${batch.id}`)).json()
    const confirmation = { revision: updated.revision, entries }
    const result = await (await request(url, confirmation)).json()
    expect(result.workspaceId).toBeGreaterThan(0)
    expect((await (await request(url, confirmation)).json()).workspaceId).toBe(result.workspaceId)
    expect(db('gitOpsWorkspaceFiles').list()).toHaveLength(1)
    expect(db('gitOpsWorkspaces').list()).toHaveLength(1)
    const drift = 'drift?environment=test&instanceId=7'
    expect((await (await request(drift)).json()).items[0].state).toBe('unknown')
    const sampled = await fetch('http://localhost/api/v1/gitops/drift/7/sample', { method: 'POST', headers: { authorization: 'Bearer mock-1' } })
    expect(sampled.status).toBe(200)
    expect((await (await request(drift)).json()).items[0].state).toBe('checked')

    const confirmedEntry = result.entries.find((entry: { selected: boolean }) => entry.selected)
    expect(confirmedEntry).toBeDefined()
    const adoptBody = { batchId: result.id, entryId: confirmedEntry.id, sourceCommit: result.sourceCommit }
    expect((await request('managed-files/7/adopt', adoptBody, 2)).status).toBe(404)
    const adopted = await request('managed-files/7/adopt', adoptBody)
    expect(adopted.status).toBe(200)
    const managed = await adopted.json()
    expect(managed).toMatchObject({ instanceId: 7, path: 'server.properties', batchId: result.id, entryId: confirmedEntry.id, sourceCommit: result.sourceCommit })
    await expect((await request('managed-files/7/adopt', adoptBody)).json()).resolves.toMatchObject({ id: managed.id })
    const managedList = await (await request('managed-files/7')).json()
    expect(managedList.items).toHaveLength(1)
    const managedDrift = await (await request(drift)).json()
    expect(managedDrift.items[0]).toMatchObject({ sourceType: 'managed_git', sourceRevision: result.sourceCommit })
    db<User>('users').update(2, { role: 3 })
    db<UserRoleBinding>('rbac_bindings').update(2, { roleId: 3 })
    expect((await request('managed-files/7/release', { id: managed.id }, 2)).status).toBe(403)
    const released = await request('managed-files/7/release', { id: managed.id })
    expect(released.status).toBe(200)
    expect((await (await request('managed-files/7')).json()).items).toHaveLength(0)
  })
})
