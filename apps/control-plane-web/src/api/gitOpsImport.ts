import { skipToken, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import api from './client'
import { sourceErrorCode, type GitHubSource } from './gitHubSource'

export type ImportSource = 'flat_git' | 'legacy' | 'plugin_git' | 'instance_git'
export type SourceDecision = 'git' | 'legacy' | 'instance' | 'target'
export type ConflictDecision = SourceDecision | 'manual'
export type DriftState = 'equivalent' | 'checked' | 'unknown' | 'mismatch'
export interface ImportRequest {
  sourceType: ImportSource
  sourceId: number
  revision: string
  environment?: string
  type?: string
  instanceId?: number
  legacyVersionIds?: number[]
  collectionId?: string
}

interface InputHashes {
  gitHash?: string
  legacyHash?: string
  instanceHash?: string
  targetHash?: string
}

export interface PluginReview {
  mode: 'fields' | 'file'
  serverType: string
  origins: Record<string, 'global' | 'environment' | 'type' | 'instance'>
  changed: string[]
  remove?: string[]
  allowCreate?: string[]
}

export interface ImportEntry extends InputHashes {
  plugin?: PluginReview
  id: number
  targetPath: string
  repoPath: string
  targetKind: 'type_baseline' | 'instance_override' | 'environment_baseline' | 'plugin_config'
  environment?: string
  instanceId?: number
  sourceKind: ImportSource | 'instance' | 'target' | 'manual' | ''
  sourceHash: string
  legacyVersionId?: number
  scopeLevel?: string
  scopeRefId?: number
  sizeBytes: number
  selected: boolean
  state: 'open' | 'resolved' | 'preview' | 'confirmed'
  conflictId?: number
  errorCode?: string
  safety: { contentOmitted: boolean; readOnlySource: boolean }
}

export interface ImportPreview extends Omit<ImportRequest, 'revision' | 'legacyVersionIds'> {
  id: number
  revision: number
  sourceRevision: string
  sourceCommit: string
  sourceTree: string
  bindingRevision: number
  state: 'preview' | 'draft' | 'confirmed' | 'failed'
  workspaceId?: number
  errorCode?: string
  createdAt: string
  hashAlgorithm: string
  entries: ImportEntry[]
}

export interface ImportConflict extends InputHashes {
  id: number
  batchId: number
  entryId: number
  path: string
  revision: number
  state: 'open' | 'resolved'
  decision?: ConflictDecision
  resolvedBy?: number
  resolvedAt?: string
}

export type Resolution = { revision: number } & (
  | { decision: SourceDecision; content?: never }
  | { decision: 'manual'; content: string }
)

interface SampleSafety { readOnly: boolean; noWriteRPC: boolean; contentOmitted: boolean }

export interface CollectionAllowlist {
  instanceId: number
  revision: number
  paths: string[]
  rules: string[]
  safety: SampleSafety
}

export interface Collection {
  id: string
  ownerId: number
  allowlistRevision: number
  safety: SampleSafety
  state: string
  errorCode?: string
  startedAt: string
  finishedAt?: string
  snapshots: Array<{
    instanceId: number; path: string; status: string; errorCode?: string; sha256?: string
    sizeBytes: number; modTime?: number; source: string; sampledAt: string
  }>
}

export interface DriftItem {
  id: number
  instanceId: number
  path: string
  environment?: string
  expectedHash?: string
  actualHash?: string
  state: DriftState
  safety: SampleSafety
  reason?: string
  sourceType?: string
  sourceRevision?: string
  collectionId?: string
  sampledAt?: string
  updatedAt: string
}
export interface DriftFilters { instanceId?: number; environment?: string; state?: DriftState; cursor?: string }

const IMPORTS = '/gitops/imports'
const DRIFT = '/gitops/drift'
const driftKey = ['gitops', 'drift'] as const
const previewKey = (scope: string, id: number) => ['gitops', 'imports', scope, id] as const

/** 同一操作者的授权若发生变化，不得沿用之前的批次、允许清单和采样缓存。 */
export function useImportScope() {
  const id = useAuthStore(s => s.claimsUserId)
  const permissions = usePermissionsStore(s => `${s.isPlatformAdmin}:${s.hasPerm('instance.read')}:${s.hasPerm('workspace.write')}`)
  return `${id}:${permissions}`
}
const IMPORT_ERRORS = new Set([
  'FORBIDDEN', 'INVALID_REQUEST', 'INVALID_PATH', 'NOT_FOUND', 'SOURCE_CHANGED', 'REVISION_CONFLICT',
  'CONFLICT_UNRESOLVED', 'COLLECTION_IN_PROGRESS', 'ALLOWLIST_VIOLATION', 'SENSITIVE_PATH', 'WORKER_UNAVAILABLE',
  'PLUGIN_FIELD_MISSING', 'PLUGIN_FIELD_CONFLICT', 'TARGET_UNSUPPORTED', 'INPUT_CHANGED', 'MANIFEST_INVALID',
  'WORKSPACE_BUSY', 'INVALID_REFERENCE', 'COLLECTION_INVALID', 'SOURCE_UNAVAILABLE', 'PAYLOAD_TOO_LARGE',
])

/** 错误只按固定代码翻译；不渲染上游消息或带有合并正文的请求对象。 */
export function importErrorCode(error: unknown) {
  if (isAxiosError(error) && error.response?.status === 403) return 'FORBIDDEN'
  if (error instanceof Error && IMPORT_ERRORS.has(error.message)) return error.message
  const code = isAxiosError(error) ? error.response?.data?.error : error
  return typeof code === 'string' && IMPORT_ERRORS.has(code) ? code : sourceErrorCode(error)
}

export function importErrorKey(error: unknown) {
  const code = importErrorCode(error)
  return `${IMPORT_ERRORS.has(code) ? 'gitOpsImport' : 'gitHubSource'}.errors.${code}`
}

/** 主动读取一次当前绑定；仅在管理员明确要求使用当前提交时调用。 */
export function useCurrentImportCommit() {
  return useMutation({
    mutationFn: async () => {
      const { data } = await api.get<GitHubSource | null>('/gitops/source')
      return data?.enabled ? data.commit : ''
    },
  })
}

export function useCreateImportPreview() {
  const scope = useImportScope()
  const client = useQueryClient()
  return useMutation({
    // 平铺扫描和目标核对均要读取远端，不能套用控制台普通接口的十秒超时。
    mutationFn: async (input: ImportRequest) => (await api.post<ImportPreview>(`${IMPORTS}/preview`, input, { timeout: 300_000 })).data,
    onSuccess: async batch => {
      const key = previewKey(scope, batch.id)
      await client.cancelQueries({ queryKey: key })
      client.setQueryData(key, batch)
    },
  })
}

export function useImportPreview(id: number | null) {
  const scope = useImportScope()
  return useQuery({
    queryKey: previewKey(scope, id ?? 0),
    queryFn: id == null ? skipToken : async ({ signal }) => (await api.get<ImportPreview>(`${IMPORTS}/${id}`, { signal })).data,
    enabled: id != null,
    // 首次使用刚生成的预览；离开批次即释放，重入或明确刷新时重新鉴权。
    staleTime: Infinity, gcTime: 0, retry: false,
  })
}

export function useImportConflicts(batch?: ImportPreview) {
  const scope = useImportScope()
  const batchId = batch?.entries.some(e => e.conflictId) ? batch.id : undefined
  return useQuery({
    // 冲突修订与批次修订独立；每次拿到新的批次都重新取裁决记录。
    queryKey: ['gitops', 'conflicts', scope, batchId, batch?.revision],
    queryFn: batchId ? async ({ signal }) => (await api.get<{ items: ImportConflict[]; total: number }>('/gitops/conflicts', {
      params: { batchId }, signal,
    })).data : skipToken,
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
  })
}

export function useResolveImportConflict(conflict: ImportConflict) {
  const scope = useImportScope()
  const client = useQueryClient()
  return useMutation({
    mutationFn: async (input: Resolution) => (await api.post<ImportConflict>(`/gitops/conflicts/${conflict.id}/resolve`, input)).data,
    // 不能用裁决响应中的修订来确认批次。等待批次回读，失败时页面保持不可确认。
    onSuccess: () => client.invalidateQueries({ queryKey: previewKey(scope, conflict.batchId) }),
    gcTime: 0,
  })
}

export function useConfirmImport(id: number) {
  const scope = useImportScope()
  const client = useQueryClient()
  return useMutation({
    mutationKey: ['gitops', 'confirm-import', scope, id],
    mutationFn: async ({ revision, ids }: { revision: number; ids: number[] }) => (await api.post<ImportPreview>(`${IMPORTS}/${id}/confirm`, {
      revision, entries: ids.map(entryId => ({ entryId, selected: true })),
    }, { timeout: 300_000 })).data,
    onSuccess: async batch => {
      const key = previewKey(scope, id)
      await client.cancelQueries({ queryKey: key })
      client.setQueryData(key, batch)
      void client.invalidateQueries({ queryKey: ['gitops', 'workspaces'] })
      void client.invalidateQueries({ queryKey: driftKey })
    },
  })
}

export function useCollectionAllowlist(instanceId: number | null) {
  const scope = useImportScope()
  return useQuery({
    queryKey: ['gitops', 'collection-allowlists', scope, instanceId],
    queryFn: instanceId ? async ({ signal }) => (await api.get<CollectionAllowlist>(`/gitops/collection-allowlists/${instanceId}`, { signal })).data : skipToken,
    retry: false, gcTime: 0, refetchOnWindowFocus: false,
  })
}

export function useCollectImport() {
  return useMutation({
    mutationFn: async ({ instanceId, revision }: CollectionAllowlist) => {
      const { data } = await api.post<{ collectionId: string; state: string }>('/gitops/collections', {
        instanceIds: [instanceId], allowlistRevision: revision,
      }, { timeout: 120_000 })
      const result = await api.get<Collection>(`/gitops/collections/${encodeURIComponent(data.collectionId)}`)
      if (result.data.id !== data.collectionId) throw new Error('COLLECTION_INVALID')
      return result.data
    },
    gcTime: 0,
  })
}

export function useDriftList(params: DriftFilters) {
  const scope = useImportScope()
  return useQuery({
    queryKey: [...driftKey, scope, params],
    queryFn: async ({ signal }) => (await api.get<{ items: DriftItem[]; nextCursor: string | null }>(DRIFT, { params, signal })).data,
    // 控制面按当前连接代次及样本时效降级；列表不能一直展示进入页面时的旧结论。
    retry: false, gcTime: 0, staleTime: 0, refetchInterval: 15_000,
  })
}

export function useSampleDrift() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => (await api.post<{ instanceId: number }>(`${DRIFT}/${id}/sample`, undefined, { timeout: 120_000 })).data,
    // 离线也会使服务端状态变为未知，失败与成功都必须回读。
    onSettled: () => client.invalidateQueries({ queryKey: driftKey }),
  })
}
