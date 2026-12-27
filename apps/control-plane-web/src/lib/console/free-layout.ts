/**
 * @file 侧栏「自由模式」的纯布局模型与操作（不依赖 React / 网络）。
 *
 * 布局结构对应后端 `/api/v1/sidebar/free-layout`：
 * `{ version: 1, root: Array<instance | folder> }`。文件夹扁平不嵌套，同一实例在整棵
 * 布局中最多出现一次；文件夹的 `pinned` 必须是 `items` 的子集并保留置顶顺序。
 *
 * 所有操作函数都返回**新 layout 对象**且不修改入参；对未加载 / 被筛选隐藏的条目
 * 只搬运节点引用，不会因编辑丢失它们。
 */

/** 布局版本号（与后端契约一致）。 */
export const FREE_LAYOUT_VERSION = 1

/** 自由模式拖拽载荷的 MIME 类型（值为 JSON 字符串）。 */
export const FREE_LAYOUT_MIME = 'application/x-jm-free-layout'

/** 自由布局中的实例节点。 */
export type SidebarFreeInstanceNode = {
  type: 'instance'
  instanceId: number
}

/** 自由布局中的文件夹节点（扁平，不嵌套）。 */
export type SidebarFreeFolderNode = {
  type: 'folder'
  id: string
  name: string
  items: number[]
  /** `items` 的子集，顺序即文件夹内置顶顺序（缺省视为空）。 */
  pinned?: number[]
  /** 文件夹级置顶标记：置顶后显示在最前并持久化到布局。 */
  folderPinned?: boolean
}

export type SidebarFreeNode = SidebarFreeInstanceNode | SidebarFreeFolderNode

/** 侧栏自由模式个人布局。 */
export interface SidebarFreeLayout {
  version: 1
  root: SidebarFreeNode[]
}

/** 等到本次保存开始时再应用操作，避免用旧快照覆盖先前已确认的修改。 */
export type FreeLayoutEdit = (current: SidebarFreeLayout) => SidebarFreeLayout

/** 指向布局中某个根级节点的引用（用于 before/after 定位）。 */
export type FreeNodeRef =
  | { kind: 'instance'; instanceId: number }
  | { kind: 'folder'; folderId: string }

/** 自由模式拖拽载荷（写入 `FREE_LAYOUT_MIME`）。 */
export type FreeDragPayload =
  | { kind: 'instance'; instanceId: number }
  | { kind: 'folder'; folderId: string }

/** 自由模式落点位置：实例行上/下=前后、中=聚合；文件夹行=inside 或前后。 */
export type FreeDropPosition = 'before' | 'after' | 'center' | 'inside'

/** 实例在布局中的位置。 */
export type FreeInstanceLocation =
  | { scope: 'root' }
  | { scope: 'folder'; folderId: string; pinned: boolean }

function positiveInt(value: unknown): number | null {
  return typeof value === 'number' && Number.isInteger(value) && value > 0 ? value : null
}

function emptyLayout(): SidebarFreeLayout {
  return { version: FREE_LAYOUT_VERSION, root: [] }
}

/** 空布局。 */
export function emptySidebarFreeLayout(): SidebarFreeLayout {
  return emptyLayout()
}

/**
 * 规范化任意输入为合法布局：
 * - 丢弃脏节点 / 非法 id / 重复文件夹 id；
 * - 同一实例全局只保留第一次出现（根实例与文件夹成员共同竞争）；
 * - `pinned` 只保留属于 `items` 的项并去重；
 * - `pinned` 缺省规范为 `[]`。
 */
export function normalizeSidebarFreeLayout(input: unknown): SidebarFreeLayout {
  if (!input || typeof input !== 'object') return emptyLayout()
  const rootRaw = (input as { root?: unknown }).root
  if (!Array.isArray(rootRaw)) return emptyLayout()

  const seenInstances = new Set<number>()
  const seenFolders = new Set<string>()
  const root: SidebarFreeNode[] = []

  for (const raw of rootRaw) {
    if (!raw || typeof raw !== 'object') continue
    const node = raw as Record<string, unknown>
    if (node.type === 'instance') {
      const instanceId = positiveInt(node.instanceId)
      if (instanceId == null || seenInstances.has(instanceId)) continue
      seenInstances.add(instanceId)
      root.push({ type: 'instance', instanceId })
      continue
    }
    if (node.type === 'folder') {
      if (typeof node.id !== 'string' || node.id.length === 0) continue
      const id = node.id
      if (seenFolders.has(id)) continue
      seenFolders.add(id)
      const name = typeof node.name === 'string' && node.name.length > 0 ? node.name : id
      const items: number[] = []
      const rawItems = Array.isArray(node.items) ? node.items : []
      for (const candidate of rawItems) {
        const instanceId = positiveInt(candidate)
        if (instanceId == null || seenInstances.has(instanceId) || items.includes(instanceId)) continue
        seenInstances.add(instanceId)
        items.push(instanceId)
      }
      const pinned: number[] = []
      const rawPinned = Array.isArray(node.pinned) ? node.pinned : []
      for (const candidate of rawPinned) {
        const instanceId = positiveInt(candidate)
        if (instanceId == null || pinned.includes(instanceId) || !items.includes(instanceId)) continue
        pinned.push(instanceId)
      }
      root.push({
        type: 'folder',
        id,
        name,
        items,
        pinned,
        ...(typeof node.folderPinned === 'boolean' ? { folderPinned: node.folderPinned } : {}),
      })
    }
  }
  return { version: FREE_LAYOUT_VERSION, root }
}

