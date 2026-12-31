/** 
 * @file 侧栏资源面板的纯分组逻辑（510）。
 *
 * 从 `SidebarResourcePanel.tsx` 抽出：该文件只应导出组件（`react-refresh/only-export-components`），
 * 而 `buildSections` 是需要被测试直接调用的纯函数，留在组件文件里会让 Fast Refresh 失效。
 *
 * 本地自定义分组（原 `custom` 模式）已删除：换机即失且与后端分组树（`instance_group_nodes`）
 * 语义重复。此处的分组归属**只读不写**，一切组织归以分组树为准。
 */
import type { TopologyNetwork } from '@/api/topology'
import { envOf, freeTagsOf } from '@/lib/instances/instance-grouping'
import { sidebarInstanceStatus, type StatusFilterKey } from './sidebar-instance-status'
import { groupBranchKey } from '@/lib/instances/instance-group-tree'
import type { InstanceGroupNode } from '@/lib/instances/instance-group'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { StorableInstance, StoredInstance } from '@/lib/console/server-selection'
import {
  instancesInFreeLayout,
  type SidebarFreeFolderNode,
  type SidebarFreeLayout,
} from '@/lib/console/free-layout'

/** 分组行拖拽载荷的 MIME 类型（值只放分组 id）。 */
export const GROUP_DRAG_MIME = 'application/x-jm-instance-group-id'

/** 置顶来源标记的 MIME 类型（值 `global` 或 `folder:<groupId>`）；普通实例行拖拽不带该类型。 */
export const PIN_SCOPE_DRAG_MIME = 'application/x-jm-pin-scope'

/** 分组标记可选颜色键（短标识，与后端 marker 字段 16 字符上限兼容；空串=清除）。 */
export const GROUP_MARKERS = ['gray', 'red', 'orange', 'yellow', 'green', 'blue', 'purple'] as const
export type GroupMarker = (typeof GROUP_MARKERS)[number]

/** 行模型：已加载实例（全量信息）或收藏快照（未加载时的兜底）。 */
export type PanelRow = { kind: 'instance'; inst: InstanceInfo; offline?: boolean } | { kind: 'snapshot'; snap: StoredInstance }

/** 
 * 分组维度（下拉项，持久化到 `jm.sidebar.groupMode`）。
 *
 * 【为什么没有 `pinned` / `name` / `created` 了】这三项本质是**排序**不是分组：
 * - `pinned` 已提升为列表上方**独立的置顶区**（可拖拽放入），不再是一种分组方式；
 * - `name` / `created` 是把全部行排个序，分组结果都只有一段——挪进 {@link SortMode}。
 * `all` 保留排序和筛选，省略分段标题。
 */
export type GroupMode = 'all' | 'free' | 'node' | 'groupTree' | 'network' | 'tag'

export const GROUP_MODES: GroupMode[] = ['all', 'free', 'node', 'groupTree', 'network', 'tag']

/** 默认分组方式：按节点（运维看机器归属最常用）。 */
export const DEFAULT_GROUP_MODE: GroupMode = 'node'

/** 
 * 排序维度（与分组正交，持久化到 `jm.sidebar.sortMode`）。
 *
 * 与分组分开之后，「按节点分组 + 按名称排序」这类组合才表达得出来——此前它们挤在同一个
 * 下拉里，选了按名称就等于放弃分组。
 */
export type SortMode = 'name' | 'created' | 'status' | 'port'

export const SORT_MODES: SortMode[] = ['name', 'created', 'status', 'port']

/** 默认排序：名称升序（与既有行为一致）。 */
export const DEFAULT_SORT_MODE: SortMode = 'name'

