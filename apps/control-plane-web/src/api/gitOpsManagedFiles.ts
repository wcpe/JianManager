import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import api from './client'

export interface ManagedFile {
  id: number
  instanceId: number
  path: string
  environment: string
  repoPath: string
  batchId: number
  entryId: number
  sourceId: number
  bindingRevision: number
  sourceCommit: string
  sourceTree: string
  expectedHash: string
  createdBy: number
  createdAt: string
}

const managedKey = (instanceId: number) => ['gitops', 'managed-files', instanceId] as const
const MANAGED_ERRORS = new Set(['FORBIDDEN', 'UNAUTHORIZED', 'NOT_FOUND', 'SOURCE_CHANGED', 'WORKER_UNAVAILABLE', 'COLLECTION_IN_PROGRESS', 'ALLOWLIST_VIOLATION', 'INVALID_REQUEST'])

/** 只按固定错误码展示接管失败原因，不暴露控制面或仓库响应正文。 */
export function managedFileErrorCode(error: unknown) {
  const code = isAxiosError(error) ? error.response?.data?.error : error
  return typeof code === 'string' && MANAGED_ERRORS.has(code) ? code : 'UNKNOWN'
}

export function useManagedFiles(instanceId: number | null) {
  return useQuery({
    queryKey: instanceId == null ? ['gitops', 'managed-files', null] : managedKey(instanceId),
    queryFn: async ({ signal }) => (await api.get<{ items: ManagedFile[] }>(`/gitops/managed-files/${instanceId}`, { signal })).data,
    enabled: instanceId != null,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  })
}

export function managedUpdateUncertain(error: unknown) {
  return isAxiosError(error) && (!error.response || error.response.status === 504)
}

export function useAdoptManagedFile() {
  const client = useQueryClient()
  return useMutation({
    retry: false,
    mutationFn: async (input: { instanceId: number; batchId: number; entryId: number; sourceCommit: string; previous?: ManagedFile }) => (
      await api.post<ManagedFile>(`/gitops/managed-files/${input.instanceId}/adopt`, {
        batchId: input.batchId, entryId: input.entryId, sourceCommit: input.sourceCommit,
        ...(input.previous && {
          previousId: input.previous.id, previousEntryId: input.previous.entryId,
          previousCommit: input.previous.sourceCommit, previousHash: input.previous.expectedHash,
        }),
      }, { timeout: 300_000 })
    ).data,
    onSettled: async (_file, _error, input) => {
      await client.invalidateQueries({ queryKey: managedKey(input.instanceId) })
      await client.invalidateQueries({ queryKey: ['gitops', 'drift'] })
    },
  })
}

export function useReleaseManagedFile() {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async (input: { instanceId: number; id: number }) => (
      await api.post<{ id: number; instanceId: number }>(`/gitops/managed-files/${input.instanceId}/release`, { id: input.id })
    ).data,
    onSuccess: async file => {
      await client.invalidateQueries({ queryKey: managedKey(file.instanceId) })
      await client.invalidateQueries({ queryKey: ['gitops', 'drift'] })
    },
  })
}
