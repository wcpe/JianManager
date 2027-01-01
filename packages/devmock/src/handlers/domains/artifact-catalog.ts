import { HttpResponse } from 'msw'
import { requirePlatformAdmin } from '@jianmanager/devmock/auth-middleware'
import { db } from '@jianmanager/devmock/db'
import { domainRoute } from '@jianmanager/devmock/inject'
import type { MockAsset } from './node'

interface MockVersion {
  id: number
  assetId: number
  type: 'core' | 'plugin'
  packageKey: string
  sourceKey: string
  version: string
  sha256: string
  createdAt: string
}

type Binding = { id: number; currentAssetId: number; previousAssetId: number }
const versions = db<MockVersion>('artifactCatalogVersions')
const keyPattern = /^[a-z0-9][a-z0-9._-]{0,63}$/
const shaPattern = /^[0-9a-f]{64}$/i

// 资产集合在节点模块播种，必须在处理请求时再取，否则会抢先注册为空集合。
function getAssets() {
  return db<MockAsset>('assets')
}

/** 删除资产沿用目录当前的登记数，未整理项不占用资产。 */
export function catalogReferenceCount(assetId: number) {
  return versions.list((v) => v.assetId === assetId).length
}

function references(asset: MockAsset) {
  const bindings = db<Binding>('instanceBinaryBindings')
  return {
    legacyRefCount: asset.refCount,
    currentBindings: bindings.list((b) => b.currentAssetId === asset.id).length,
    rollbackBindings: bindings.list((b) => b.previousAssetId === asset.id).length,
    catalogVersions: catalogReferenceCount(asset.id),
  }
}

function available(asset: MockAsset) {
  // 与真实后端一致：仅本地热存储可登记，归档与丢失同样不可用。
  return asset.storageBackend === 'local' && asset.storageState === 'hot'
    && asset.size > 0 && shaPattern.test(asset.sha256)
}

function entry(asset: MockAsset, version?: MockVersion) {
  const refs = references(asset)
  const unavailable = !available(asset) || (version && version.sha256 !== asset.sha256.toLowerCase())
  return {
    id: version?.id ?? null,
    assetId: asset.id,
    type: asset.type,
    packageKey: version?.packageKey ?? '',
    sourceKey: version?.sourceKey ?? '',
    version: version?.version ?? asset.version,
    assetName: asset.name,
    filename: asset.filename,
    size: asset.size,
    sha256: asset.sha256 || version?.sha256 || '',
    state: unavailable ? 'unavailable' : version ? 'registered' : 'pending',
    referenceCount: Math.max(refs.legacyRefCount, refs.currentBindings + refs.rollbackBindings),
    createdAt: version?.createdAt ?? asset.createdAt,
  }
}

function failure(status: number, error: string) {
  return HttpResponse.json({ error }, { status })
}