/** 段内行比较器：分组决定「分到哪段」，排序决定「段内怎么排」。 */
export function comparatorOf(sort: SortMode): (a: PanelRow, b: PanelRow) => number {
  if (sort === 'port') {
    // 未登记游戏端口的实例和收藏快照排在有效端口之后。
    const port = (row: PanelRow) => {
      const value = row.kind === 'instance' ? row.inst.serverPort : 0
      return Number.isInteger(value) && value > 0 && value <= 65535 ? value : 65536
    }
    return (a, b) => port(a) - port(b) || byName(a, b)
  }
  if (sort === 'created') {
    // 新→旧：创建时间可能缺失（快照行），缺的排最后。
    return (a, b) => {
      const av = a.kind === 'instance' ? a.inst.createdAt : ''
      const bv = b.kind === 'instance' ? b.inst.createdAt : ''
      if (av === bv) return byName(a, b)
      if (!av) return 1
      if (!bv) return -1
      return av < bv ? 1 : -1
    }
  }
  if (sort === 'status') {
    const order: Record<StatusFilterKey, number> = { abnormal: 0, transition: 1, running: 2, stopped: 3 }
    const weight = (row: PanelRow) => order[sidebarInstanceStatus(row).filter]
    return (a, b) => weight(a) - weight(b) || byName(a, b)
  }
  return byName
}

/** 列表的一段（组头 + 行）。 */
export interface PanelSection {
  key: string
  label: string
  rows: PanelRow[]
}

export const rowId = (row: PanelRow): number => (row.kind === 'instance' ? row.inst.id : row.snap.id)
export const rowName = (row: PanelRow): string => (row.kind === 'instance' ? row.inst.name : row.snap.name)
export const rowStatus = (row: PanelRow): string => (row.kind === 'instance' ? row.inst.status : row.snap.status)
export const rowNodeId = (row: PanelRow): number => (row.kind === 'instance' ? row.inst.nodeId : row.snap.nodeId)
export const toStorable = (row: PanelRow): StorableInstance => (row.kind === 'instance' ? row.inst : row.snap)

// 复用本地化比较器，让 game-2 排在 game-10 前；同名实例不受接口返回顺序影响。
const nameCollator = new Intl.Collator(undefined, { numeric: true })

function byName(a: PanelRow, b: PanelRow): number {
  return nameCollator.compare(rowName(a), rowName(b)) || rowId(a) - rowId(b)
}

/** 每个实例只取拓扑顺序中的首个群组，保留群组标识供折叠状态使用。 */
export function firstNetworkByInstance(networks: readonly TopologyNetwork[]): Map<number, TopologyNetwork> {
  const result = new Map<number, TopologyNetwork>()
  for (const network of networks) {
    for (const id of network.memberInstanceIds) {
      if (!result.has(id)) result.set(id, network)
    }
  }
  return result
}

/** 按节点、群组或标签切段，分段标识独立于显示名称和界面语言。 */
export function buildSections(args: {
  rows: PanelRow[]
  mode: GroupMode
  nodeLabelOf: Map<number, string>
  nodeOrder: Map<number, number>
  networkOf: ReadonlyMap<number, TopologyNetwork>
  /** 段内排序（与分组正交）。缺省按名称，与拆分前的行为一致。 */
  sort?: SortMode
  labels: { ungrouped: string }
}): PanelSection[] {
  const { rows, mode, nodeLabelOf, nodeOrder, networkOf, labels, sort = DEFAULT_SORT_MODE } = args
  const compare = comparatorOf(sort)
  if (mode === 'all') return [{ key: 'all', label: '', rows: [...rows].sort(compare) }]
  const buckets = new Map<number | string | null, PanelSection>()
  const labelCounts = new Map<string, number>()
  for (const row of rows) {
    let id: number | string | null = null
    let label = labels.ungrouped
    if (mode === 'node') {
      id = rowNodeId(row)
      label = nodeLabelOf.get(id) || `#${id}`
    } else if (mode === 'network') {
      const network = networkOf.get(rowId(row))
      if (network) {
        id = network.id
        label = network.name || `#${id}`
      }
    } else if (row.kind === 'instance') {
      const tag = envOf(row.inst) || freeTagsOf(row.inst)[0]
      if (tag) {
        id = tag
        label = tag
      }
    }
    const section = buckets.get(id)
    if (section) {
      section.rows.push(row)
    } else {
      // 「未分组」独立占一个键，即使真实的标签或群组也叫这个名字。
      const key = id === null ? `ungrouped:${mode}` : `${mode}:${id}`
      buckets.set(id, { key, label, rows: [row] })
      labelCounts.set(label, (labelCounts.get(label) ?? 0) + 1)
    }
  }

  const entries = [...buckets.entries()]
  entries.sort(([a, left], [b, right]) => {
    if (mode === 'node' && typeof a === 'number' && typeof b === 'number') {
      const ia = nodeOrder.get(a) ?? Number.MAX_SAFE_INTEGER
      const ib = nodeOrder.get(b) ?? Number.MAX_SAFE_INTEGER
      return ia - ib || a - b
    }
    if (a === null || b === null) return a === b ? 0 : a === null ? 1 : -1
    return left.label.localeCompare(right.label) || left.key.localeCompare(right.key)
  })
  return entries.map(([id, section]) => {
    if (id !== null && (labelCounts.get(section.label) ?? 0) > 1) {
      section.label = typeof id === 'number' ? `${section.label} (#${id})` : `“${section.label}”`
    }
    section.rows.sort(compare)
    return section
  })
}

