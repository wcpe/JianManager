import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'

export const SERVER_ARTIFACT_TYPES = ['core', 'plugin'] as const
export const CATALOG_STATES = ['pending', 'registered', 'unavailable'] as const

export interface CatalogRegistration {
  assetId: number
  type: typeof SERVER_ARTIFACT_TYPES[number]
  packageKey: string
  sourceKey: string
  version: string
  sha256: string
}

export interface CatalogEntry extends CatalogRegistration {
  /** 未登记项没有版本记录，version 只表示原资产的标签。 */
  id: number | null
  assetName: string
  filename: string
  size: number
  state: typeof CATALOG_STATES[number]
  referenceCount: number
  storageBackend: 'local' | 's3'
  createdAt: string
}

export interface CatalogFilters {
  type?: CatalogEntry['type']
  state?: CatalogEntry['state']
  keyword?: string
  page: number
  pageSize: number
}

interface CatalogPage {
  items: CatalogEntry[]
  total: number
  page: number
  pageSize: number
}

export interface CatalogDetail {
  assetId: number
  versions: CatalogEntry[]
  references: {
    legacyRefCount: number
    currentBindings: number
    rollbackBindings: number
    catalogVersions: number
  }
}

export function useArtifactCatalog(params: CatalogFilters) {
  return useQuery({
    queryKey: ['artifact-catalog', 'list', params],
    queryFn: async ({ signal }) => {
      const { data } = await api.get<CatalogPage>('/artifact-catalog', { params, signal })
      return { ...data, items: data.items ?? [] }
    },
  })
}

export function useCatalogDetail(assetId: number) {
  return useQuery({
    queryKey: ['artifact-catalog', 'asset', assetId],
    queryFn: async ({ signal }) => {
      const { data } = await api.get<CatalogDetail>(`/artifact-catalog/assets/${assetId}`, { signal })
      return { ...data, versions: data.versions ?? [] }
    },
  })
}

export function useRegisterArtifact() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (registration: CatalogRegistration) => {
      const { data } = await api.post<CatalogEntry>('/artifact-catalog', registration)
      return data
    },
    // 登记会替换待整理项，校验失败也可能更新存储状态；列表和按资产查询的详情均需重新读取。
    onSettled: () => qc.invalidateQueries({ queryKey: ['artifact-catalog'] }),
  })
}

interface CacheReceipt {
  nodeId: number
  versionId: number
  size: number
  sha256: string
}

/** 仅确认本次分发到节点缓存的回执。写请求不能在失败时自动重试。 */
export function useDistributeArtifact() {
  const qc = useQueryClient()
  return useMutation({
    retry: false,
    gcTime: 0,
    mutationFn: async ({ entry, nodeId }: { entry: CatalogEntry; nodeId: number }) => {
      if (!entry.id || entry.state !== 'registered' || !Number.isSafeInteger(nodeId) || nodeId < 1) throw new Error('INVALID_REQUEST')
      const { data } = await api.post<CacheReceipt>('/artifact-catalog/versions/' + entry.id + '/distribute', { nodeId }, { timeout: 30 * 60_000 })
      if (data?.nodeId !== nodeId || data.versionId !== entry.id || data.size !== entry.size || data.sha256 !== entry.sha256) {
        throw new Error('RECEIPT_MISMATCH')
      }
      return { nodeId, versionId: entry.id, size: data.size, sha256: data.sha256 }
    },
    // 回执丢失时仍可能已经写入缓存，下次查看节点时需要重新取数。
    onSettled: (_result, _error, { nodeId }) => {
      void qc.invalidateQueries({ queryKey: ['artifact-cache', nodeId] })
    },
  })
}

interface RuntimePlugin {
  name: string
  version: string
  enabled: boolean
}

interface RuntimeSnapshot {
  instanceId: number
  pid: number
  available: boolean
  plugins: RuntimePlugin[]
}

const safeLabel = /^[\p{L}\p{N}_.+()#~-]{1,128}$/u

/** 每次点击都重新查询探针，禁止将旧清单、磁盘文件或目录标签用作运行证据。 */
export function useRuntimePluginSnapshot() {
  return useMutation({
    retry: false,
    gcTime: 0,
    mutationFn: async (id: number) => {
      if (!Number.isSafeInteger(id) || id < 1) throw new Error('INVALID_REQUEST')
      const { data } = await api.get<RuntimeSnapshot>('/instances/' + id + '/plugins/runtime')
      if (data?.instanceId !== id || data.available !== true || !Number.isSafeInteger(data.pid) || data.pid <= 0
        || !Array.isArray(data.plugins) || data.plugins.length > 512) throw new Error('UNAVAILABLE')
      const seen = new Set<string>()
      const plugins = data.plugins.map((row) => {
        if (!row || typeof row.name !== 'string' || typeof row.version !== 'string' || typeof row.enabled !== 'boolean'
          || !safeLabel.test(row.name) || !safeLabel.test(row.version) || seen.has(row.name.toLowerCase())) throw new Error('UNAVAILABLE')
        seen.add(row.name.toLowerCase())
        return { name: row.name, version: row.version, enabled: row.enabled }
      })
      return { instanceId: id, pid: data.pid, plugins, checkedAt: new Date() }
    },
  })
}
