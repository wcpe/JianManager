import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError, type AxiosResponse } from 'axios'
import { useAuthStore } from '@/stores/auth'
import api from './client'
import { sourceErrorCode } from './gitHubSource'

export interface GitOpsWorkspace {
  id: number
  sourceId: number
  sourceRevision: number
  ownerId: number
  branch: string
  branchPending: boolean
  headCommit: string
  headTree: string
  baseCommit: string
  baseTree: string
  rebaseCommit?: string
  state: 'ready' | 'dirty' | 'conflict'
  revision: number
  createdAt: string
  updatedAt: string
}

interface TextRevision { path: string; content: string; revision: number }
export interface GitOpsWorkspaceFile extends TextRevision {
  id: number
  workspaceId: number
  baseExists: boolean
  staged: boolean
}
export interface GitOpsConflict extends TextRevision { baseContent: string; ours: string; theirs: string; resolved: boolean }
export interface GitOpsCommit { commit: string; parent: string; tree: string; committedAt: string }
export interface GitOpsCommitReceipt extends Omit<GitOpsCommit, 'committedAt'> {
  authorId: number
  revision: number
  createdAt: string
}
export interface GitOpsDifference {
  path: string
  kind: 'added' | 'modified' | 'deleted'
  before: string
  after: string
  staged: boolean
}
interface DiffSummary { changed: number; staged: number; unstaged: number; items: GitOpsDifference[] }
export interface GitOpsBaseline extends TextRevision {
  id: number
  sourceId: number
  ownerId: number
  environment: string
  type: string
}
export interface EffectiveConfigItem {
  baselineId: number
  revision: number
  overrideRevision: number
  type: string
  path: string
  valueMasked: string
  source: 'baseline' | 'instance_override'
  affectedInstances: number[]
}
export interface SecretPreflight { targetIds: number[]; references: Array<{ name: string; available: boolean }> }
interface Items<T> { items: T[] }

const WORKSPACES = '/gitops/workspaces'
const BASELINES = '/gitops/baselines'
const REMOTE_TIMEOUT = 120_000
const workspaceErrors = new Set([
  'INVALID_PATH', 'INVALID_REFERENCE', 'WORKSPACE_BUSY', 'REVISION_CONFLICT', 'BRANCH_PROTECTED',
  'MERGE_CONFLICT', 'GIT_PROVIDER_UNAVAILABLE',
])

/** 只匹配可信错误码，不把上游请求正文或密钥带到界面。 */
export function workspaceErrorCode(error: unknown) {
  const code = isAxiosError(error) && error.response?.status !== 403 && error.response?.status !== 401
    ? error.response?.data?.error : null
  return typeof code === 'string' && workspaceErrors.has(code) ? code : sourceErrorCode(error)
}

/** 身份单独分区，退出页面即回收编辑内容；所有查询由切换工作区或注销触发取消。 */
export function useWorkspaceKey() {
  const owner = useAuthStore(s => s.claimsUserId)
  return ['gitops', 'workspaces', owner] as const
}

function useWorkspaceQuery<T>(path: string, params?: object, enabled = true) {
  const key = useWorkspaceKey()
  return useQuery({
    queryKey: [...key, path, params], enabled, retry: false, gcTime: 0, staleTime: 0,
    // 编辑时只接受明确刷新或写操作回读，切回窗口或重连不应替换正在处理的草稿。
    refetchOnWindowFocus: false, refetchOnReconnect: false,
    queryFn: async ({ signal }) => (await api.get<T>(path, { signal, params, timeout: REMOTE_TIMEOUT })).data,
  })
}

