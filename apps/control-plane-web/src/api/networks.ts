import { useQuery, useMutation, useQueryClient, type QueryClient } from '@tanstack/react-query'
import api from '@/api/client'

/** 成员实例按运行状态的计数桶（五态零补齐）。 */
export interface MemberStatusCounts {
  running: number
  stopped: number
  crashed: number
  starting: number
  stopping: number
}

/** 群组（Network 软标签）列表项（对应后端 service.NetworkSummary）。 */
export interface NetworkSummary {
  id: number
  uuid: string
  name: string
  description: string
  memberCount: number
  /** 成员健康计数桶：列表页免详情请求直接渲染健康分布。 */
  memberStatus: MemberStatusCounts
  createdAt: string
}

/** 群组成员实例概要。 */
export interface NetworkMember {
  instanceId: number
  name: string
  role: string
  nodeId: number
  status: string
}

/** 群组详情（含成员）。 */
export interface NetworkDetail {
  id: number
  uuid: string
  name: string
  description: string
  members: NetworkMember[]
}

/** 群组批量操作结果。 */
export interface BatchActionResult {
  action: string
  total: number
  succeeded: number
  failed: number
  results: { instanceId: number; ok: boolean; error?: string }[]
}

/** 群组列表。 */
export function useNetworks() {
  return useQuery({
    queryKey: ['networks'],
    queryFn: async () => {
      const { data } = await api.get<NetworkSummary[]>('/networks')
      return data
    },
  })
}

/** 群组详情（含成员）。 */
export function useNetwork(id: number) {
  return useQuery({
    queryKey: ['networks', id],
    queryFn: async () => {
      const { data } = await api.get<NetworkDetail>(`/networks/${id}`)
      return data
    },
    enabled: !!id,
  })
}

/** 群组成员与名称也用于常驻侧栏。仅刷新受该群组成员变化影响的实例查询。 */
async function invalidateNetworkViews(qc: QueryClient, membershipId?: number) {
  const updates = [
    qc.invalidateQueries({ queryKey: ['networks'] }),
    qc.invalidateQueries({ queryKey: ['topology'] }),
  ]
  if (membershipId !== undefined) {
    updates.push(qc.invalidateQueries({
      queryKey: ['instances'],
      predicate: ({ queryKey }) => queryKey.some((part) =>
        typeof part === 'object' && part !== null && 'networkId' in part && part.networkId === membershipId,
      ),
    }))
  }
  await Promise.all(updates)
}

/** 创建群组。 */
export function useCreateNetwork() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; description?: string }) =>
      api.post<NetworkSummary>('/networks', body),
    onSuccess: () => invalidateNetworkViews(qc),
  })
}

/** 重命名/改描述。 */
export function useUpdateNetwork(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name?: string; description?: string }) =>
      api.patch<NetworkDetail>(`/networks/${id}`, body),
    onSuccess: () => invalidateNetworkViews(qc),
  })
}

/** 删除群组（不影响成员实例与注册关系）。 */
export function useDeleteNetwork() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/networks/${id}`),
    onSuccess: (_, id) => invalidateNetworkViews(qc, id),
  })
}

/** 批量加入成员。 */
export function useAddNetworkMembers(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (instanceIds: number[]) =>
      api.post(`/networks/${id}/members`, { instanceIds }),
    onSuccess: () => invalidateNetworkViews(qc, id),
  })
}

/** 移除成员。 */
export function useRemoveNetworkMember(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (instanceId: number) => api.delete(`/networks/${id}/members/${instanceId}`),
    onSuccess: () => invalidateNetworkViews(qc, id),
  })
}

/** 群组成员批量启停（按标签批量运维）。 */
export function useNetworkAction(id: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (action: 'start' | 'stop' | 'restart') =>
      api.post<BatchActionResult>(`/networks/${id}/actions`, { action }).then((r) => r.data),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['instances'] })
      qc.invalidateQueries({ queryKey: ['networks', id] })
    },
  })
}