/** 分组树的一行：组头（含层级、折叠态与计数）、文件夹内置顶区头或组内实例。 */
export type GroupTreeLine =
  | {
      kind: 'group'
      key: string
      node: InstanceGroupNode
      depth: number
      count: number
      /** 有可见成员或子组时可展开、折叠。 */
      hasChildren: boolean
      /** 当前是否折叠（折叠时其成员与子组不输出）。 */
      collapsed: boolean
    }
  | {
      kind: 'folder-pin-head'
      key: string
      node: InstanceGroupNode
      depth: number
      /** 文件夹内置顶成员数量。 */
      count: number
      /** 无置顶成员（仅拖动期间出现，显示落点提示）。 */
      empty: boolean
    }
  | {
      kind: 'instance'
      key: string
      node: InstanceGroupNode
      depth: number
      row: PanelRow
      /** 该实例行属于文件夹内置顶区（由 `folderPins` 指定）。 */
      pinScope?: 'folder'
    }

/** 分组的父子邻接表（孤儿节点按根处理，防脏数据成环不可达）。 */
function groupChildrenOf(groupTree: InstanceGroupNode[]): Map<number | null, InstanceGroupNode[]> {
  const ids = new Set(groupTree.map((node) => node.id))
  const childrenOf = new Map<number | null, InstanceGroupNode[]>()
  for (const node of groupTree) {
    const parentId = node.parentId != null && ids.has(node.parentId) ? node.parentId : null
    const list = childrenOf.get(parentId)
    if (list) list.push(node)
    else childrenOf.set(parentId, [node])
  }
  return childrenOf
}

// 只在从根可达的分组里选择归属。折叠不改变成员关系，孤立的循环分支也不能藏起实例。
function reachableGroups(childrenOf: Map<number | null, InstanceGroupNode[]>) {
  const depthById = new Map<number, number>()
  const ordered = [...(childrenOf.get(null) ?? [])]
  for (const group of ordered) {
    if (depthById.has(group.id)) continue
    const parentDepth = group.parentId == null ? undefined : depthById.get(group.parentId)
    depthById.set(group.id, parentDepth == null ? 0 : parentDepth + 1)
    for (const child of childrenOf.get(group.id) ?? []) ordered.push(child)
  }
  return { ordered, depthById }
}