/** 深拷贝一份已规范化的布局（操作函数内部使用，确保不修改入参）。 */
function cloneLayout(layout: SidebarFreeLayout): SidebarFreeLayout {
  const normalized = normalizeSidebarFreeLayout(layout)
  return {
    version: FREE_LAYOUT_VERSION,
    root: normalized.root.map((node) =>
      node.type === 'instance'
        ? { type: 'instance', instanceId: node.instanceId }
        : {
            type: 'folder',
            id: node.id,
            name: node.name,
            items: [...node.items],
            pinned: [...(node.pinned ?? [])],
            ...(typeof node.folderPinned === 'boolean' ? { folderPinned: node.folderPinned } : {}),
          },
    ),
  }
}

/** 布局中出现过的全部实例 id（根实例 + 文件夹成员）。 */
export function instancesInFreeLayout(layout: SidebarFreeLayout): Set<number> {
  const out = new Set<number>()
  for (const node of layout.root) {
    if (node.type === 'instance') out.add(node.instanceId)
    else for (const id of node.items) out.add(id)
  }
  return out
}

/** 查找实例所在位置；未出现返回 null。 */
export function locateFreeInstance(
  layout: SidebarFreeLayout,
  instanceId: number,
): FreeInstanceLocation | null {
  for (const node of layout.root) {
    if (node.type === 'instance' && node.instanceId === instanceId) return { scope: 'root' }
    if (node.type === 'folder' && node.items.includes(instanceId)) {
      return {
        scope: 'folder',
        folderId: node.id,
        pinned: (node.pinned ?? []).includes(instanceId),
      }
    }
  }
  return null
}

/** 按 id 查找文件夹节点（返回引用；不存在返回 undefined）。 */
export function findFreeFolder(
  layout: SidebarFreeLayout,
  folderId: string,
): SidebarFreeFolderNode | undefined {
  for (const node of layout.root) {
    if (node.type === 'folder' && node.id === folderId) return node
  }
  return undefined
}

/** 聚合建文件夹时的默认名称：`${source} + ${target}`，按 Unicode 字符截断到 64。 */
export function autoFreeFolderName(sourceName: string, targetName: string, maxChars = 64): string {
  const chars = Array.from(`${sourceName} + ${targetName}`)
  return chars.length <= maxChars ? chars.join('') : chars.slice(0, maxChars).join('')
}

/**
 * 把当前可见但尚未纳入布局的实例追加到根列表末尾。
 * 布局中已有（含未加载 / 被筛选隐藏）的条目原样保留，不会丢数据。
 */
export function appendUnplacedInstances(
  layout: SidebarFreeLayout,
  instanceIds: readonly number[],
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  const placed = instancesInFreeLayout(next)
  for (const raw of instanceIds) {
    const instanceId = positiveInt(raw)
    if (instanceId == null || placed.has(instanceId)) continue
    placed.add(instanceId)
    next.root.push({ type: 'instance', instanceId })
  }
  return next
}

/** 只在排序需要时补齐目标之前的未编排实例。已持久化的目标直接按最新布局定位。 */
export function layoutThroughTarget(
  layout: SidebarFreeLayout,
  visibleIds: readonly number[],
  targetId: number,
): SidebarFreeLayout {
  if (locateFreeInstance(layout, targetId)) return layout
  const index = visibleIds.indexOf(targetId)
  return index < 0 ? layout : appendUnplacedInstances(layout, visibleIds.slice(0, index + 1))
}

