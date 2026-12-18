import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
import { db, resetDb } from '@jianmanager/devmock/db'
import { server } from '@jianmanager/devmock/server'

const BASE = 'http://localhost/api/v1'

async function adminFetch(path: string, init?: RequestInit) {
  const login = await fetch(`${BASE}/auth/login`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username: 'admin', password: 'admin123' }),
  })
  const token = ((await login.json()) as { accessToken: string }).accessToken
  return fetch(`${BASE}${path}`, { ...init, headers: { ...init?.headers, Authorization: `Bearer ${token}` } })
}

async function upload(type: 'core' | 'plugin', content: string) {
  const form = new FormData()
  form.append('type', type)
  form.append('file', new File([content], 'catalog-contract.jar', { type: 'application/java-archive' }))
  return adminFetch('/assets', { method: 'POST', body: form })
}

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
afterEach(() => {
  server.resetHandlers()
  resetDb()
})
afterAll(() => server.close())

describe('服务端制品目录模拟契约', () => {
  it('登记沿用资产摘要并区分登记删除占用，未登记资产仍保留原引用保护', async () => {
    const duplicate = await (await upload('plugin', 'same-content')).json() as { id: number; name: string; filename: string; sha256: string }
    const retry = await upload('plugin', 'same-content')
    expect(retry.status).toBe(201)
    expect(await retry.json()).toMatchObject({ id: duplicate.id, filename: duplicate.filename, sha256: duplicate.sha256 })
    const uploadList = await (await adminFetch('/artifact-catalog')).json() as { items: Array<{ id: number | null; assetId: number; assetName: string; filename: string }> }
    expect(uploadList.items.filter((row) => row.assetId === duplicate.id)).toHaveLength(1)
    expect(uploadList.items.find((row) => row.assetId === duplicate.id)).toMatchObject({
      id: null, assetName: 'catalog-contract', filename: 'catalog-contract.jar',
    })
    const register = { assetId: duplicate.id, type: 'plugin', packageKey: 'catalog.contract', sourceKey: 'team.local', version: '1.0', sha256: duplicate.sha256 }
    const init = { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(register) }
    const first = await adminFetch('/artifact-catalog', init)
    expect(first.status).toBe(201)
    const second = await adminFetch('/artifact-catalog', init)
    expect(second.status).toBe(200)
    expect(await (await adminFetch('/artifact-catalog/assets/1')).json()).toMatchObject({ references: { legacyRefCount: 1, currentBindings: 0, rollbackBindings: 0, catalogVersions: 0 } })
    expect((await (await adminFetch(`/artifact-catalog/assets/${duplicate.id}`)).json()).versions).toHaveLength(1)
    const blocked = await adminFetch(`/assets/${duplicate.id}`, { method: 'DELETE' })
    expect(blocked.status).toBe(409)
    expect(await blocked.json()).toMatchObject({ reason: 'CATALOG_VERSION', count: 1 })
    const legacy = await adminFetch('/assets/1', { method: 'DELETE' })
    expect(legacy.status).toBe(409)
    expect(await legacy.json()).toMatchObject({ count: 1 })
  })

  it('版本大小写敏感且重登记原样展示，多个登记行各自计数', async () => {
    const r = { assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', sha256: 'c'.repeat(64) }
    for (const version of ['1.0', '1.0b']) {
      const reg = await adminFetch('/artifact-catalog', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...r, version }),
      })
      expect(reg.status).toBe(201)
    }
    expect((await (await adminFetch('/artifact-catalog/assets/2')).json()).versions).toEqual([
      expect.objectContaining({ version: '1.0b', referenceCount: 0 }), expect.objectContaining({ version: '1.0', referenceCount: 0 }),
    ])
    expect((await (await adminFetch('/artifact-catalog?keyword=1.0b')).json() as { total: number }).total).toBe(1)
    // 已登记资产只展示登记行；未登记资产才以原标签作为版本列。
    expect((await (await adminFetch('/artifact-catalog?keyword=')).json() as { items: Array<{ version: string }> }).items.some((row) => row.version === '1.20.4-496')).toBe(true)
  })

  it('待整理与不可用状态匹配真实存储判定，不可用资产拒登', async () => {
    interface Row { assetId: number; state: string; sha256: string; size: number }
    // 未登记资产的详情 versions 按规格为空，待整理行只在列表视图出现并沿用原标签。
    const detail = await (await adminFetch('/artifact-catalog/assets/1')).json() as { versions: unknown[]; references: unknown }
    expect(detail.versions).toEqual([])
    expect(detail.references).toMatchObject({ legacyRefCount: 1, catalogVersions: 0 })
    const before = await (await adminFetch('/artifact-catalog')).json() as { items: Row[] }
    expect(before.items.find((row) => row.assetId === 1)).toMatchObject({ state: 'pending', size: 48234123 })
    // 临时制造存储判定异常：摘要损坏属数据异常，长度为零属落盘缺失，两者同样不可用并拒登。
    db<{ id: number; sha256: string; size: number; type: string }>('assets').update(1, { sha256: 'broken' })
    db<{ id: number; sha256: string; size: number; type: string }>('assets').update(2, { size: 0 })
    const listed = await (await adminFetch('/artifact-catalog?state=unavailable')).json() as { items: Row[]; total: number }
    expect(listed.total).toBe(2)
    const pending = await (await adminFetch('/artifact-catalog?state=pending')).json() as { items: Row[]; total: number }
    expect(pending.total).toBe(0)
    // 错误优先级与真实后端一致：登记先比对记录摘要，损坏记录只能暴露摘要不符；
    // 只有摘要完好但落盘缺失的资产才走不可用分支。
    for (const [assetId, sha256, error] of [[1, 'a'.repeat(64), 'CHECKSUM_MISMATCH'], [2, 'c'.repeat(64), 'ASSET_UNAVAILABLE']] as const) {
      const blocked = await adminFetch('/artifact-catalog', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ assetId, type: assetId === 1 ? 'core' : 'plugin', packageKey: 'paper', sourceKey: 'bad', version: '1.0', sha256 }),
      })
      expect(blocked.status).toBe(422)
      expect(await blocked.json()).toMatchObject({ error })
    }
  })

  it('类型独立筛选，关键词不命中类型列，超大页长按上限返回', async () => {
    expect(await (await adminFetch('/artifact-catalog?type=plugin')).json()).toMatchObject({ total: 1 })
    expect(await (await adminFetch('/artifact-catalog?type=plugin&keyword=plugin')).json()).toMatchObject({ total: 0 })
    expect(await (await adminFetch('/artifact-catalog?keyword=CORE')).json()).toMatchObject({ total: 0 })
    expect(await (await adminFetch('/artifact-catalog?type=plugin&keyword=Via&pageSize=999')).json()).toMatchObject({ total: 1, pageSize: 100 })
  })

  it('非目录资产与不存在的资产详情统一返回未找到，非法主键参数仍返回请求错误', async () => {
    const other = await adminFetch('/artifact-catalog/assets/3')
    expect(other.status).toBe(404)
    expect(await other.json()).toEqual({ error: 'ASSET_NOT_FOUND' })
    for (const id of ['0', 'no-id', '1.0']) {
      expect((await adminFetch(`/artifact-catalog/assets/${id}`)).status).toBe(400)
    }
  })

  it('非登记字段非法或资产不存在时按状态与错误键区分', async () => {
    const missing = await adminFetch('/artifact-catalog/assets/999')
    expect(missing.status).toBe(404)
    expect(await missing.json()).toMatchObject({ error: 'ASSET_NOT_FOUND' })
    for (const [register, status, error] of [
      [{ assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version: '1.0', sha256: 'c'.repeat(64), path: 'ignored' }, 400, 'INVALID_REQUEST'],
      [{ assetId: 2, type: 'core', packageKey: 'viaversion', sourceKey: 'team.local', version: '1.0', sha256: 'c'.repeat(64) }, 422, 'ASSET_TYPE_MISMATCH'],
      [{ assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version: '1.0', sha256: 'd'.repeat(64) }, 422, 'CHECKSUM_MISMATCH'],
      [{ assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version: '1.0', sha256: 'z'.repeat(64) }, 400, 'INVALID_REQUEST'],
      [{ assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version: '', sha256: 'c'.repeat(64) }, 400, 'INVALID_REQUEST'],
      [{ assetId: 999, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version: '1.0', sha256: 'c'.repeat(64) }, 404, 'ASSET_NOT_FOUND'],
    ] as const) {
      const r = await adminFetch('/artifact-catalog', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(register),
      })
      expect(r.status).toBe(status)
      expect(await r.json()).toMatchObject({ error })
    }
  })

  it.each([' 1.0', '1.0 '])('拒绝首尾有空白的版本 %s', async (version) => {
    const r = await adminFetch('/artifact-catalog', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version, sha256: 'c'.repeat(64) }),
    })
    expect(r.status).toBe(400)
    expect(await r.json()).toMatchObject({ error: 'INVALID_REQUEST' })
  })
})