export const handlers = [
  // 运行清单独立于磁盘库存，模拟部署不能直接改写本次运行的版本。
  domainRoute('get', '/instances/:id/plugins/runtime', (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const instanceId = Number(info.params.id)
    const instance = db<{ id: number; status: string }>('instances').get(instanceId)
    if (!instance) return failure(404, 'NOT_FOUND')
    const available = instanceId === 1 && instance.status === 'RUNNING'
    return HttpResponse.json({
      instanceId, available, pid: available ? 101 : 0,
      plugins: available ? [
        { name: 'ViaVersion', version: '5.0.1', enabled: true },
        { name: 'ExampleTools', version: '1.0', enabled: false },
      ] : [],
    })
  }),
  domainRoute('post', '/artifact-catalog/versions/:id/distribute', async (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const body = await info.request.json().catch(() => null) as { nodeId?: number } | null
    if (!body?.nodeId || !Number.isSafeInteger(body.nodeId) || Object.keys(body).length !== 1) return failure(400, 'INVALID_REQUEST')
    const version = versions.get(Number(info.params.id))
    const asset = version && getAssets().get(version.assetId)
    if (!version || !asset) return failure(404, 'ASSET_NOT_FOUND')
    if (entry(asset, version).state !== 'registered') return failure(422, 'ASSET_UNAVAILABLE')
    const node = db<{ id: number; status: number; tunnelConnected: boolean }>('nodes').get(body.nodeId)
    if (!node) return failure(404, 'NODE_NOT_FOUND')
    if (node.status !== 1 || !node.tunnelConnected) return failure(503, 'NODE_OFFLINE')
    return HttpResponse.json({ versionId: version.id, nodeId: node.id, sha256: version.sha256, size: asset.size })
  }),
  domainRoute('get', '/artifact-catalog', (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const params = new URL(info.request.url).searchParams
    const type = params.get('type')
    const state = params.get('state')
    const keyword = params.get('keyword')?.trim().toLowerCase()
    const page = Number(params.get('page') ?? 1)
    const pageSize = Number(params.get('pageSize') ?? 20)
    if ((type && type !== 'core' && type !== 'plugin') || (state && !['pending', 'registered', 'unavailable'].includes(state))
      || !Number.isInteger(page) || page < 1 || !Number.isInteger(pageSize) || pageSize < 1 || pageSize > 100) {
      return failure(400, 'INVALID_REQUEST')
    }
    const rows = getAssets().list((a) => (a.type === 'core' || a.type === 'plugin') && (!type || type === a.type))
      .sort((a, b) => b.id - a.id)
      .flatMap((asset) => {
        const registered = versions.list((v) => v.assetId === asset.id).sort((a, b) => b.id - a.id)
        return registered.length ? registered.map((v) => entry(asset, v)) : [entry(asset)]
      })
      .filter((row) => (!state || row.state === state) && (!keyword || [row.type, row.assetName, row.packageKey, row.sourceKey, row.version]
        .some((field) => field.toLowerCase().includes(keyword))))
    return HttpResponse.json({ items: rows.slice((page - 1) * pageSize, page * pageSize), total: rows.length, page, pageSize })
  }),
  domainRoute('get', '/artifact-catalog/assets/:id', (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const asset = getAssets().get(Number(info.params.id))
    if (!asset) return failure(404, 'ASSET_NOT_FOUND')
    if (asset.type !== 'core' && asset.type !== 'plugin') return failure(422, 'ASSET_TYPE_MISMATCH')
    return HttpResponse.json({
      assetId: asset.id,
      versions: versions.list((v) => v.assetId === asset.id).sort((a, b) => b.id - a.id).map((v) => entry(asset, v)),
      references: references(asset),
    })
  }),
  domainRoute('post', '/artifact-catalog', async (info) => {
    const denied = requirePlatformAdmin(info)
    if (denied) return denied
    const body = await info.request.json().catch(() => null) as Partial<MockVersion> | null
    if (!body || !body.assetId || !Number.isSafeInteger(body.assetId) || body.assetId < 1
      || (body.type !== 'core' && body.type !== 'plugin')
      || typeof body.packageKey !== 'string' || !keyPattern.test(body.packageKey)
      || typeof body.sourceKey !== 'string' || !keyPattern.test(body.sourceKey)
      || typeof body.version !== 'string' || !/^[ -~]{1,128}$/.test(body.version) || body.version.trim() !== body.version
      || typeof body.sha256 !== 'string' || !shaPattern.test(body.sha256)) return failure(400, 'INVALID_REQUEST')
    const { assetId, type, packageKey, sourceKey, version } = body
    const sha256 = body.sha256.toLowerCase()
    const assets = getAssets()
    const asset = assets.get(assetId)
    if (!asset) return failure(404, 'ASSET_NOT_FOUND')
    // 校验顺序与真实后端一致：类型 → 摘要 → 存储可用性。
    if (asset.type !== type) return failure(422, 'ASSET_TYPE_MISMATCH')
    if (sha256 !== asset.sha256.toLowerCase()) return failure(422, 'CHECKSUM_MISMATCH')
    if (!available(asset)) return failure(422, 'ASSET_UNAVAILABLE')
    const existing = versions.find((v) => v.type === type && v.packageKey === packageKey && v.sourceKey === sourceKey && v.version === version)
    if (existing) {
      if (existing.sha256 !== sha256) return failure(409, 'VERSION_CONFLICT')
      return HttpResponse.json(entry(assets.get(existing.assetId) ?? asset, existing))
    }
    const row = versions.insert({ assetId, type, packageKey, sourceKey, version, sha256, createdAt: new Date().toISOString() })
    return HttpResponse.json(entry(asset, row), { status: 201 })
  }),
]