/** 
 * 「按分组」维度：把窗口实例按后端分组树组织成**文件树**（可交互修订）。
 *
 * 【空组可见】默认保留刚建好的空组供拖放。隐藏空组时按当前窗口内整棵子树的计数判断。
 *
 * 【折叠优先】`collapsedGroups` 按 `igroup:<id>`（与分组管理树共用 console store 持久记忆）
 * 判定：折叠的组只输出组头，其成员与子树整枝不输出。
 *
 * 【多组归属】侧栏只显示一行，优先采用仍为直接成员的置顶。无置顶或有多份旧置顶时，
 * 在同等优先级的可达分组中选最深的一组，同层按接口顺序选第一组。
 * 组头计数包含子树内分配到的实例，折叠不改变计数，也不修改后端的多组成员关系。
 */
export function buildGroupTreeLines(args: {
  rows: PanelRow[]
  groupTree: InstanceGroupNode[]
  sort?: SortMode
  /** 聚焦组直接展示内容，忽略自身和祖先的折叠状态。 */
  focusId?: number | null
  hideEmpty?: boolean
  /** 窗口被截断时按可见成员 ID 统计窗口外实例。全局置顶仍在独立区域，不计两次。 */
  countBeyondWindow?: { pinnedIds: ReadonlySet<number> }
  /** 折叠态映射（键 `igroup:<id>`）；缺省全部展开。 */
  collapsedGroups?: Record<string, boolean>
  /** 文件夹内置顶偏好（groupId → 实例 id 列表，顺序即置顶顺序）。 */
  folderPins?: Record<string, number[]>
  /** 当前拖拽中的实例 id：用于空置顶文件夹显示紧凑落点行。 */
  draggingInstanceId?: number | null
}): GroupTreeLine[] {
  const {
    rows, groupTree, collapsedGroups = {}, folderPins = {}, draggingInstanceId = null,
    sort = DEFAULT_SORT_MODE, focusId = null, hideEmpty = false, countBeyondWindow,
  } = args
  if (groupTree.length === 0) return []

  const compare = comparatorOf(sort)
  const childrenOf = groupChildrenOf(groupTree)
  for (const list of childrenOf.values()) list.sort((a, b) => a.sort - b.sort || a.id - b.id)
  // 单独进入文件夹后，仅在当前子树内分配多组成员。其他根目录里的置顶不能遮住此处的成员。
  const focus = focusId == null ? undefined : groupTree.find(group => group.id === focusId)
  if (focus) childrenOf.set(null, [focus])
  const { ordered, depthById } = reachableGroups(childrenOf)

  const rowByInstanceId = new Map<number, PanelRow>()
  for (const row of rows) rowByInstanceId.set(rowId(row), row)

  // 跨组置顶会保留原分组的成员关系。先按用户的置顶选择归属，相同优先级按深度和接口顺序选择。
  const ownerByInstance = new Map<number, { groupId: number; depth: number; pinned: boolean }>()
  for (const group of groupTree) {
    const depth = depthById.get(group.id)
    if (depth === undefined) continue
    const pins = folderPins[String(group.id)]
    const pinnedIds = pins?.length ? new Set(pins) : undefined
    for (const id of group.memberInstanceIds ?? []) {
      if (!rowByInstanceId.has(id) && (!countBeyondWindow || countBeyondWindow.pinnedIds.has(id))) continue
      const pinned = pinnedIds?.has(id) ?? false
      const previous = ownerByInstance.get(id)
      if (previous) {
        if (previous.pinned && !pinned) continue
        if (previous.pinned === pinned && previous.depth >= depth) continue
      }
      ownerByInstance.set(id, { groupId: group.id, depth, pinned })
    }
  }

  // 每个实例只写入一个直接成员表。自底向上累加一次，避免每个组头都重扫整棵子树。
  const members = new Map<number, PanelRow[]>()
  const counts = new Map<number, number>()
  for (const [id, { groupId }] of ownerByInstance) {
    counts.set(groupId, (counts.get(groupId) ?? 0) + 1)
    const row = rowByInstanceId.get(id)
    if (!row) continue
    const list = members.get(groupId)
    if (list) list.push(row)
    else members.set(groupId, [row])
  }
  for (const { id, parentId } of ordered.reverse()) {
    const count = counts.get(id) ?? 0
    if (parentId != null && depthById.has(parentId)) {
      counts.set(parentId, (counts.get(parentId) ?? 0) + count)
    }
  }

  const out: GroupTreeLine[] = []
  const visited = new Set<number>()
  const walk = (nodes: InstanceGroupNode[], depth: number) => {
    for (const node of nodes) {
      if (visited.has(node.id)) continue
      visited.add(node.id)
      const count = counts.get(node.id) ?? 0
      if (hideEmpty && count === 0) continue
      const children = childrenOf.get(node.id) ?? []
      if (depth >= 0) {
        const hasChildren = members.has(node.id) || children.length > 0
        const collapsed = Boolean(collapsedGroups[groupBranchKey(node.id)])
        out.push({ kind: 'group', key: `g:${node.id}`, node, depth, count, hasChildren, collapsed })
        if (collapsed) continue
      }
      // 文件夹内置顶：只展示仍在本组且落在当前窗口内的直接成员，顺序沿用置顶列表顺序。
      const rawPins = folderPins[String(node.id)] ?? []
      const pinnedIds: number[] = []
      const seenPinned = new Set<number>()
      for (const id of rawPins) {
        if (seenPinned.has(id)) continue
        seenPinned.add(id)
        if (rowByInstanceId.has(id) && ownerByInstance.get(id)?.groupId === node.id) pinnedIds.push(id)
      }
      // 置顶成员在上、分隔线在中、普通成员在下。
      for (const id of pinnedIds) {
        const row = rowByInstanceId.get(id)
        if (row) out.push({ kind: 'instance', key: `gpi:${node.id}:${id}`, node, depth, row, pinScope: 'folder' })
      }
      // 分隔线：有置顶成员或正在拖动实例时出现（空态作为落点行）。
      if (pinnedIds.length > 0 || draggingInstanceId != null) {
        out.push({
          kind: 'folder-pin-head',
          key: `gph:${node.id}`,
          node,
          depth,
          count: pinnedIds.length,
          empty: pinnedIds.length === 0,
        })
      }
      for (const row of (members.get(node.id) ?? []).sort(compare)) {
        const id = rowId(row)
        if (seenPinned.has(id)) continue
        out.push({ kind: 'instance', key: `gi:${node.id}:${id}`, node, depth, row })
      }
      if (children.length > 0) walk(children, depth + 1)
    }
  }
  if (focus) walk([focus], -1)
  else walk(childrenOf.get(null) ?? [], 0)
  return out
}

