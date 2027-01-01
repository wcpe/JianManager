import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'
import type { DeliveryScope } from './gitOpsJars'
import { useAuthStore } from '@/stores/auth'

/** 
 * 平台审批中心。
 *
 * 状态机是 7 态而不是「批准/驳回」两态：pending 可被决策，决策后进入
 * executing → succeeded / failed，另有 withdrawn / rejected / expired 三条终止路径。
 * 前端**不自己推导**可执行操作，而是按 status 判定 —— 否则会给出后端必然拒绝的按钮。
 */
export type ApprovalStatus =
  | 'pending'
  | 'withdrawn'
  | 'rejected'
  | 'expired'
  | 'executing'
  | 'succeeded'
  | 'failed'

export function approvalStatusLabel(t: (k: string) => string, status: string): string {
  const known = ['pending', 'withdrawn', 'rejected', 'expired', 'executing', 'succeeded', 'failed']
  if (!known.includes(status)) return status
  const key = `approvals.status${status.charAt(0).toUpperCase()}${status.slice(1)}`
  return t(key)
}

export interface ApprovalTicketInfo {
  id: number
  uuid: string
  applicantUserId: number
  applicantKind: string
  action: string
  targetType: string
  targetId: string
  payloadHash?: string
  delivery?: DeliveryScope
  payloadFrozen?: string
  evidence?: string
  reason: string
  status: ApprovalStatus
  idempotencyKey?: string
  decidedByUserId?: number
  decidedAt?: string
  consumedAt?: string
  expiresAt: string
  failureReason?: string
  createdAt: string
  updatedAt: string
}

/** 
 * 待审/已决策列表。
 *
 * 默认只拉 pending —— 审批台的日常用法是「清空待办」，把全部历史混进来会淹没待办。
 *
 * `status` 传 'all' 表示不过滤状态，由服务端归一（缺省 pending / 'all' 不加条件）。
 * 这个语义必须由服务端兑现：缺省值 pending 与「不过滤」若共用一个参数，
 * 前端无论传什么都表达不出「全部」，只会拿到一张空列表。
 */
export function useApprovals(status = 'pending', limit = 50, selected?: number, enabled = true) {
  const own = status === 'mine'
  const userId = useAuthStore((s) => s.claimsUserId)
  return useQuery({
    queryKey: ['approvals', userId, status, limit, selected],
    enabled,
    refetchInterval: ({ state }) => state.data?.some((t) => t.status === 'pending' || t.status === 'executing') ? 15_000 : false,
    queryFn: async () => {
      if (selected !== undefined) {
        if (!Number.isSafeInteger(selected) || selected <= 0) return []
        const path = own ? '/approvals/own/' : '/approvals/'
        const { data } = await api.get<ApprovalTicketInfo>(path + selected)
        if (data.id !== selected) throw new Error('APPROVAL_CHANGED')
        return [data]
      }
      // 申请人接口按登录身份过滤，省略 status 才能看到包括执行结果在内的全部状态。
      const { data } = await api.get<{ items: ApprovalTicketInfo[] }>(own ? '/approvals/own' : '/approvals', {
        params: own ? { limit } : { status, limit },
      })
      return data.items ?? []
    },
  })
}

export function useApproval(id: number | null) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: ['approval', id, viewer],
    enabled: id != null,
    queryFn: async () => {
      const { data } = await api.get<ApprovalTicketInfo>(`/approvals/${id}`)
      return data
    },
  })
}

/** 
 * 批准。
 *
 * 批准是**触发真实副作用**的动作（停实例、删文件…），所以不做乐观更新：
 * 只有服务端确认执行结果后才刷新列表，否则界面会先显示「已批准」再回退。
 */
export function useApproveApproval() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { data } = await api.post(`/approvals/${id}/approve`)
      return data
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['approvals'] })
      void qc.invalidateQueries({ queryKey: ['approval'] })
    },
  })
}

export function useRejectApproval() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, note }: { id: number; note?: string }) => {
      const { data } = await api.post(`/approvals/${id}/reject`, { note })
      return data
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['approvals'] })
      void qc.invalidateQueries({ queryKey: ['approval'] })
    },
  })
}

/** 撤回与决策并发时只读回本人票据，不重试写操作。 */
export function useWithdrawApproval() {
  const qc = useQueryClient()
  return useMutation({
    retry: false,
    mutationFn: async (id: number) => {
      const path = `/approvals/own/${id}`
      try {
        const { data } = await api.post<ApprovalTicketInfo>(`${path}/withdraw`)
        return { ticket: data, withdrawn: true }
      } catch (e) {
        const status = (e as { response?: { status?: number } })?.response?.status
        if (status !== 409 && status !== 410) throw e
        const { data } = await api.get<ApprovalTicketInfo>(path)
        return { ticket: data, withdrawn: false }
      }
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['approvals'] })
      void qc.invalidateQueries({ queryKey: ['approval'] })
    },
  })
}

/** 
 * 状态 → Badge 变体（对应 `@jianmanager/ui` 的 chip-* 语义变体）。
 *
 * 整个 7 态里只有 succeeded 是阳性；pending/executing 是「进行中」，用 idle 而非 ok ——
 * 把待审批画成绿色会让人误以为已经通过。未知状态回落 neutral，不静默当成阳性。
 */
export function approvalStatusVariant(
  status: string,
): 'chip-ok' | 'chip-bad' | 'chip-idle' | 'chip-neutral' {
  switch (status) {
    case 'succeeded':
      return 'chip-ok'
    case 'rejected':
    case 'expired':
    case 'failed':
      return 'chip-bad'
    case 'pending':
    case 'executing':
      return 'chip-idle'
    default:
      return 'chip-neutral'
  }
}
