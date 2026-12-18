import type { AxiosProgressEvent } from 'axios'
import { useQuery, useMutation, useQueryClient, type QueryClient } from '@tanstack/react-query'
import api from '@/api/client'

/** 
 * 制品契约已回迁应用侧，双侧共用；对外保留原导出名，调用点无需改动。
 */
export type { AssetType, AssetInfo } from '@/lib/artifacts/asset-contracts'
import type { AssetInfo, AssetType } from '@/lib/artifacts/asset-contracts'

/** 
 * 运行时/制品视图契约已回迁应用侧，双侧共用；对外保留原导出名，调用点无需改动。
 */
export type { JDKRefInstance, JDKMatrixItem, AssetTypeGroup, RuntimeMatrixEntry } from '@/lib/runtime-assets/runtime-assets-contracts'
import type { JDKMatrixItem, AssetTypeGroup, RuntimeMatrixEntry } from '@/lib/runtime-assets/runtime-assets-contracts'

/** JDK 区汇总统计。 */
export interface JDKSummary {
  nodeCount: number
  jdkCount: number
  referencedJdk: number
  instanceRefs: number
}

/** 制品区汇总统计。 */
export interface AssetSummary {
  assetCount: number
  totalSize: number
  referencedCount: number
  hotCount: number
  archivedCount: number
  externalCount: number
  lostCount: number
}

/** 一个节点的库存同步状态。syncedAt=null 表示从未同步。 */
export interface RuntimeNodeSync {
  nodeId: number
  nodeName: string
  online: boolean
  syncedAt: string | null
}

export interface ArtifactChannelRef {
  id: number
  name: string
  type: string
}

/** 运行时与制品全局页一次性聚合载荷（加性扩展 runtimes/runtimeSyncs/syncedAt）。 */
export interface RuntimeAssetsOverview {
  jdks: JDKMatrixItem[]
  jdkSummary: JDKSummary
  assets: AssetTypeGroup[]
  assetSummary: AssetSummary
  runtimes: RuntimeMatrixEntry[]
  runtimeSyncs: RuntimeNodeSync[]
  artifactChannels: ArtifactChannelRef[]
  /** 整体上次同步时间 = 各节点最大值；null=全部未同步。 */
  syncedAt: string | null
}

/** 拉取运行时与制品全局聚合。 */
export function useRuntimeAssetsOverview() {
  return useQuery({
    queryKey: ['runtime-assets-overview'],
    queryFn: async () => {
      const { data } = await api.get<RuntimeAssetsOverview>('/runtime-assets/overview')
      // 后端空切片序列化为 null（Go nil slice → JSON null），前端按数组 .length/.map 会崩白屏——统一归一为 []。
      return {
        ...data,
        jdks: (data.jdks ?? []).map((j) => ({ ...j, instances: j.instances ?? [] })),
        assets: (data.assets ?? []).map((g) => ({ ...g, items: g.items ?? [] })),
        runtimes: (data.runtimes ?? []).map((r) => ({ ...r, instances: r.instances ?? [] })),
        runtimeSyncs: data.runtimeSyncs ?? [],
        artifactChannels: data.artifactChannels ?? [],
        syncedAt: data.syncedAt ?? null,
      }
    },
  })
}

/** 单节点强制同步结果。失败节点 syncedAt 保留旧值（显旧数据语义）。 */
export interface RuntimeRefreshResult {
  nodeId: number
  nodeName: string
  ok: boolean
  error?: string
  syncedAt: string | null
}

/** POST /runtime-assets/refresh 载荷。 */
export interface RuntimeRefreshOutcome {
  results: RuntimeRefreshResult[]
  syncedAt: string | null
}

/** 
 * 强制全节点库存同步（手动刷新）。失败容忍：响应逐节点回报 ok/error，
 * 调用方据此提示失败节点（数据显旧）。成功后失效全局聚合缓存令 syncedAt/矩阵即刻更新。
 */
export function useRefreshRuntimeAssets() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      const { data } = await api.post<RuntimeRefreshOutcome>('/runtime-assets/refresh')
      return { ...data, results: data.results ?? [] }
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['runtime-assets-overview'] }),
  })
}

/** 
 * 删除某节点上的一个 JDK（复用引用保护：被实例占用返回 409 + 占用方）。
 * 成功后失效全局聚合缓存。
 */
export function useDeleteRuntimeJDK() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ nodeId, jdkId }: { nodeId: number; jdkId: number }) =>
      api.delete(`/nodes/${nodeId}/jdks/${jdkId}`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['runtime-assets-overview'] }),
  })
}

/** 
 * 删除一个制品（复用引用保护：refCount>0 返回 409）。
 * 成功后失效全局聚合缓存。
 */
export function useDeleteAsset() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (assetId: number) => api.delete(`/assets/${assetId}`),
    onSuccess: () => invalidateAssetViews(qc),
  })
}

/** 导入制品请求（下载进度补齐）。onProgress 由 axios 上传进度回调驱动，供弹窗展示进度条。 */
export interface ImportAssetPayload {
  type: AssetType
  file: File
  name?: string
  version?: string
  /** 进度回调：已上传字节 / 总字节。 */
  onProgress?: (loaded: number, total: number) => void
}

/** 
 * 导入一个制品到制品库（：制品导入下载进度）。
 * 走既有 multipart 入库路由（POST /assets，服务层 AssetService.Ingest CAS 去重），
 * 用 axios onUploadProgress 上报字节进度（与 useUploadPlugin 同一进度机制，不新造轮子）。
 * 成功后失效全局聚合缓存，令新制品即刻出现在列表。
 */
export function useImportAsset() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (payload: ImportAssetPayload) => {
      const form = new FormData()
      form.append('type', payload.type)
      form.append('file', payload.file, payload.file.name)
      if (payload.name) form.append('name', payload.name)
      if (payload.version) form.append('version', payload.version)
      const { data } = await api.post<AssetInfo>('/assets', form, {
        headers: { 'Content-Type': 'multipart/form-data' },
        onUploadProgress: (evt: AxiosProgressEvent) => {
          payload.onProgress?.(evt.loaded, evt.total ?? payload.file.size)
        },
      })
      return data
    },
    onSuccess: () => invalidateAssetViews(qc),
  })
}

/** 导入和删除都可能改变待整理项，两个页面的缓存需要同时刷新。 */
function invalidateAssetViews(qc: QueryClient) {
  return Promise.all([
    qc.invalidateQueries({ queryKey: ['runtime-assets-overview'] }),
    qc.invalidateQueries({ queryKey: ['artifact-catalog'] }),
  ])
}
