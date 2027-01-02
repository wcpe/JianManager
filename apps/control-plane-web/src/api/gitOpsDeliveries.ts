import { useAuthStore } from '@/stores/auth'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'
import type { JarLock, RuntimeFacts } from './gitOpsJars'
import { newUUID } from '@/lib/shared/uuid'

export type GitOpsDeliveryState =
  | 'pending'
  | 'awaiting_approval'
  | 'approved'
  | 'preparing'
  | 'applying'
  | 'paused'
  | 'succeeded'
  | 'failed'
  | 'cancelled'
export type GitOpsDeliveryTargetState =
  | 'pending'
  | 'prepared'
  | 'applied'
  | 'readback_ok'
  | 'activated'
  | 'failed'
  | 'skipped'
export type GitOpsDeliveryStepState = 'pending' | 'running' | 'succeeded' | 'failed' | 'skipped'

export interface DeliveryVerification extends RuntimeFacts {
  kind: 'historical_readback' | 'superseded' | 'runtime_verified'
  checkedAt: string
  manifestDigest: string
  targetCount: number
  fileCount: number
  evidenceBatches?: number[]
  evidenceRestricted?: boolean
  generation?: string
  processStartedAt?: string
}

export interface GitOpsDeliveryBatch extends JarLock {
  verification?: DeliveryVerification
  manifestDigest?: string
  jarReceipt?: string
  jarPlugin?: string
  jarVersion?: string
  jarSha256?: string
  id: number
  uuid: string
  manifestId: string
  mode: 'auto' | 'approval' | string
  state: GitOpsDeliveryState | string
  idempotencyKey?: string
  approvalId?: number | null
  taskId?: string
  pauseReason?: string
  resumeMode?: 'retry_failed' | 'skip_failed' | string
  createdBy: number
  createdAt: string
  updatedAt: string
}

export interface GitOpsDeliveryTarget {
  servingConfirmed?: boolean
  id: number
  batchId: number
  targetId: number
  state: GitOpsDeliveryTargetState | string
  expectedDigest?: string
  appliedDigest?: string
  currentStep?: string
  retryCount: number
  lastError?: string
  createdAt: string
  updatedAt: string
}

export interface GitOpsDeliveryStep {
  id: number
  targetId: number
  name: string
  state: GitOpsDeliveryStepState | string
  attempt: number
  errorCode?: string
  error?: string
  receipt?: string
  startedAt?: string | null
  finishedAt?: string | null
  createdAt: string
  updatedAt: string
}

export interface GitOpsDeliveryEvent {
  id?: number | string
  type?: string
  action?: string
  kind?: string
  message?: string
  actorId?: number
  createdAt?: string
  timestamp?: string
  [key: string]: unknown
}

export interface ReclaimPreview {
  previewId: string
  manifestId: string
  targetId: number
  eligible: boolean
  reason?: string
}

export interface ReclaimRun {
  previewId: string
  confirmed: boolean
  idempotencyKey: string
  createdBy: number
  status: string
  acceptedAt?: string
}

interface Items<T> { items: T[]; total?: number; nextCursor?: string | null }

const ROOT = '/gitops/deliveries'
const KEY = ['gitops-deliveries'] as const

export function useGitOpsDeliveries(params: { state?: string; manifestId?: string; page?: number; pageSize?: number } = {}) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: [...KEY, 'list', params, viewer],
    queryFn: async () => {
      const { data } = await api.get<Items<GitOpsDeliveryBatch>>(ROOT, { params })
      return { items: data.items ?? [], total: data.total ?? 0 }
    },
  })
}

export function useGitOpsDelivery(id: number | null) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: [...KEY, id, viewer],
    enabled: id != null,
    queryFn: async () => (await api.get<GitOpsDeliveryBatch>(`${ROOT}/${id}`)).data,
    refetchInterval: (query) => {
      const state = query.state.data?.state
      if (state === 'succeeded' && !query.state.data?.verification) return 15000
      return state === 'pending' || state === 'approved' || state === 'awaiting_approval' || state === 'preparing' || state === 'applying' ? 3000 : false
    },
  })
}

