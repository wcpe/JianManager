/** @file 侧栏自由模式纯布局模型与操作测试。 */
import { describe, expect, it } from 'vitest'
import {
  FREE_LAYOUT_MIME,
  appendUnplacedInstances,
  freeLayoutFits,
  layoutThroughTarget,
  autoFreeFolderName,
  createEmptyFreeFolder,
  deleteFreeFolder,
  emptySidebarFreeLayout,
  findFreeFolder,
  foldInstancesIntoFreeFolder,
  freeFolderDropPosition,
  freeInstanceDropPosition,
  instancesInFreeLayout,
  locateFreeInstance,
  moveFolderInRoot,
  moveInstanceRelative,
  moveInstanceToFolder,
  moveInstanceToRoot,
  normalizeSidebarFreeLayout,
  parseFreeDragPayload,
  pinInstanceInFreeFolder,
  renameFreeFolder,
  setFreeFolderPinned,
  unpinInstanceInFreeFolder,
  type SidebarFreeLayout,
} from './free-layout'

const folder = (id: string, name: string, items: number[] = [], pinned: number[] = []) =>
  ({ type: 'folder' as const, id, name, items, pinned })

const inst = (instanceId: number) => ({ type: 'instance' as const, instanceId })

const layoutOf = (root: SidebarFreeLayout['root']): SidebarFreeLayout => ({ version: 1, root })

describe('自由布局规范化与空布局', () => {
  it('空布局为 version 1 且 root 为空数组', () => {
    expect(emptySidebarFreeLayout()).toEqual({ version: 1, root: [] })
  })

  it('丢弃脏节点/重复实例/重复文件夹，并把 pinned 收敛为 items 子集', () => {
    const raw = {
      version: 1,
      root: [
        inst(1),
        inst(1),
        { type: 'instance', instanceId: 'x' },
        folder('f1', '常用', [2, 2, 3, -1, 1], [3, 3, 99, 1]),
        folder('f1', '重复', [4]),
        null,
        { type: 'unknown' },
      ],
    }
    const normalized = normalizeSidebarFreeLayout(raw)
    expect(normalized.version).toBe(1)
    // 1 已在根出现，f1 重复的 1 被丢弃；pinned 只保留 items 中的 3（1 已不属该文件夹）。
    expect(normalized.root).toEqual([
      inst(1),
      { type: 'folder', id: 'f1', name: '常用', items: [2, 3], pinned: [3] },
    ])
  })

  it('非对象/缺 root 输入回退为空布局', () => {
    expect(normalizeSidebarFreeLayout(null)).toEqual({ version: 1, root: [] })
    expect(normalizeSidebarFreeLayout({ version: 1 })).toEqual({ version: 1, root: [] })
  })

  it('appendUnplacedInstances 只追加未出现实例并保留未加载/隐藏条目', () => {
    const base = layoutOf([inst(1), folder('f', 'F', [2, 9], [2])])
    const next = appendUnplacedInstances(base, [1, 2, 3, 3, 4, 9, 0])
    expect(next.root).toEqual([inst(1), folder('f', 'F', [2, 9], [2]), inst(3), inst(4)])
    // 入参未被修改。
    expect(base.root).toEqual([inst(1), folder('f', 'F', [2, 9], [2])])
    expect([...instancesInFreeLayout(next)]).toEqual([1, 2, 9, 3, 4])
  })

  it('根据最新布局定位拖动目标，只补齐未编排目标之前的顺序', () => {
    const base = layoutOf([inst(9), folder('f', 'F', [8])])
    expect(layoutThroughTarget(base, [1, 8, 2], 8)).toEqual(base)
    expect(layoutThroughTarget(base, [1, 2, 3, 4], 3).root).toEqual([...base.root, inst(1), inst(2), inst(3)])
    expect(layoutThroughTarget(base, [1, 2, 3], 4)).toEqual(base)
    const prepared = layoutThroughTarget(base, [1, 2, 3, 4], 3)
    expect(moveInstanceRelative(prepared, 4, 3, 'before').root).toEqual([...base.root, inst(1), inst(2), inst(4), inst(3)])
    expect(base.root).toHaveLength(2)
  })

  it('根节点、文件夹和实例引用各自达到上限仍可保存，再多一项才拒绝', () => {
    const folders = Array.from({ length: 500 }, (_, i) => folder(`f${i}`, '分组', []))
    const items = Array.from({ length: 5000 }, (_, i) => i + 1)
    const roots = items.slice(0, 2000).map(inst)
    expect(freeLayoutFits(layoutOf(roots))).toBe(true)
    expect(freeLayoutFits(layoutOf([...roots, inst(2001)]))).toBe(false)
    expect(freeLayoutFits(layoutOf(folders))).toBe(true)
    expect(freeLayoutFits(layoutOf([...folders, folder('extra', '多余', [])]))).toBe(false)
    expect(freeLayoutFits(layoutOf([folder('f', '分组', items)]))).toBe(true)
    expect(freeLayoutFits(layoutOf([folder('f', '分组', items), inst(5001)]))).toBe(false)
  })
})