export function useGitOpsWorkspaces(page = 1) {
  return useWorkspaceQuery<Items<GitOpsWorkspace> & { total: number }>(WORKSPACES, { page, pageSize: 50 })
}
export function useGitOpsWorkspace(id: number) {
  return useWorkspaceQuery<GitOpsWorkspace>(`${WORKSPACES}/${id}`, undefined, id > 0)
}
export function useGitOpsWorkspaceFiles(id: number) {
  return useWorkspaceQuery<Items<GitOpsWorkspaceFile> & { nextCursor: string | null }>(`${WORKSPACES}/${id}/files`)
}
export function useGitOpsDiff(id: number, range?: { base: string; target: string }) {
  return useWorkspaceQuery<DiffSummary>(`${WORKSPACES}/${id}/diff`, range)
}
export function useGitOpsBranches(id: number, page: number) {
  return useWorkspaceQuery<{ branches: string[]; hasMore: boolean }>(`${WORKSPACES}/${id}/branches`, { page })
}
export function useGitOpsHistory(id: number, commit?: string) {
  return useWorkspaceQuery<Items<GitOpsCommit>>(`${WORKSPACES}/${id}/history`, { commit, limit: 30 })
}
export function useGitOpsConflicts(id: number) {
  return useWorkspaceQuery<Items<GitOpsConflict>>(`${WORKSPACES}/${id}/conflicts`)
}
export function useGitOpsBaselines(environment?: string, type?: string) {
  return useWorkspaceQuery<Items<GitOpsBaseline>>(BASELINES, { environment, type })
}
export function useEffectiveConfig(params: { environment: string; type: string; path: string; instanceId?: number }) {
  return useWorkspaceQuery<Items<EffectiveConfigItem>>('/gitops/effective-config', params)
}

/** 写接口同步返回最终回执，不能把任务受理、空响应或前端页面当成已经成功的 Git 操作。 */
async function receipt<T>(request: Promise<AxiosResponse<T>>, status = 200): Promise<T> {
  const response = await request
  if (response.status !== status || (status !== 204 && (!response.data || typeof response.data !== 'object' ||
    Array.isArray(response.data) || 'taskId' in response.data || 'accepted' in response.data || 'error' in response.data))) {
    throw new Error('INVALID_RESPONSE')
  }
  return response.data
}

function useWorkspaceMutation<Input, Output>(mutationFn: (input: Input) => Promise<Output>) {
  const key = useWorkspaceKey()
  const client = useQueryClient()
  return useMutation({
    mutationKey: key, mutationFn, retry: false, gcTime: 0,
    // 文件、修订、暂存和变基状态相互关联，以控制面回读为准，不在浏览器推算新版本。
    onSuccess: () => client.invalidateQueries({ queryKey: key }),
  })
}

export function useWorkspaceBusy() {
  return useIsMutating({ mutationKey: useWorkspaceKey() }) > 0
}

const objectId = /^[0-9a-f]{40}$/i

async function workspaceReceipt(request: Promise<AxiosResponse<GitOpsWorkspace>>, status: number, id?: number) {
  const ws = await receipt(request, status)
  if (!Number.isSafeInteger(ws.id) || ws.id <= 0 || (id !== undefined && ws.id !== id) ||
    !objectId.test(ws.headCommit) || !['ready', 'dirty', 'conflict'].includes(ws.state)) throw new Error('INVALID_RESPONSE')
  return ws
}

export function useCreateGitOpsWorkspace() {
  return useWorkspaceMutation((branch: string) => workspaceReceipt(api.post<GitOpsWorkspace>(WORKSPACES,
    { sourceId: 1, branch }, { timeout: REMOTE_TIMEOUT }), 201))
}

export function useSaveGitOpsWorkspaceFile(id: number) {
  return useWorkspaceMutation(({ path, content, revision }: TextRevision) => {
    // 每一段独立编码；在 URL 规范化前拒绝路径越界和空段。
    if (!validConfigPath(path)) throw new Error('INVALID_PATH')
    const name = path.split('/').map(encodeURIComponent).join('/')
    return receipt(api.put<GitOpsWorkspaceFile>(`${WORKSPACES}/${id}/files/${name}`, { content, revision }))
  })
}

export function useGitOpsSelection(id: number) {
  return useWorkspaceMutation(({ action, paths }: { action: 'stage' | 'unstage' | 'discard'; paths: string[] }) =>
    receipt(api.post<DiffSummary>(`${WORKSPACES}/${id}/${action}`, action === 'discard' ? { paths, confirm: true } : { paths })))
}

export function useGitOpsCommit(id: number) {
  return useWorkspaceMutation(async (input: { message: string; expectedHead: string }) => {
    const commit = await receipt(api.post<GitOpsCommitReceipt>(`${WORKSPACES}/${id}/commits`, input, { timeout: REMOTE_TIMEOUT }), 201)
    if (!objectId.test(commit.commit) || commit.parent !== input.expectedHead) throw new Error('INVALID_RESPONSE')
    return commit
  })
}

type BranchOperation =
  | { action: 'checkout'; input: { branch: string } | { commit: string } }
  | { action: 'branches'; input: { branch: string } }
  | { action: 'push'; input: { expectedHead: string } }
  | { action: 'rebase' | 'rebase/cancel'; input?: never }

