import { afterAll, afterEach, beforeAll, expect, it } from 'vitest'
import { server } from '@jianmanager/devmock/server'
import { db, resetDb } from '@jianmanager/devmock/db'
import type { Session } from './handlers/domains/auth'

beforeAll(() => server.listen({ onUnhandledFrame: 'error' }))
afterEach(resetDb)
afterAll(() => server.close())

const base = 'http://localhost/api/v1/client-channels/stable'

function client() {
  const session = db<Session>('sessions').insert({ userId: 1, accessToken: 'upload-test', refreshToken: 'unused' })
  return (suffix: string, body: object = {}) => fetch(base + suffix, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + session.accessToken },
    body: JSON.stringify(body),
  })
}

it('同一批次复用已上传的制品，重置后不复用上一批的文件或会话', async () => {
  const post = client()
  const file = { filename: 'empty.txt', totalSize: 0 }
  const sha256 = 'a'.repeat(64)
  const precheck = { files: [{ sha256, size: 0 }] }
  const init = await post('/uploads', file)
  expect(init.status).toBe(201)
  const { uploadId } = await init.json()
  expect((await post('/uploads/' + uploadId + '/complete', { expectedSha256: sha256 })).status).toBe(201)
  expect(await (await post('/files/precheck', precheck)).json()).toMatchObject({ results: [{ hit: true, sha256 }] })
  const pending = await (await post('/uploads', file)).json()
  resetDb()
  const next = client()
  expect(await (await next('/files/precheck', precheck)).json()).toEqual({ results: [{ hit: false, sha256 }] })
  expect((await next('/uploads/' + pending.uploadId + '/complete')).status).toBe(404)
  expect(await (await next('/uploads', file)).json()).toMatchObject({ uploadId })
})