describe('自由布局排序与文件夹操作', () => {
  const base = layoutOf([
    inst(1),
    folder('f1', '甲', [2, 3], [3]),
    inst(4),
    folder('f2', '乙', [5]),
  ])

  it('moveInstanceRelative：同一容器内前后重排，跨容器移入并清理旧置顶', () => {
    // 根内：4 移到 1 之前。
    const reordered = moveInstanceRelative(base, 4, 1, 'before')
    expect(reordered.root.map((n) => (n.type === 'instance' ? n.instanceId : n.id))).toEqual([
      4,
      1,
      'f1',
      'f2',
    ])
    // 文件夹成员 2（非置顶）移到置顶目标 3 之后：跟随目标进入置顶区。
    const inFolder = moveInstanceRelative(base, 2, 3, 'after')
    expect(findFreeFolder(inFolder, 'f1')).toEqual(folder('f1', '甲', [3, 2], [3, 2]))
    // 根实例 1 移到文件夹成员 2 之前：移入文件夹且不置顶。
    const movedIntoFolder = moveInstanceRelative(base, 1, 2, 'before')
    expect(findFreeFolder(movedIntoFolder, 'f1')).toEqual(folder('f1', '甲', [1, 2, 3], [3]))
    expect(movedIntoFolder.root.some((n) => n.type === 'instance' && n.instanceId === 1)).toBe(false)
    // 置顶成员 3 移到根实例 4 之后：移出文件夹并取消置顶。
    const movedOut = moveInstanceRelative(base, 3, 4, 'after')
    expect(findFreeFolder(movedOut, 'f1')).toEqual(folder('f1', '甲', [2], []))
    expect(movedOut.root.map((n) => (n.type === 'instance' ? n.instanceId : n.id))).toEqual([
      1,
      'f1',
      4,
      3,
      'f2',
    ])
    // 自身拖自身不变，入参不变。
    expect(moveInstanceRelative(base, 1, 1, 'before')).toEqual(base)
    expect(base.root).toEqual([inst(1), folder('f1', '甲', [2, 3], [3]), inst(4), folder('f2', '乙', [5])])
  })

  it('moveInstanceToRoot / moveFolderInRoot：移到末尾与 before/after 重排', () => {
    const end = moveInstanceToRoot(base, 3, null)
    expect(findFreeFolder(end, 'f1')).toEqual(folder('f1', '甲', [2], []))
    expect(end.root.at(-1)).toEqual(inst(3))

    const folderToEnd = moveFolderInRoot(base, 'f1', null)
    expect(folderToEnd.root.map((n) => (n.type === 'instance' ? n.instanceId : n.id))).toEqual([
      1,
      4,
      'f2',
      'f1',
    ])
    const folderBefore = moveFolderInRoot(base, 'f2', { kind: 'folder', folderId: 'f1' }, 'before')
    expect(folderBefore.root.map((n) => (n.type === 'instance' ? n.instanceId : n.id))).toEqual([
      1,
      'f2',
      'f1',
      4,
    ])
    const folderAfterInstance = moveFolderInRoot(base, 'f2', { kind: 'instance', instanceId: 1 }, 'after')
    expect(folderAfterInstance.root.map((n) => (n.type === 'instance' ? n.instanceId : n.id))).toEqual([
      1,
      'f2',
      'f1',
      4,
    ])
    // 文件夹拖到自身不变。
    expect(moveFolderInRoot(base, 'f1', { kind: 'folder', folderId: 'f1' }, 'before')).toEqual(base)
  })

  it('moveInstanceToFolder：移入/重排、清理旧置顶；pin/unpin 文件夹置顶', () => {
    const moved = moveInstanceToFolder(base, 5, 'f1')
    expect(moved.root.some((n) => n.type === 'folder' && n.id === 'f2')).toBe(true)
    expect(findFreeFolder(moved, 'f2')).toEqual(folder('f2', '乙', []))
    expect(findFreeFolder(moved, 'f1')).toEqual(folder('f1', '甲', [2, 3, 5], [3]))

    const pinned = pinInstanceInFreeFolder(base, 'f1', 5)
    expect(findFreeFolder(pinned, 'f1')).toEqual(folder('f1', '甲', [2, 3, 5], [3, 5]))
    expect(findFreeFolder(pinned, 'f2')).toEqual(folder('f2', '乙', []))

    // 已在文件夹内仅置顶。
    const pinnedMember = pinInstanceInFreeFolder(base, 'f1', 2)
    expect(findFreeFolder(pinnedMember, 'f1')).toEqual(folder('f1', '甲', [2, 3], [3, 2]))

    // 从另一文件夹置顶移入：原文件夹置顶清除。
    const movedPin = pinInstanceInFreeFolder(base, 'f2', 3)
    expect(findFreeFolder(movedPin, 'f1')).toEqual(folder('f1', '甲', [2], []))
    expect(findFreeFolder(movedPin, 'f2')).toEqual(folder('f2', '乙', [5, 3], [3]))

    const unpinned = unpinInstanceInFreeFolder(base, 'f1', 3)
    expect(findFreeFolder(unpinned, 'f1')).toEqual(folder('f1', '甲', [2, 3], []))
  })

  it('foldInstancesIntoFreeFolder：从两实例聚合建根级文件夹并清理原位置/置顶', () => {
    const withRootTarget = layoutOf([
      inst(1),
      folder('old', '旧', [2, 3], [2]),
      inst(4),
    ])
    const folded = foldInstancesIntoFreeFolder(withRootTarget, 2, 1, { id: 'n', name: '2 + 1' })
    expect(folded.root).toEqual([
      { type: 'folder', id: 'n', name: '2 + 1', items: [2, 1], pinned: [] },
      folder('old', '旧', [3], []),
      inst(4),
    ])
    // 目标在文件夹内 → 新文件夹放根末尾；源根节点移除。
    const foldedEnd = foldInstancesIntoFreeFolder(withRootTarget, 4, 3, { id: 'n2', name: '4 + 3' })
    expect(foldedEnd.root).toEqual([
      inst(1),
      folder('old', '旧', [2], [2]),
      { type: 'folder', id: 'n2', name: '4 + 3', items: [4, 3], pinned: [] },
    ])
    // 源/目标相同不变。
    expect(foldInstancesIntoFreeFolder(withRootTarget, 1, 1, { id: 'x', name: 'x' })).toEqual(
      withRootTarget,
    )
  })

  it('createEmptyFreeFolder / renameFreeFolder / deleteFreeFolder：删除时成员按序回落到原根位置', () => {
    const created = createEmptyFreeFolder(base, { id: 'f3', name: '新文件夹' })
    expect(created.root.at(-1)).toEqual(folder('f3', '新文件夹'))
    // 重复 id 不覆盖。
    expect(createEmptyFreeFolder(created, { id: 'f3', name: '覆盖' })).toEqual(created)

    const renamed = renameFreeFolder(base, 'f1', '乙改')
    expect(findFreeFolder(renamed, 'f1')?.name).toBe('乙改')

    const deleted = deleteFreeFolder(base, 'f1')
    expect(deleted.root).toEqual([inst(1), inst(2), inst(3), inst(4), folder('f2', '乙', [5])])
    expect(deleteFreeFolder(base, 'missing')).toEqual(base)
  })

  it('locateFreeInstance 定位根/文件夹及置顶状态', () => {
    expect(locateFreeInstance(base, 1)).toEqual({ scope: 'root' })
    expect(locateFreeInstance(base, 2)).toEqual({ scope: 'folder', folderId: 'f1', pinned: false })
    expect(locateFreeInstance(base, 3)).toEqual({ scope: 'folder', folderId: 'f1', pinned: true })
    expect(locateFreeInstance(base, 99)).toBeNull()
  })

  it('autoFreeFolderName 按 Unicode 字符截断到 64', () => {
    const longA = '甲'.repeat(40)
    const longB = '乙'.repeat(40)
    const name = autoFreeFolderName(longA, longB)
    expect(Array.from(name).length).toBe(64)
    expect(name).toBe(Array.from(`${longA} + ${longB}`).slice(0, 64).join(''))
    expect(autoFreeFolderName('lobby', '生存')).toBe('lobby + 生存')
  })
})