/** 与控制面 PUT 的容量一致，不截断任何已保存的节点。 */
export function freeLayoutFits(layout: SidebarFreeLayout): boolean {
  if (layout.root.length > 2000) return false
  let folders = 0
  let instances = 0
  for (const node of layout.root) {
    if (node.type === 'folder') {
      folders++
      instances += node.items.length
    } else {
      instances++
    }
  }
  return folders <= 500 && instances <= 5000
}

/** 从布局中移除某实例（根节点、文件夹成员与文件夹置顶一并清理）。 */
function removeInstanceInPlace(layout: SidebarFreeLayout, instanceId: number): void {
  layout.root = layout.root.filter(
    (node) => !(node.type === 'instance' && node.instanceId === instanceId),
  )
  for (const node of layout.root) {
    if (node.type !== 'folder') continue
    node.items = node.items.filter((id) => id !== instanceId)
    node.pinned = (node.pinned ?? []).filter((id) => id !== instanceId)
  }
}

/**
 * 把实例移动到另一实例的前/后：
 * - 目标在根：源移到根并插到目标前/后（若源来自文件夹则移出）；
 * - 目标在文件夹：源移入该文件夹并插到目标前/后（同一容器内即重排）。
 */
export function moveInstanceRelative(
  layout: SidebarFreeLayout,
  sourceId: number,
  targetId: number,
  position: 'before' | 'after',
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  if (sourceId === targetId) return next
  if (positiveInt(sourceId) == null || positiveInt(targetId) == null) return next

  let targetAtRoot = false
  let targetFolderId: string | null = null
  let targetPinned = false
  for (const node of next.root) {
    if (node.type === 'instance' && node.instanceId === targetId) targetAtRoot = true
    if (node.type === 'folder' && node.items.includes(targetId)) {
      targetFolderId = node.id
      targetPinned = (node.pinned ?? []).includes(targetId)
    }
  }
  if (!targetAtRoot && targetFolderId == null) return next

  removeInstanceInPlace(next, sourceId)

  if (targetAtRoot) {
    const idx = next.root.findIndex(
      (node) => node.type === 'instance' && node.instanceId === targetId,
    )
    const node: SidebarFreeNode = { type: 'instance', instanceId: sourceId }
    if (idx < 0) next.root.push(node)
    else next.root.splice(position === 'before' ? idx : idx + 1, 0, node)
    return next
  }

  const folder = next.root.find(
    (node): node is SidebarFreeFolderNode => node.type === 'folder' && node.id === targetFolderId,
  )
  if (!folder) {
    next.root.push({ type: 'instance', instanceId: sourceId })
    return next
  }
  const itemIdx = folder.items.indexOf(targetId)
  const itemInsertAt =
    itemIdx < 0 ? folder.items.length : position === 'before' ? itemIdx : itemIdx + 1
  folder.items.splice(itemInsertAt, 0, sourceId)
  if (targetPinned) {
    const pinned = folder.pinned ?? (folder.pinned = [])
    const pinIdx = pinned.indexOf(targetId)
    if (pinIdx < 0) pinned.push(sourceId)
    else pinned.splice(position === 'before' ? pinIdx : pinIdx + 1, 0, sourceId)
  }
  return next
}

/**
 * 把实例移动到根列表的指定位置：
 * - `target` 省略/null：追加到根末尾（同时移出原文件夹并取消其置顶）；
 * - `target` 指向根条目：插到该条目前/后。
 */
export function moveInstanceToRoot(
  layout: SidebarFreeLayout,
  instanceId: number,
  target: FreeNodeRef | null,
  position: 'before' | 'after' = 'after',
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  if (positiveInt(instanceId) == null) return next
  removeInstanceInPlace(next, instanceId)
  const node: SidebarFreeNode = { type: 'instance', instanceId }
  if (!target) {
    next.root.push(node)
    return next
  }
  const idx = next.root.findIndex((item) =>
    target.kind === 'folder'
      ? item.type === 'folder' && item.id === target.folderId
      : item.type === 'instance' && item.instanceId === target.instanceId,
  )
  if (idx < 0) next.root.push(node)
  else next.root.splice(position === 'before' ? idx : idx + 1, 0, node)
  return next
}

/**
 * 在根列表中重排文件夹：把文件夹移到目标根条目（实例或文件夹）前/后；
 * `target` 省略/null 或目标不存在时移到根末尾。
 */
