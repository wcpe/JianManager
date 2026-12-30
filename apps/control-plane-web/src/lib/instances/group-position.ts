import type { InstanceGroupNode } from './instance-group'
import { subtreeGroupIds } from './instance-group-tree'

export type GroupPosition = { id: number; beforeId: number } | { id: number; parentId: number | null }
export type DropEdge = 'before' | 'inside' | 'after'

function siblings(groups: InstanceGroupNode[], group: InstanceGroupNode) {
  return groups.filter((row) => row.parentId === group.parentId).sort((a, b) => a.sort - b.sort || a.id - b.id)
}

/** 以完整同级列表计算位置，不能用搜索后或虚拟窗口内的索引。 */
export function groupPosition(
  groups: InstanceGroupNode[], id: number, targetId: number | null, edge: DropEdge,
): GroupPosition | null {
  const source = groups.find((row) => row.id === id)
  const target = groups.find((row) => row.id === targetId)
  if (!source || id === targetId || (targetId !== null && !target)) return null
  if (edge === 'inside') {
    if (targetId === source.parentId || (targetId !== null && subtreeGroupIds(groups, id).includes(targetId))) return null
    return { id, parentId: targetId }
  }
  if (!target || target.parentId !== source.parentId) return null
  const order = siblings(groups, source)
  const from = order.indexOf(source)
  const to = order.indexOf(target) + (edge === 'after' ? 1 : 0)
  if (to === from || to === from + 1) return null
  return { id, beforeId: order[to]?.id ?? 0 }
}

export function shiftGroup(groups: InstanceGroupNode[], id: number, delta: -1 | 1) {
  const source = groups.find((row) => row.id === id)
  if (!source) return null
  const order = siblings(groups, source)
  const target = order[order.indexOf(source) + delta]
  return target ? groupPosition(groups, id, target.id, delta < 0 ? 'before' : 'after') : null
}
