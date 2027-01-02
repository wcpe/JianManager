import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAuthStore } from '@/stores/auth'
import api from './client'
import type { JarHistory } from './gitOpsJars'

export interface Manifest {
  id: number
  environment: string
  revision: number
  sourceCommit: string
  sourceTree: string
  artifactLockId: string
  digest: string
  state: string
  createdAt: string
}
export interface ManifestItem {
  id: number
  targetId: number
  path: string
  kind: string
  digest: string
}
export interface RollbackCandidate extends JarHistory {
  createdAt: string
  manifestId: number
  environment: string
  sourceCommit: string
  revision: number
  available: boolean
  targetIds?: number[]
  unavailableReason?: string
  digest?: string
}
export interface RollbackOrder extends JarHistory {
  canSelfReview?: boolean
  id: number
  targetManifestId: number
  targetRevision?: number
  createdBy: number
  approvedBy?: number
  replayManifestId?: number
  deliveryId?: number
  targetIds: number[]
  environment: string
  state: string
  approvalState: string
  failureCode?: string
  createdAt: string
}
export interface RollbackTarget {
  id: number
  instanceId: number
  state: string
  reason?: string
  failureCode?: string
}

export interface ReleaseList<T> { items: T[]; total: number }

const root = '/gitops/'
const prefix = ['gitops', 'release'] as const

export function useReleaseQuery<T>(path: string, params?: Record<string, string | number | undefined>, enabled = true) {
  const user = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: [...prefix, user, path, params],
    enabled,
    retry: false,
    gcTime: 0,
    queryFn: async ({ signal }) => (await api.get<T>(root + path, { params, signal })).data,
  })
}

export function useReleaseAction<T>() {
  const client = useQueryClient()
  return useMutation({
    retry: false,
    mutationFn: async ({ path, body }: { path: string; body?: object }) =>
      (await api.post<T>(root + path, body, { timeout: 300_000 })).data,
    onSettled: () => Promise.all([prefix, ['inbox'], ['approvals'], ['approval'], ['gitops-deliveries'], ['tasks']].map(
      queryKey => client.invalidateQueries({ queryKey }),
    )),
  })
}