export function moveFolderInRoot(
  layout: SidebarFreeLayout,
  folderId: string,
  target: FreeNodeRef | null,
  position: 'before' | 'after' = 'after',
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  if (target?.kind === 'folder' && target.folderId === folderId) return next
  const sourceIdx = next.root.findIndex(
    (node) => node.type === 'folder' && node.id === folderId,
  )
  if (sourceIdx < 0) return next
  const [folder] = next.root.splice(sourceIdx, 1)
  if (!folder) return next
  if (!target) {
    next.root.push(folder)
    return next
  }
  const idx = next.root.findIndex((item) =>
    target.kind === 'folder'
      ? item.type === 'folder' && item.id === target.folderId
      : item.type === 'instance' && item.instanceId === target.instanceId,
  )
  if (idx < 0) next.root.push(folder)
  else next.root.splice(position === 'before' ? idx : idx + 1, 0, folder)
  return next
}

/**
 * 把实例移入文件夹（默认追加到末尾）：
 * - 从原位置（根 / 旧文件夹）移除，原文件夹置顶一并清理；
 * - `pinned: true` 时同时追加到该文件夹的置顶列表。
 */
export function moveInstanceToFolder(
  layout: SidebarFreeLayout,
  instanceId: number,
  folderId: string,
  options: { index?: number; pinned?: boolean } = {},
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  if (positiveInt(instanceId) == null) return next
  if (!findFreeFolder(next, folderId)) return next
  removeInstanceInPlace(next, instanceId)
  const folder = findFreeFolder(next, folderId)
  if (!folder) return next
  const insertAt =
    options.index == null
      ? folder.items.length
      : Math.max(0, Math.min(folder.items.length, Math.trunc(options.index)))
  folder.items.splice(insertAt, 0, instanceId)
  if (options.pinned) {
    const pinned = folder.pinned ?? (folder.pinned = [])
    if (!pinned.includes(instanceId)) pinned.push(instanceId)
  }
  return next
}

/**
 * 置顶到文件夹：实例不在该文件夹时先移入并追加到 `items`；
 * 已在文件夹时仅追加到 `pinned`；来自另一文件夹的旧置顶随移动自动清理。
 */
export function pinInstanceInFreeFolder(
  layout: SidebarFreeLayout,
  folderId: string,
  instanceId: number,
): SidebarFreeLayout {
  if (positiveInt(instanceId) == null) return cloneLayout(layout)
  const folder = findFreeFolder(layout, folderId)
  if (!folder) return cloneLayout(layout)
  if (!folder.items.includes(instanceId)) {
    return moveInstanceToFolder(layout, instanceId, folderId, { pinned: true })
  }
  if ((folder.pinned ?? []).includes(instanceId)) return cloneLayout(layout)
  const next = cloneLayout(layout)
  const target = findFreeFolder(next, folderId)
  if (target) target.pinned = [...(target.pinned ?? []), instanceId]
  return next
}

/** 取消文件夹内置顶（实例仍保留在文件夹成员中）。 */
export function unpinInstanceInFreeFolder(
  layout: SidebarFreeLayout,
  folderId: string,
  instanceId: number,
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  const folder = findFreeFolder(next, folderId)
  if (!folder) return next
  folder.pinned = (folder.pinned ?? []).filter((id) => id !== instanceId)
  return next
}

/** 新建空文件夹并追加到根末尾（id 已存在时不覆盖）。 */
export function createEmptyFreeFolder(
  layout: SidebarFreeLayout,
  folder: { id: string; name: string },
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  if (!folder.id || findFreeFolder(next, folder.id)) return next
  next.root.push({ type: 'folder', id: folder.id, name: folder.name, items: [], pinned: [] })
  return next
}

/**
 * 从两个实例聚合创建根级文件夹：
 * - 新文件夹放在目标根级实例原位置（目标不在根 / 未出现时放根末尾）；
 * - 两个实例从原位置（含所属文件夹及置顶）移除并作为新文件夹成员 `[source, target]`；
 * - 若源或目标原本在根列表中，其根节点一并移除。
 */
export function foldInstancesIntoFreeFolder(
  layout: SidebarFreeLayout,
  sourceId: number,
  targetId: number,
  folder: { id: string; name: string },
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  if (sourceId === targetId) return next
  if (positiveInt(sourceId) == null || positiveInt(targetId) == null) return next
  if (!folder.id || findFreeFolder(next, folder.id)) return next

  // 在移除前定位目标根级实例，计算“目标原位置前仍存活节点数”作为插入点。
  const targetRootIdx = next.root.findIndex(
    (node) => node.type === 'instance' && node.instanceId === targetId,
  )
  let insertAt = next.root.length
  if (targetRootIdx >= 0) {
    let survivorsBefore = 0
    for (let i = 0; i < targetRootIdx; i += 1) {
      const node = next.root[i]
      if (node?.type === 'instance' && (node.instanceId === sourceId || node.instanceId === targetId)) {
        continue
      }
      survivorsBefore += 1
    }
    insertAt = survivorsBefore
  }

  removeInstanceInPlace(next, sourceId)
  removeInstanceInPlace(next, targetId)
  const node: SidebarFreeFolderNode = {
    type: 'folder',
    id: folder.id,
    name: folder.name,
    items: [sourceId, targetId],
    pinned: [],
  }
  next.root.splice(Math.min(insertAt, next.root.length), 0, node)
  return next
}