export function useGitOpsDeliveryTargets(id: number | null, params: { state?: string; page?: number; pageSize?: number } = {}) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: [...KEY, id, 'targets', params, viewer],
    enabled: id != null,
    queryFn: async () => {
      const { data } = await api.get<Items<GitOpsDeliveryTarget>>(`${ROOT}/${id}/targets`, { params })
      return { items: data.items ?? [], total: data.total ?? 0 }
    },
  })
}

export function useGitOpsDeliverySteps(id: number | null, targetId?: number) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: [...KEY, id, 'steps', targetId, viewer],
    enabled: id != null,
    queryFn: async () => {
      const { data } = await api.get<Items<GitOpsDeliveryStep>>(`${ROOT}/${id}/steps`, {
        params: targetId ? { targetId } : undefined,
      })
      return data.items ?? []
    },
  })
}

export function useGitOpsDeliveryEvents(id: number | null, cursor?: string | null) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: [...KEY, id, 'events', cursor, viewer],
    enabled: id != null,
    queryFn: async () => {
      const { data } = await api.get<Items<GitOpsDeliveryEvent>>(`${ROOT}/${id}/events`, {
        params: cursor ? { cursor } : undefined,
      })
      return { items: data.items ?? [], nextCursor: data.nextCursor ?? null }
    },
  })
}

function useDeliveryMutation<TInput, TOutput>(mutationFn: (input: TInput) => Promise<TOutput>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn,
    onSettled: (_data, _error, input) => {
      void qc.invalidateQueries({ queryKey: KEY })
      void qc.invalidateQueries({ queryKey: ['inbox'] })
      const id = typeof input === 'object' && input !== null && 'id' in input ? Number((input as { id: number }).id) : undefined
      if (id) void qc.invalidateQueries({ queryKey: [...KEY, id] })
    },
  })
}

export function useCreateGitOpsDelivery() {
  return useDeliveryMutation(async (input: JarLock & { manifestId: string; targetIds: number[]; mode: 'auto' | 'approval'; idempotencyKey?: string }) => {
    const { data } = await api.post<GitOpsDeliveryBatch>(ROOT, { ...input, idempotencyKey: input.idempotencyKey ?? newUUID() })
    return data
  })
}

export function useApproveGitOpsDelivery() {
  return useDeliveryMutation(async ({ id, revision, comment }: { id: number; revision: number; comment: string }) => {
    const { data } = await api.post(`${ROOT}/${id}/approve`, { revision, comment })
    return data
  })
}

export function usePauseGitOpsDelivery() {
  return useDeliveryMutation(async ({ id, reason }: { id: number; reason: string }) => {
    const { data } = await api.post<GitOpsDeliveryBatch>(`${ROOT}/${id}/pause`, { reason })
    return data
  })
}

export function useResumeGitOpsDelivery() {
  return useDeliveryMutation(async ({ id, mode }: { id: number; mode: 'retry_failed' | 'skip_failed' }) => {
    const { data } = await api.post<GitOpsDeliveryBatch>(`${ROOT}/${id}/resume`, { mode, idempotencyKey: newUUID() })
    return data
  })
}

export function useReclaimPreview() {
  return useMutation({
    mutationFn: async (input: { manifestId: string; targetId: number }) =>
      (await api.post<ReclaimPreview>('/gitops/reclaims/preview', input, {
        validateStatus: status => status === 200 || status === 422,
      })).data,
  })
}

export function useConfirmReclaim() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (input: { previewId: string }) =>
      (await api.post<ReclaimRun>('/gitops/reclaims', { ...input, confirm: 'confirm', idempotencyKey: newUUID() })).data,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: KEY })
      void qc.invalidateQueries({ queryKey: ['inbox'] })
    },
  })
}

export const deliveryStateLabelKey: Record<string, string> = {
  pending: 'pending', awaiting_approval: 'awaitingApproval', approved: 'approved', preparing: 'preparing',
  applying: 'applying', paused: 'paused', succeeded: 'succeeded', failed: 'failed', cancelled: 'cancelled',
}
export const targetStateLabelKey: Record<string, string> = {
  pending: 'pending', prepared: 'prepared', applied: 'applied', readback_ok: 'readbackOk', activated: 'activated',
  failed: 'failed', skipped: 'skipped',
}
export const stepStateLabelKey: Record<string, string> = {
  pending: 'pending', running: 'running', succeeded: 'succeeded', failed: 'failed', skipped: 'skipped',
}