export function useBranchOperation(id: number) {
  return useWorkspaceMutation(async ({ action, input }: BranchOperation) => {
    const request = api.post<GitOpsWorkspace>(`${WORKSPACES}/${id}/${action}`, input ?? {}, { timeout: REMOTE_TIMEOUT })
    const ws = await workspaceReceipt(request, action === 'branches' ? 201 : 200, id)
    if (action === 'push' && (ws.baseCommit !== input.expectedHead || ws.headCommit !== input.expectedHead || ws.branchPending)) {
      throw new Error('INVALID_RESPONSE')
    }
    return ws
  })
}

export function useResolveConflict(id: number) {
  return useWorkspaceMutation((input: TextRevision) => receipt(api.post<GitOpsConflict>(`${WORKSPACES}/${id}/conflicts/resolve`, input)))
}

export function useSaveBaseline() {
  return useWorkspaceMutation(({ id, ...input }: Omit<GitOpsBaseline, 'sourceId' | 'ownerId'>) =>
    receipt(api.put<GitOpsBaseline>(`${BASELINES}/${id}`, { ...input, sourceId: 1 })))
}

export function useOverride(baselineId: number, instanceId: number) {
  const path = `${BASELINES}/${baselineId}/overrides/${instanceId}`
  return useWorkspaceMutation<TextRevision | Omit<TextRevision, 'content'>, TextRevision | void>(input => 'content' in input
    ? receipt(api.put<TextRevision>(path, input))
    : receipt(api.delete<void>(path, { data: input }), 204))
}

export function useSecretPreflight() {
  return useMutation({
    retry: false, gcTime: 0,
    mutationFn: async (input: { references: string[]; targetIds: number[] }) => {
      const result = await receipt(api.post<SecretPreflight>('/gitops/secrets/preflight', input))
      // 空结果、缺项或目标错位不得显示为检查通过，也不显示未请求的名称。
      if (result.references?.length !== input.references.length || result.targetIds?.length !== input.targetIds.length ||
        input.targetIds.some((id, i) => result.targetIds[i] !== id) ||
        input.references.some((name, i) => result.references[i]?.name !== name || typeof result.references[i]?.available !== 'boolean')) {
        throw new Error('INVALID_RESPONSE')
      }
      return result
    },
  })
}

export function validConfigPath(path: string) {
  return /\.(properties|ya?ml|toml|json|conf|txt|ini)$/i.test(path) && !/[\\:*?"<>|]/.test(path) &&
    path.split('/').every(part => part && !part.startsWith('.') && !part.endsWith('.') && part.trim() === part)
}

const managedReference = /\$\{JM_GITOPS_VALUE_[A-Z0-9_]{1,239}\}/g

export function maskReferences(text: string) {
  return text.replace(managedReference, '***')
}

/** 与控制面受管文本约束一致，先去除专用引用，拒绝其他插值与明显的敏感赋值。 */
export function validConfigText(text: string) {
  const rest = text.replace(managedReference, '')
  return !/\$\{|JM_GITOPS_|-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(rest) &&
    !/(password|passwd|pwd|secret|token|(?:private|api|access)[._-]?key|credentials?|authorization)["']?[ \t]*[:=][ \t]*["']?[^ \t\r\n"'#;,}\]]/i.test(rest)
}

interface ReviewStatus {
  head: string; base: string; number: number; branch: string; target: string
  changed: Array<{path: string; before: string; after: string}>
  approved: boolean; changesRequested: boolean; checks: number; passing: number
  ready: boolean; merged?: string; observed: boolean
}

export type ReviewAction = 'read' | 'create' | 'approve' | 'request-changes' | 'merge'

export function useWorkspaceReview(ws: GitOpsWorkspace) {
  return useWorkspaceMutation(async (input: {
    action: ReviewAction; expectedBase?: string; number?: number; title?: string; note?: string
  }) => {
    const { action, ...body } = input
    const status = await receipt(api.post<ReviewStatus>(`${WORKSPACES}/${ws.id}/review/${action}`,
      { ...body, expectedHead: ws.headCommit }, { timeout: REMOTE_TIMEOUT }))
    if (status.head !== ws.headCommit || status.branch !== ws.branch || !objectId.test(status.base) ||
      !status.changed?.length || (action === 'merge' && !objectId.test(status.merged ?? ''))) throw new Error('INVALID_RESPONSE')
    return status
  })
}
