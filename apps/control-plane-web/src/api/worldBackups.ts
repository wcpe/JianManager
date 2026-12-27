import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'
import { ACTIVE_TASKS_REFETCH_MS } from '@/api/tasks'
import { isWorldBackupActive, type WorldBackupInput, type WorldBackupPolicy, type WorldBackupRuns } from '@/lib/backups/world-backup'

function root(instanceId: number) {
  return `/instances/${instanceId}/world-backups`
}

export function worldBackupErrorCode(error: unknown) {
  const code = (error as { response?: { data?: { error?: unknown } } })?.response?.data?.error
  return typeof code === 'string' ? code : 'INTERNAL_ERROR'
}

export function useWorldBackupPolicy(instanceId: number, canRead: boolean, admin: boolean) {
  return useQuery({
    // 管理员会拿到密码引用，和普通用户分开缓存。
    queryKey: ['world-backups', instanceId, 'policy', admin],
    queryFn: async () => (await api.get<WorldBackupPolicy | null>(`${root(instanceId)}/policy`)).data,
    enabled: canRead,
    staleTime: 0,
    refetchInterval: (query) => query.state.data?.enabled ? 30_000 : false,
  })
}

export function useWorldBackupRuns(instanceId: number, page: number, enabled: boolean, scheduled: boolean) {
  return useQuery({
    queryKey: ['world-backups', instanceId, 'runs', page],
    queryFn: async () => (await api.get<WorldBackupRuns>(`${root(instanceId)}/runs`, { params: { page, pageSize: 20 } })).data,
    enabled,
    staleTime: 0,
    refetchInterval: (query) => {
      if (query.state.data?.items.some(isWorldBackupActive)) return ACTIVE_TASKS_REFETCH_MS
      return page === 1 && scheduled ? 30_000 : false
    },
  })
}

export function useSaveWorldBackupPolicy(instanceId: number) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async (input: WorldBackupInput) => (await api.put<WorldBackupPolicy>(`${root(instanceId)}/policy`, input)).data,
    onSuccess: async (policy) => {
      const queryKey = ['world-backups', instanceId, 'policy']
      await client.cancelQueries({ queryKey })
      client.setQueryData([...queryKey, true], policy)
      void client.invalidateQueries({ queryKey, refetchType: 'none' })
    },
    onError: (error) => {
      if (worldBackupErrorCode(error) === 'POLICY_CHANGED') {
        void client.invalidateQueries({ queryKey: ['world-backups', instanceId, 'policy'] })
      }
    },
  })
}

export function useStartWorldBackup(instanceId: number) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: async () => (await api.post<{ taskId: string; runId: string }>(`${root(instanceId)}/runs`)).data,
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ['instances', instanceId] })
      void client.invalidateQueries({ queryKey: ['tasks'] })
      return client.invalidateQueries({ queryKey: ['world-backups', instanceId] })
    },
  })
}