describe('自由布局拖拽载荷与落点判定', () => {
  it('parseFreeDragPayload 解析实例/文件夹载荷并丢弃脏数据', () => {
    expect(parseFreeDragPayload(JSON.stringify({ kind: 'instance', instanceId: 7 }))).toEqual({
      kind: 'instance',
      instanceId: 7,
    })
    expect(parseFreeDragPayload(JSON.stringify({ kind: 'folder', folderId: 'f-1' }))).toEqual({
      kind: 'folder',
      folderId: 'f-1',
    })
    expect(parseFreeDragPayload('')).toBeNull()
    expect(parseFreeDragPayload('not-json')).toBeNull()
    expect(parseFreeDragPayload(JSON.stringify({ kind: 'instance', instanceId: -1 }))).toBeNull()
    expect(parseFreeDragPayload(JSON.stringify({ kind: 'folder', folderId: '' }))).toBeNull()
    expect(FREE_LAYOUT_MIME).toBe('application/x-jm-free-layout')
  })

  it('实例行落点：上 30% before、下 30% after、中间 40% center；高度为 0 回退 center', () => {
    expect(freeInstanceDropPosition(0, 0, 100)).toBe('before')
    expect(freeInstanceDropPosition(29, 0, 100)).toBe('before')
    expect(freeInstanceDropPosition(30, 0, 100)).toBe('center')
    expect(freeInstanceDropPosition(70, 0, 100)).toBe('center')
    expect(freeInstanceDropPosition(71, 0, 100)).toBe('after')
    expect(freeInstanceDropPosition(100, 0, 100)).toBe('after')
    expect(freeInstanceDropPosition(10, 0, 0)).toBe('center')
  })

  it('文件夹行落点：上/下半区 before/after；高度为 0 回退 after', () => {
    expect(freeFolderDropPosition(0, 0, 28)).toBe('before')
    expect(freeFolderDropPosition(13, 0, 28)).toBe('before')
    expect(freeFolderDropPosition(14, 0, 28)).toBe('after')
    expect(freeFolderDropPosition(28, 0, 28)).toBe('after')
    expect(freeFolderDropPosition(10, 10, 0)).toBe('after')
  })
})