/** 重命名文件夹。 */
export function renameFreeFolder(
  layout: SidebarFreeLayout,
  folderId: string,
  name: string,
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  const folder = findFreeFolder(next, folderId)
  if (!folder) return next
  folder.name = name
  return next
}

/**
 * 置顶/取消置顶文件夹：
 * - 置顶时 `folderPinned=true` 并把该文件夹移到 root 最前（其它相对顺序不变）；
 * - 取消时 `folderPinned=false` 且保持当前位置。
 */
export function setFreeFolderPinned(
  layout: SidebarFreeLayout,
  folderId: string,
  pinned: boolean,
): SidebarFreeLayout {
  const next = cloneLayout(layout)
  const idx = next.root.findIndex((node) => node.type === 'folder' && node.id === folderId)
  if (idx < 0) return next
  const node = next.root[idx]
  if (!node || node.type !== 'folder') return next
  node.folderPinned = pinned
  if (pinned && idx > 0) {
    next.root.splice(idx, 1)
    next.root.unshift(node)
  }
  return next
}

/**
 * 删除文件夹：其内实例按 `items` 顺序回落到该文件夹原来的根位置。
 * 文件夹内置顶信息随文件夹一起消失。
 */
export function deleteFreeFolder(layout: SidebarFreeLayout, folderId: string): SidebarFreeLayout {
  const next = cloneLayout(layout)
  const idx = next.root.findIndex((node) => node.type === 'folder' && node.id === folderId)
  if (idx < 0) return next
  const folder = next.root[idx]
  if (!folder || folder.type !== 'folder') return next
  const fallback: SidebarFreeInstanceNode[] = []
  const seen = new Set<number>()
  for (const id of folder.items) {
    if (seen.has(id)) continue
    seen.add(id)
    fallback.push({ type: 'instance', instanceId: id })
  }
  next.root.splice(idx, 1, ...fallback)
  return next
}

/** 序列化自由拖拽载荷。 */
export function serializeFreeDragPayload(payload: FreeDragPayload): string {
  return JSON.stringify(payload)
}

/** 解析自由拖拽载荷（脏数据返回 null）。 */
export function parseFreeDragPayload(raw: string): FreeDragPayload | null {
  if (!raw) return null
  try {
    const value: unknown = JSON.parse(raw)
    if (!value || typeof value !== 'object') return null
    const obj = value as Record<string, unknown>
    if (obj.kind === 'instance') {
      const instanceId = positiveInt(obj.instanceId)
      return instanceId == null ? null : { kind: 'instance', instanceId }
    }
    if (obj.kind === 'folder' && typeof obj.folderId === 'string' && obj.folderId.length > 0) {
      return { kind: 'folder', folderId: obj.folderId }
    }
    return null
  } catch {
    return null
  }
}

/** 从 dataTransfer 读取自由拖拽载荷（只在 drop 阶段可读）。 */
export function readFreeDragPayload(dataTransfer: DataTransfer | null): FreeDragPayload | null {
  if (!dataTransfer) return null
  return parseFreeDragPayload(dataTransfer.getData(FREE_LAYOUT_MIME))
}

/**
 * 实例行落点判定：上 30% = before，下 30% = after，中间 40% = center（聚合建文件夹）。
 * 量不到高度时（如 jsdom）回退 center，保证既有拖放仍可触发聚合。
 */
export function freeInstanceDropPosition(
  clientY: number,
  top: number,
  height: number,
): 'before' | 'after' | 'center' {
  if (!(height > 0) || !Number.isFinite(clientY)) return 'center'
  const ratio = (clientY - top) / height
  if (ratio < 0.3) return 'before'
  if (ratio > 0.7) return 'after'
  return 'center'
}

/** 文件夹行落点判定：上半区 before，下半区 after；量不到高度时回退 after。 */
export function freeFolderDropPosition(
  clientY: number,
  top: number,
  height: number,
): 'before' | 'after' {
  if (!(height > 0) || !Number.isFinite(clientY)) return 'after'
  return (clientY - top) / height < 0.5 ? 'before' : 'after'
}
