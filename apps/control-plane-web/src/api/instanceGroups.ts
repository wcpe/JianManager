import { useQuery, useMutation, useQueryClient, type QueryClient } from '@tanstack/react-query'
import api from '@/api/client'

import type { InstanceGroupNode } from '@/lib/instances/instance-group'

/** 
 * 实例组织分组树节点（对应后端 service.InstanceGroupNodeView）。
 * 扁平节点列表，前端据 parentId 重建层级；instanceCount 为「子树聚合去重」实例数。
 * 与用户组（RBAC）、网络群组（部署）正交——纯组织归类。
 *
 * 契约已回迁应用侧（受控视图与纯逻辑共用）；此处原样再导出，调用点无需改动。
 */
export type { InstanceGroupNode } from '@/lib/instances/instance-group'

/** 分组成员实例概要。 */
export interface InstanceGroupMember {
  instanceId: number
  name: string
  role: string
  nodeId: number
  status: string
}

async function refreshGroupMembership(qc: QueryClient) {
  await Promise.all([
    qc.invalidateQueries({ queryKey: ['instanceGroups'] }),
    qc.invalidateQueries({ queryKey: ['instances'], predicate: ({ queryKey }) =>
      ['search', 'aggregate', 'filter-options'].includes(String(queryKey[1])) &&
      Boolean((queryKey[2] as { instanceGroupId?: number } | undefined)?.instanceGroupId) }),
  ])
}

/** 分组树（扁平节点列表）。`enabled=false` 时挂起（按需预取）。 */
export function useInstanceGroups(options: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: ['instanceGroups'],
    queryFn: async () => {
      const { data } = await api.get<InstanceGroupNode[]>('/instance-groups')
      return data
    },
    enabled: options.enabled ?? true,
  })
}

/** 
 * 某分组「子树（含自身及后代）去重」的实例 ID 集合，供「按组筛选」与右列表共用。
 * 仅在选中某组时启用（groupId>0）。
 */
export function useInstanceGroupSubtree(groupId: number | null) {
  return useQuery({
    queryKey: ['instanceGroups', 'subtree', groupId],
    queryFn: async () => {
      const { data } = await api.get<{ instanceIds: number[] }>(
        `/instance-groups/${groupId}/instances`,
      )
      return data.instanceIds
    },
    enabled: groupId != null && groupId > 0,
  })
}

/** 创建分组（parentId 省略=根分组）。 */
export function useCreateInstanceGroup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; parentId?: number | null }) =>
      api.post<InstanceGroupNode>('/instance-groups', body).then((r) => r.data),
    onSuccess: () => refreshGroupMembership(qc),
  })
}

/** 
 * 改名 / 移动父（防环）/ 设置或清除标记。
 * name/marker 省略=不改；marker 空串=清除标记。
 * parentId 省略=不改父；null=移到根；数字=移到该父下。
 */
export function useUpdateInstanceGroup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: {
      id: number
      name?: string
      parentId?: number | null
      /** 分组标记（短标识/颜色键）；空串表示清除。 */
      marker?: string
      beforeId?: number
    }) => api.put<InstanceGroupNode>(`/instance-groups/${id}`, body).then((r) => r.data),
    onSuccess: () => refreshGroupMembership(qc),
  })
}

/** 分组归并结果摘要（源组成员/子组并入目标组后源组删除）。 */
export interface InstanceGroupMergeResult {
  sourceGroupId: number
  targetGroupId: number
  movedMembers: number
  duplicateMembers: number
  movedChildren: number
}

/**
 * 把源分组整体合并进目标分组（源直接成员并入、子组改挂、源组删除）。
 * 源与目标都不能位于对方子树内（前端先防环，后端再校验）。
 */
export function useMergeInstanceGroups() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, targetGroupId }: { id: number; targetGroupId: number }) =>
      api
        .post<InstanceGroupMergeResult>(`/instance-groups/${id}/merge`, { targetGroupId })
        .then((r) => r.data),
    onSuccess: () => refreshGroupMembership(qc),
  })
}

/** 删除分组（非空被后端拒删）。 */
export function useDeleteInstanceGroup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/instance-groups/${id}`),
    // 只能删除空组，其他组的子树成员没有变化。此刻仍挂载的旧成员查询会打到已删除的分组。
    onSuccess: () => qc.invalidateQueries({ queryKey: ['instanceGroups'], exact: true }),
  })
}

/** 批量将实例加入分组（幂等）。 */
export function useAddInstanceGroupMembers() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, instanceIds }: { id: number; instanceIds: number[] }) =>
      api
        .post<{ added: number; members: InstanceGroupMember[] }>(
          `/instance-groups/${id}/members`,
          { instanceIds },
        )
        .then((r) => r.data),
    onSuccess: () => refreshGroupMembership(qc),
  })
}

/** 批量从分组移除实例（不影响实例本身）。 */
export function useRemoveInstanceGroupMembers() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, instanceIds }: { id: number; instanceIds: number[] }) =>
      api.delete(`/instance-groups/${id}/members`, { data: { instanceIds } }),
    onSuccess: () => refreshGroupMembership(qc),
  })
}