/** 判断 candidateId 是否位于 rootId 的子树内（含 rootId 自身）；对脏数据成环健壮。 */
export function isGroupInSubtree(
  groupTree: InstanceGroupNode[],
  rootId: number,
  candidateId: number,
): boolean {
  return groupSubtreeIds(groupTree, rootId).has(candidateId)
}

/** 每次候选计算只遍历一次源子树，重复引用和异常环都按已访问处理。 */
function groupSubtreeIds(groupTree: InstanceGroupNode[], rootId: number): Set<number> {
  const childrenOf = groupChildrenOf(groupTree)
  const stack = [rootId]
  const seen = new Set<number>()
  while (stack.length > 0) {
    const id = stack.pop()!
    if (seen.has(id)) continue
    seen.add(id)
    for (const child of childrenOf.get(id) ?? []) stack.push(child.id)
  }
  return seen
}

/** 前端防环：能否把 groupId 挂到 newParentId（null=移到根）下。 */
export function canReparentGroup(
  groupTree: InstanceGroupNode[],
  groupId: number,
  newParentId: number | null,
): boolean {
  if (newParentId === null) return true
  if (!groupTree.some((node) => node.id === groupId)) return false
  if (!groupTree.some((node) => node.id === newParentId)) return false
  // 不能挂到自身或自己的子孙下（会形成环）。
  return !isGroupInSubtree(groupTree, groupId, newParentId)
}

