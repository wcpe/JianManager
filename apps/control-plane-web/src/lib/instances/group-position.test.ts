import { describe, it, expect } from 'vitest'
import type { InstanceGroupNode } from './instance-group'
import { groupPosition, shiftGroup } from './group-position'

const rows: InstanceGroupNode[] = [3, 2, 4, 1].map((id) => ({
  id, uuid: 'group-' + id, name: 'group-' + id, parentId: id === 4 ? 2 : null, sort: 0, instanceCount: 0,
}))

describe('同级排序与嵌套共用落点规则', () => {
  it('前插、后插、移至末尾和键盘上下移动使用相同的锚点', () => {
    expect(groupPosition(rows, 3, 1, 'before')).toEqual({ id: 3, beforeId: 1 })
    expect(groupPosition(rows, 1, 2, 'after')).toEqual({ id: 1, beforeId: 3 })
    expect(groupPosition(rows, 1, 3, 'after')).toEqual({ id: 1, beforeId: 0 })
    expect(shiftGroup(rows, 3, -1)).toEqual({ id: 3, beforeId: 2 })
    expect(shiftGroup(rows, 2, 1)).toEqual({ id: 2, beforeId: 0 })
  })
  it('放入组内和移回根级只改变父节点', () => {
    expect(groupPosition(rows, 3, 4, 'inside')).toEqual({ id: 3, parentId: 4 })
    expect(groupPosition(rows, 4, null, 'inside')).toEqual({ id: 4, parentId: null })
  })
  it('禁止自引用、循环、跨级排序和无效的重复提交', () => {
    expect(groupPosition(rows, 2, 4, 'inside')).toBeNull()
    expect(groupPosition(rows, 2, 2, 'inside')).toBeNull()
    expect(groupPosition(rows, 3, 4, 'before')).toBeNull()
    expect(groupPosition(rows, 2, 1, 'after')).toBeNull()
    expect(groupPosition(rows, 1, 2, 'before')).toBeNull()
    expect(groupPosition(rows, 1, 77, 'inside')).toBeNull()
    expect(shiftGroup(rows, 1, -1)).toBeNull()
    expect(shiftGroup(rows, 4, 1)).toBeNull()
  })
})
