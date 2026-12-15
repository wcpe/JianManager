import { skipToken, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import api from './client'

export interface GitHubBinding {
  revision: number
  owner: string
  repo: string
  branch: string
  enabled: boolean
  pollSeconds: number
  tokenEnv: string
  webhookEnv: string
}

export interface GitHubSource extends GitHubBinding {
  state: 'pending' | 'syncing' | 'ready' | 'error' | 'disabled'
  trigger: 'manual' | 'poll' | 'webhook' | 'binding' | ''
  lastAttemptAt: string | null
  lastSuccessAt: string | null
  retryAt: string | null
  commit: string
  tree: string
  lastErrorCode: string
}

interface BranchQuery extends Pick<GitHubBinding, 'owner' | 'repo' | 'tokenEnv'> {
  page: number
}

const SOURCE = '/gitops/source'
const SOURCE_KEY = ['gitops', 'source'] as const
const ERROR_CODES = new Set([
  'UNAUTHORIZED', 'FORBIDDEN', 'INVALID_REQUEST', 'NOT_FOUND', 'SOURCE_CHANGED', 'SOURCE_DISABLED',
  'PAYLOAD_TOO_LARGE', 'INTERNAL_ERROR', 'REFERENCE_UNAVAILABLE', 'BRANCH_NOT_FOUND', 'GITHUB_UNAVAILABLE',
  'GITHUB_AUTH', 'GITHUB_RATE_LIMITED', 'GITHUB_INVALID_RESPONSE', 'GITHUB_TIMEOUT',
])

/** 仅使用已知错误码匹配本地文案，忽略服务端消息、原始请求及上游响应。 */
export function sourceErrorCode(error: unknown): string {
  let code = error
  if (isAxiosError(error)) {
    if (error.response?.status === 401) return 'UNAUTHORIZED'
    if (error.response?.status === 403) return 'FORBIDDEN'
    if (error.response?.status === 404) return 'NOT_FOUND'
    if (!error.response) return 'NETWORK_ERROR'
    code = error.response.data?.error
  }
  return typeof code === 'string' && ERROR_CODES.has(code) ? code : 'UNKNOWN'
}

/** 只回传绑定字段，保留打开对话框时的修订号，避免覆盖其间其他管理员的修改。 */
export function bindingOf({ revision, owner, repo, branch, enabled, pollSeconds, tokenEnv, webhookEnv }: GitHubBinding): GitHubBinding {
  return { revision, owner, repo, branch, enabled, pollSeconds, tokenEnv, webhookEnv }
}

// 分支长度按 UTF-8 字节计算，控制字符和空格的范围与控制面的 Git 引用校验一致。
function validBranch(branch: string) {
  if (!branch || branch.length > 255 || new TextEncoder().encode(branch).length > 255 || branch === '@' ||
    /\.\.|@\{|[:~^?*[\\]|^-|\.$/.test(branch)) return false
  for (const char of branch) {
    const code = char.charCodeAt(0)
    if (code <= 32 || code === 127) return false
  }
  return branch.split('/').every(part => part && !part.startsWith('.') && !part.endsWith('.lock'))
}

/** 编辑表单和开发模拟共用相同边界，查询分支时只需校验仓库和令牌引用。 */
export function repositoryValidity({ owner, repo, tokenEnv }: Pick<GitHubBinding, 'owner' | 'repo' | 'tokenEnv'>) {
  return {
    ownerOk: /^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$/.test(owner),
    repoOk: /^[A-Za-z0-9_.-]{1,100}$/.test(repo) && repo !== '.' && repo !== '..',
    tokenOk: !tokenEnv || (tokenEnv.length <= 255 && /^JM_GITOPS_TOKEN_[A-Z0-9_]+$/.test(tokenEnv)),
  }
}

export function bindingValidity(binding: GitHubBinding) {
  const { webhookEnv, pollSeconds, branch } = binding
  return {
    ...repositoryValidity(binding),
    webhookOk: !webhookEnv || (webhookEnv.length <= 255 && /^JM_GITOPS_WEBHOOK_[A-Z0-9_]+$/.test(webhookEnv)),
    pollOk: Number.isInteger(pollSeconds) && pollSeconds >= 30 && pollSeconds <= 3600,
    branchOk: validBranch(branch),
  }
}

export function useGitHubSource() {
  return useQuery({
    queryKey: SOURCE_KEY,
    queryFn: async ({ signal }) => (await api.get<GitHubSource | null>(SOURCE, { signal })).data,
    retry: false,
    staleTime: 0,
    // 仅查询控制面记录。同步中加快刷新，其余启用状态低频跟进轮询或推送的结果。
    refetchInterval: ({ state: { data, error } }) => {
      if (!data?.enabled || error) return false
      const wait = data.retryAt ? Date.parse(data.retryAt) - Date.now() : 0
      if (wait > 0) return Math.max(1_000, Math.min(wait, 15_000))
      return data.state === 'pending' || data.state === 'syncing' ? 2_000 : 15_000
    },
  })
}

export function useGitHubBranches(params: BranchQuery | null) {
  return useQuery({
    queryKey: ['gitops', 'branches', params],
    queryFn: params ? async ({ signal }) => (
      // 控制面向上游查询的超时为 15 秒，等待其返回可辨识的超时错误。
      await api.get<{ branches: string[]; hasMore: boolean }>(`${SOURCE}/branches`, { params, signal, timeout: 20_000 })
    ).data : skipToken,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  })
}

export function useSaveGitHubSource() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async (binding: GitHubBinding) => (await api.put<GitHubSource>(SOURCE, bindingOf(binding))).data,
    onSuccess: async (source) => {
      // 切换分支后，较早发起的状态查询不能再把旧分支的成功记录写回缓存。
      await client.cancelQueries({ queryKey: SOURCE_KEY })
      client.setQueryData(SOURCE_KEY, source)
      if (source.enabled) void client.invalidateQueries({ queryKey: SOURCE_KEY })
    },
  })
}

export function useSyncGitHubSource() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async () => (await api.post<{ accepted: true }>(`${SOURCE}/sync`)).data,
    // 受理不等于同步成功，结果与启停状态以控制面回读为准。
    onSettled: () => client.invalidateQueries({ queryKey: SOURCE_KEY }),
  })
}