/** 前端防环：能否把 sourceId 合并进 targetId（目标不能位于源子树内）。 */
export function canMergeGroupInto(
  groupTree: InstanceGroupNode[],
  sourceId: number,
  targetId: number,
): boolean {
  if (sourceId === targetId) return false
  if (!groupTree.some((node) => node.id === sourceId)) return false
  if (!groupTree.some((node) => node.id === targetId)) return false
  return !isGroupInSubtree(groupTree, sourceId, targetId)
}

/** 合并目标候选：排除源组自身及其子树（避免把源并进自己的子孙）。 */
export function mergeTargetGroups(groupTree: InstanceGroupNode[], sourceId: number): InstanceGroupNode[] {
  if (!groupTree.some((node) => node.id === sourceId)) return []
  const excluded = groupSubtreeIds(groupTree, sourceId)
  return groupTree
    .filter((node) => !excluded.has(node.id))
    .sort((a, b) => a.name.localeCompare(b.name) || a.id - b.id)
}

/** 
 * 侧栏列表的**虚拟化行高**（px）。必须是真实渲染高度的**严格倍数**：
 * - 服务器行 56；
 * - 组头与自由文件夹头均为 32。
 *
 * 【为什么写在这里而不是组件里】行高一旦和 CSS 不一致，窗口算出来的位置就会与实际渲染
 * 逐行累积漂移（千行时可达数千像素，滚动到底部会看到空白）。护栏要求「itemSize 与真实
 * 渲染高度严格一致」，因此把常量与消费它的 CSS 值放在同一个可测真源里，
 * `sidebar-sections` 的单测会断言 `ROW_HEIGHT` 与 `sidebarRowHeight()` 一一对应。
 */
export const SERVER_ROW_HEIGHT = 56
export const GROUP_HEAD_HEIGHT = 32
/** 文件夹内置顶分隔线（纯分隔线 / 空态落点行）高度。 */
export const FOLDER_PIN_HEAD_HEIGHT = 10
/** 自由模式文件夹头（可折叠标题行）高度。 */
export const FREE_FOLDER_HEIGHT = 32

/** 自由模式文件夹折叠记忆键（写入 console store collapsedGroups）。 */
export function freeFolderBranchKey(folderId: string): string {
  return `freefolder:${folderId}`
}

/**
 * 分段列表（按节点、群组、标签等）共用的折叠态键。
 *
 * 分段和后端分组树都存放在同一个 console store 里，因此加上独立前缀，
 * 避免节点名称恰好与分组 id 产生碰撞。键只依赖稳定的 section key，
 * 不把当前行数据写进去，刷新后仍能保持用户的收起选择。
 */
export function sectionBranchKey(sectionKey: string): string {
  return `section:${sectionKey}`
}

/** 
 * 把「分段（sections）」或「文件树（tree）」两种渲染形态铺平成**一条可虚拟化的行序列**。
 *
 * 两种形态此前各写一遍 `map`，虚拟化后如果继续分叉就会有两套窗口计算——合并成扁平行模型后，
 * 窗口只算一次，渲染时按 `kind` 分派即可（组头/服务器行高度不同，走变高模式 `virtualWindowVaried`）。
 *
 * `mode === 'groupTree'` 走文件树分支，其余走分段分支；两者互斥（`treeLines` 在其它维度为空）。
 */
