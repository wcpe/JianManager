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