describe('自由文件夹级置顶与解散', () => {
  it('normalize 保留 folderPinned 布尔字段', () => {
    const normalized = normalizeSidebarFreeLayout({
      version: 1,
      root: [
        { type: 'folder', id: 'f1', name: '甲', items: [1], pinned: [], folderPinned: true },
        { type: 'folder', id: 'f2', name: '乙', items: [], pinned: [], folderPinned: false },
        { type: 'folder', id: 'f3', name: '丙', items: [], pinned: [] },
      ],
    })
    expect(normalized.root[0]).toMatchObject({ id: 'f1', folderPinned: true })
    expect(normalized.root[1]).toMatchObject({ id: 'f2', folderPinned: false })
    expect(normalized.root[2]).not.toHaveProperty('folderPinned')
  })

  it('setFreeFolderPinned：置顶移到 root 最前，取消置顶保持当前位置', () => {
    const base = layoutOf([
      folder('f1', '甲', [1]),
      { type: 'instance', instanceId: 2 },
      folder('f2', '乙', [3]),
    ])
    const pinned = setFreeFolderPinned(base, 'f2', true)
    expect(pinned.root.map((node) => (node.type === 'folder' ? node.id : node.instanceId))).toEqual([
      'f2',
      'f1',
      2,
    ])
    expect(pinned.root[0]).toMatchObject({ type: 'folder', id: 'f2', folderPinned: true })

    const unpinned = setFreeFolderPinned(pinned, 'f2', false)
    expect(unpinned.root.map((node) => (node.type === 'folder' ? node.id : node.instanceId))).toEqual([
      'f2',
      'f1',
      2,
    ])
    expect(unpinned.root[0]).toMatchObject({ type: 'folder', id: 'f2', folderPinned: false })
    // 入参未被修改。
    expect(base.root[0]).toMatchObject({ type: 'folder', id: 'f1' })
    expect(base.root[0]).not.toHaveProperty('folderPinned')
  })

  it('解散文件夹保持 deleteFreeFolder 的成员按序回落语义', () => {
    const base = layoutOf([
      { type: 'instance', instanceId: 1 },
      { type: 'folder', id: 'f', name: '甲', items: [2, 3], pinned: [3], folderPinned: true },
    ])
    expect(deleteFreeFolder(base, 'f').root).toEqual([
      { type: 'instance', instanceId: 1 },
      { type: 'instance', instanceId: 2 },
      { type: 'instance', instanceId: 3 },
    ])
  })
})