export type SidebarFlatLine =
  | {
      kind: 'section-head'
      key: string
      /** 直接用于折叠持久化的键，避免渲染层从行 key 反向解析。 */
      branchKey: string
      label: string
      count: number
      collapsed: boolean
    }
  | {
      kind: 'group-branch'
      key: string
      node: InstanceGroupNode
      label: string
      depth: number
      count: number
      hasChildren: boolean
      collapsed: boolean
    }
  | {
      kind: 'folder-pin-head'
      key: string
      node: InstanceGroupNode
      depth: number
      count: number
      empty: boolean
    }
  | {
      kind: 'free-folder'
      key: string
      folder: SidebarFreeFolderNode
      label: string
      count: number
      collapsed: boolean
    }
  | {
      kind: 'free-folder-pin-head'
      key: string
      folder: SidebarFreeFolderNode
      count: number
      empty: boolean
    }
  | {
      kind: 'server'
      key: string
      row: PanelRow
      indent: number
      groupId?: number
      /** 自由模式下所在文件夹 id（不在文件夹内为缺省）。 */
      folderId?: string
      pinScope?: 'folder'
    }

/**
 * 自由模式行构建：按个人布局输出文件夹头、文件夹内置顶头、实例行；
 * 布局中未加载 / 被筛选隐藏的条目保留在布局里但不输出行。
 *
 * 当前窗口内可见（`rows` 已剔除全局置顶与状态筛选掉的行）但尚未纳入布局的实例，
 * 动态追加到根列表末尾参与展示。只改名称、置顶等属性时不把整个窗口写回布局。
 */
export function buildFreeLayoutLines(args: {
  rows: PanelRow[]
  layout: SidebarFreeLayout
  /** 折叠态映射（键 `freefolder:<id>`）；缺省全部展开。 */
  collapsedGroups?: Record<string, boolean>
  /** 正在拖拽的实例 id：用于展开空文件夹置顶头的落点行。 */
  draggingInstanceId?: number | null
}): SidebarFlatLine[] {
  const { rows, layout, collapsedGroups = {}, draggingInstanceId = null } = args
  const rowByInstanceId = new Map<number, PanelRow>()
  for (const row of rows) rowByInstanceId.set(rowId(row), row)

  const out: SidebarFlatLine[] = []
  // 文件夹级置顶（folderPinned=true）优先显示在最前，保持各自相对顺序；其余按原顺序。
  const orderedRoot = [
    ...layout.root.filter((node) => node.type === 'folder' && node.folderPinned === true),
    ...layout.root.filter((node) => !(node.type === 'folder' && node.folderPinned === true)),
  ]
  for (const node of orderedRoot) {
    if (node.type === 'instance') {
      const row = rowByInstanceId.get(node.instanceId)
      if (row) {
        out.push({
          kind: 'server',
          key: `free:i:${node.instanceId}`,
          row,
          indent: 0,
        })
      }
      continue
    }

    // 文件夹头：计数只算当前窗口内可见成员（与分组树口径一致），空文件夹也显示。
    const visibleMemberIds = node.items.filter((id) => rowByInstanceId.has(id))
    const collapsed = Boolean(collapsedGroups[freeFolderBranchKey(node.id)])
    out.push({
      kind: 'free-folder',
      key: `free:folder:${node.id}`,
      folder: node,
      label: node.name,
      count: visibleMemberIds.length,
      collapsed,
    })
    if (collapsed) continue

    const pinnedVisible: number[] = []
    const seenPinned = new Set<number>()
    for (const id of node.pinned ?? []) {
      if (seenPinned.has(id) || !node.items.includes(id)) continue
      seenPinned.add(id)
      if (rowByInstanceId.has(id)) pinnedVisible.push(id)
    }
    const pinnedSet = new Set(pinnedVisible)
    for (const id of pinnedVisible) {
      const row = rowByInstanceId.get(id)
      if (row) {
        out.push({
          kind: 'server',
          key: `free:fpi:${node.id}:${id}`,
          row,
          indent: 1,
          folderId: node.id,
          pinScope: 'folder',
        })
      }
    }
    // 分隔线位于置顶成员与普通成员之间；无置顶但拖动实例时作为顶部空落点行。
    if (pinnedVisible.length > 0 || draggingInstanceId != null) {
      out.push({
        kind: 'free-folder-pin-head',
        key: `free:fph:${node.id}`,
        folder: node,
        count: pinnedVisible.length,
        empty: pinnedVisible.length === 0,
      })
    }
    for (const id of node.items) {
      if (pinnedSet.has(id)) continue
      const row = rowByInstanceId.get(id)
      if (row) {
        out.push({
          kind: 'server',
          key: `free:fi:${node.id}:${id}`,
          row,
          indent: 1,
          folderId: node.id,
        })
      }
    }
  }

  // 可见但未纳入布局的实例动态追加到根末尾。
  const placed = instancesInFreeLayout(layout)
  for (const row of rows) {
    const id = rowId(row)
    if (placed.has(id)) continue
    out.push({ kind: 'server', key: `free:u:${id}`, row, indent: 0 })
  }
  return out
}

/** 末尾的未分组段按可达成员关系计算，不能从已折叠的渲染行反推。 */
export function buildUngroupedLines(args: {
  rows: PanelRow[]
  groupTree: InstanceGroupNode[]
  collapsedGroups?: Record<string, boolean>
  sort?: SortMode
  label: string
}): SidebarFlatLine[] {
  const { rows, groupTree, collapsedGroups = {}, sort = DEFAULT_SORT_MODE, label } = args
  const remaining = new Map(rows.map((row) => [rowId(row), row]))
  if (!remaining.size) return []
  const { ordered } = reachableGroups(groupChildrenOf(groupTree))
  for (const node of ordered) {
    for (const id of node.memberInstanceIds ?? []) remaining.delete(id)
    if (!remaining.size) return []
  }
  const section = { key: 'ungrouped:groupTree', label, rows: [...remaining.values()].sort(comparatorOf(sort)) }
  return flattenSections([section], collapsedGroups)
}

export function flattenSidebarLines(args: {
  mode: GroupMode
  sections: PanelSection[]
  treeLines: GroupTreeLine[]
  /** 自由模式行（由 `buildFreeLayoutLines` 生成）。 */
  freeLines?: SidebarFlatLine[]
  /** 按节点/群组/标签分段时，各分段的折叠态。 */
  collapsedSections?: Record<string, boolean>
}): SidebarFlatLine[] {
  const { mode, sections, treeLines, freeLines = [], collapsedSections = {} } = args
  if (mode === 'free') return freeLines
  if (mode === 'groupTree') {
    return treeLines.map((line): SidebarFlatLine => {
      if (line.kind === 'group') {
        return {
          kind: 'group-branch',
          key: line.key,
          node: line.node,
          label: line.node.name,
          depth: line.depth,
          count: line.count,
          hasChildren: line.hasChildren,
          collapsed: line.collapsed,
        }
      }
      if (line.kind === 'folder-pin-head') {
        return {
          kind: 'folder-pin-head',
          key: line.key,
          node: line.node,
          depth: line.depth,
          count: line.count,
          empty: line.empty,
        }
      }
      // 树里的实例缩进随组深度递进：根组下的实例缩进 1，子组下缩进 2，与组头缩进形成阶梯。
      return {
        kind: 'server',
        key: line.key,
        row: line.row,
        indent: line.depth + 1,
        groupId: line.node.id,
        ...(line.pinScope === 'folder' ? { pinScope: 'folder' as const } : {}),
      }
    })
  }
  return flattenSections(sections, collapsedSections)
}

function flattenSections(sections: PanelSection[], collapsedSections: Record<string, boolean>): SidebarFlatLine[] {
  const out: SidebarFlatLine[] = []
  for (const section of sections) {
    if (section.label !== '') {
      const collapsed = collapsedSections[sectionBranchKey(section.key)] === true
      out.push({
        kind: 'section-head',
        key: `${section.key}:head`,
        branchKey: sectionBranchKey(section.key),
        label: section.label,
        count: section.rows.length,
        collapsed,
      })
      if (collapsed) continue
    }
    for (const row of section.rows) {
      out.push({ kind: 'server', key: `${section.key}:${row.kind}:${rowId(row)}`, row, indent: 0 })
    }
  }
  return out
}
