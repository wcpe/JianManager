/** 
 * @file SidebarResourcePanel：侧栏「资源」面板（重构件）——搜索与视图工具条 + 服务器列表。
 *
 * 结构（自上而下）：
 * 1. **工具条**包含搜索（服务端 `q`，防抖在接线层）、分组方式和筛选与排序菜单。
 * 2. **服务器列表**：按所选分组方式分段渲染（组头 + 行）；行悬停出「置顶/取消置顶」，
 *    悬停预览卡（HoverCard）展示缩略信息（状态/节点:端口/类型/角色/标签/创建时间）。
 *
 * 取数边界（性能判据）：列表是**有界窗口**（接线层 pageSize 上限 + 服务端 `q` 搜索），
 * 不是千级全量列举；截断时给出明确提示（护栏要求）。收藏/最近沿用既有 store（240）。
 *
 * 受控边界：数据（instances/nodes/query）由接线层注入；本地交互状态（分组方式/筛选）
 * 自持；偏好写入经 `lib/console/*`（localStorage 外部 store，无请求、无路由）。
 *
 * 【510】本地自定义分组（原 `custom` 模式，存 localStorage）已删除：换机即失且与后端
 * 分组树（`instance_group_nodes`）语义重复。分组归属一律以后端分组树为准。
 */
import {
  useLayoutEffect,
  useMemo,
  useState,
  type DragEvent as ReactDragEvent,
  type ReactNode,
} from 'react'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ArrowUpToLine,
  Check,
  ArrowRight,
  FolderOpen,
  ChevronRight,
  Copy,
  Ellipsis,
  Folder,
  FolderInput,
  FolderMinus,
  FolderPlus,
  Hash,
  Merge,
  Palette,
  Pencil,
  Pin,
  Play,
  RotateCw,
  Square,
  Tag,
  Trash2,
} from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
// MIME 常量放在共享模块：聊天框也要识别同一种拖拽。两处字面量一旦漂移
// 会静默失配（表现为「拖了没反应」且无任何日志），故只留一处真源。
import { SERVER_DRAG_MIME, readServerDragId } from '@/lib/assistant/server-drag'
import { Badge } from '@jianmanager/ui/components/badge'
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from '@jianmanager/ui/components/context-menu'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { HoverCard, HoverCardContent, HoverCardTrigger } from '@jianmanager/ui/components/hover-card'
import { Input } from '@jianmanager/ui/components/input'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import {
  ScrollableDialogBody,
  scrollableDialogContentClass,
} from '@jianmanager/ui/components/scrollable-dialog'
import { runtimeDriftOf } from '@/lib/runtime-assets/runtime-drift'
import { SidebarInstanceStatus } from './SidebarInstanceStatus'
import { RoleBadge } from '@/components/views/instances/InstanceTableParts'
import InstanceTagsDialog from '@/components/views/instances/InstanceTagsDialog'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { sidebarInstanceStatus, sidebarLifecycleControls, type StatusFilterKey } from '@/lib/console/sidebar-instance-status'
import type { TopologyNetwork } from '@/api/topology'
import { purposeBadgeKey, envOf, freeTagsOf, parseTags } from '@/lib/instances/instance-grouping'
import {
  editableTagsOf,
  lockedTagsOf,
  mergeEditedTags,
} from '@/lib/instances/instance-tags'
import { groupPathOf } from '@/lib/instances/instance-group-path'
import { groupBranchKey } from '@/lib/instances/instance-group-tree'
import { copyToClipboard } from '@/lib/shared/clipboard'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { InstanceMetricSnapshot } from '@/components/views/instances/InstanceRowMetrics'
import { useInstanceWindowMetrics } from '@/components/views/instances/useInstanceWindowMetrics'
import type { NodeInfo } from '@/lib/nodes/node-types'
import type { StorableInstance } from '@/lib/console/server-selection'
import {
  pinFavoriteServer,
  toggleFavoriteServer,
  unpinFavoriteServer,
  useFavoriteServers,
} from '@/lib/console/server-selection'
import {
  isFolderPinned,
  pinInstanceToFolder,
  removeInstanceFromAllFolderPins,
  unpinInstanceFromFolder,
  useFolderPins,
} from '@/lib/console/folder-pins'
import {
  FREE_LAYOUT_MIME,
  appendUnplacedInstances,
  freeLayoutFits,
  layoutThroughTarget,
  autoFreeFolderName,
  createEmptyFreeFolder,
  deleteFreeFolder,
  findFreeFolder,
  foldInstancesIntoFreeFolder,
  freeFolderDropPosition,
  freeInstanceDropPosition,
  moveFolderInRoot,
  moveInstanceRelative,
  moveInstanceToFolder,
  moveInstanceToRoot,
  normalizeSidebarFreeLayout,
  pinInstanceInFreeFolder,
  readFreeDragPayload,
  renameFreeFolder,
  serializeFreeDragPayload,
  setFreeFolderPinned,
  unpinInstanceInFreeFolder,
  type FreeDragPayload,
  type FreeDropPosition,
  type SidebarFreeFolderNode,
  type FreeLayoutEdit,
  type SidebarFreeLayout,
} from '@/lib/console/free-layout'
import {
  DEFAULT_GROUP_MODE,
  DEFAULT_SORT_MODE,
  FOLDER_PIN_HEAD_HEIGHT,
  FREE_FOLDER_HEIGHT,
  GROUP_DRAG_MIME,
  GROUP_HEAD_HEIGHT,
  GROUP_MARKERS,
  GROUP_MODES,
  PIN_SCOPE_DRAG_MIME,
  SERVER_ROW_HEIGHT,
  SORT_MODES,
  buildFreeLayoutLines,
  buildGroupTreeLines,
  buildUngroupedLines,
  buildSections,
  canMergeGroupInto,
  canReparentGroup,
  flattenSidebarLines,
  freeFolderBranchKey,
  mergeTargetGroups,
  rowId,
  rowName,
  rowNodeId,
  toStorable,
  type GroupMode,
  type PanelRow,
  type SidebarFlatLine,
  type SortMode,
} from '@/lib/console/sidebar-sections'
import { useSidebarDragScroll } from './use-sidebar-drag-scroll'
import { useVirtualRows } from '@/lib/shared/virtual-list'
import { INSTANCE_KIND_LABEL_KEY, instanceKindOf } from '@/lib/instances/instance-kind'
import {
  formatCpuPct,
  formatMemGb,
  formatPlayers,
  formatPlayersRatio,
  formatTps,
} from '@/lib/console/metric-display'
import type { InstanceGroupNode } from '@/lib/instances/instance-group'
import { useAuthStore } from '@/stores/auth'
import { readLastTabForInstance } from '@/lib/instances/instance-metric-prefs'
import { FolderLocation, ServerListToolbar } from './ServerListToolbar'
import { TAB_LABEL_KEY } from '@/lib/instances/instance-console-tabs'

/** 环境值的用户界面文案。未知值保留原值，方便识别自定义环境。 */
const ENVIRONMENT_LABEL_KEY = new Map(Object.entries({
  prod: 'sidebarResource.environmentProd',
  production: 'sidebarResource.environmentProd',
  dev: 'sidebarResource.environmentDev',
  development: 'sidebarResource.environmentDev',
  test: 'sidebarResource.environmentTest',
  testing: 'sidebarResource.environmentTest',
  stage: 'sidebarResource.environmentStaging',
  staging: 'sidebarResource.environmentStaging',
  preprod: 'sidebarResource.environmentStaging',
  'pre-prod': 'sidebarResource.environmentStaging',
}))

function environmentDisplayOf(raw: string, translate: (key: string) => string): string {
  const value = raw.trim()
  if (!value) return ''
  const key = ENVIRONMENT_LABEL_KEY.get(value.toLowerCase())
  return key ? translate(key) : value
}

/** 自由标签可能与本地化后的环境名称相同，去重后再截取，给其他标签留出位置。 */
function displayTagsOf(inst: InstanceInfo | undefined, translate: (key: string) => string) {
  const environment = inst ? envOf(inst) : ''
  const badge = purposeBadgeKey(inst?.labels)
  const environmentLabel = badge ? translate(badge)
    : environmentDisplayOf(environment, translate)
  const tags = new Set(inst ? freeTagsOf(inst) : [])
  tags.delete('')
  tags.delete(environmentLabel)
  return { environment, environmentLabel, tags: [...tags] }
}

/** 分组标记颜色 → 圆点样式（未知标记回退中性灰）。 */
const MARKER_DOT_CLASS: Record<string, string> = {
  gray: 'bg-zinc-400',
  red: 'bg-red-500',
  orange: 'bg-orange-500',
  yellow: 'bg-yellow-500',
  green: 'bg-emerald-500',
  blue: 'bg-blue-500',
  purple: 'bg-violet-500',
}

/** 分组标记颜色 → 行描边色（用户要求显示色点/描边）。 */
const MARKER_BORDER_COLOR: Record<string, string> = {
  gray: '#a1a1aa',
  red: '#ef4444',
  orange: '#f97316',
  yellow: '#eab308',
  green: '#10b981',
  blue: '#3b82f6',
  purple: '#8b5cf6',
}

/** 分组标记颜色 → 文案键。 */
const MARKER_LABEL_KEY: Record<string, string> = {
  gray: 'sidebarResource.markerGray',
  red: 'sidebarResource.markerRed',
  orange: 'sidebarResource.markerOrange',
  yellow: 'sidebarResource.markerYellow',
  green: 'sidebarResource.markerGreen',
  blue: 'sidebarResource.markerBlue',
  purple: 'sidebarResource.markerPurple',
}

/** 标记圆点样式（空串/未知回退中性色；空串时不渲染）。 */
function markerDotClass(marker: string | undefined): string {
  if (!marker) return ''
  return MARKER_DOT_CLASS[marker] ?? 'bg-muted-foreground/50'
}

/** 实例生命周期操作类型（菜单触发二次确认时使用）。 */
type LifecycleOp = 'start' | 'stop' | 'restart'

/** 提示通道：视图算好文案交接线层展示（本包不弹 toast）。 */
export type SidebarResourceNotice = (kind: 'success' | 'error', message: string) => void

/**
 * 侧栏资源面板的写动作注入面（由应用接线层注入）。
 * 视图不取数、不发请求、不弹 toast；分组/标签/生命周期/权限全部经此注入。
 */
export interface SidebarResourceActions {
  /** console store 持久化分组树、自由文件夹与列表分段的折叠态。 */
  collapsedGroups: Record<string, boolean>
  onToggleGroupCollapsed: (branchKey: string) => void
  /** 创建分组（parentId 省略/null=根分组）；可返回新建分组 id 供后续加入成员。 */
  onCreateGroup: (payload: {
    name: string
    parentId?: number | null
  }) => Promise<{ id?: number } | void>
  /** 改名 / 移动父 / 设置或清除标记（marker 空串=清除）。 */
  onUpdateGroup: (payload: {
    id: number
    name?: string
    parentId?: number | null
    marker?: string
  }) => Promise<void>
  onDeleteGroup: (id: number) => Promise<void>
  onMergeGroups: (payload: {
    id: number
    targetGroupId: number
  }) => Promise<{ movedMembers?: number; duplicateMembers?: number; movedChildren?: number } | void>
  onAddGroupMembers: (payload: {
    id: number
    instanceIds: number[]
  }) => Promise<{ added?: number } | void>
  onRemoveGroupMembers: (payload: { id: number; instanceIds: number[] }) => Promise<void>
  /** 保存实例标签（调用方已完成 env/region/zone 合并）。 */
  onUpdateTags: (payload: { id: number; tags: string[]; expectedTags: string[] }) => Promise<void>
  onStartInstance: (id: number) => void
  onStopInstance: (id: number) => void
  onRestartInstance: (id: number) => void
  /** 权限快照：instance.write / instance.operate。 */
  canWrite: boolean
  canOperate: boolean
  notify: SidebarResourceNotice
}

/** 从请求错误里提取后端可读原因（如重名/防环/非空拒删/无权限），没有则用兜底文案。 */
function apiErrorMessage(err: unknown, fallback: string): string {
  const message = (err as { response?: { data?: { message?: unknown } } })?.response?.data?.message
  return typeof message === 'string' && message.trim() ? message.trim() : fallback
}

/** 置顶拖拽来源：全局置顶、某分组（数字 id）或自由模式某文件夹（字符串 id）。 */
type PinDragScope =
  | { kind: 'global' }
  | { kind: 'folder'; groupId: number }
  | { kind: 'freeFolder'; folderId: string }

/**
 * 读取置顶拖拽来源标记（`PIN_SCOPE_DRAG_MIME`）。
 * 只在 drop 阶段读取——dragover 阶段 `getData()` 取不到值（只能看 `types`）。
 * 数字段沿用旧的分组置顶格式 `folder:<groupId>`；自由文件夹用 `folder:<folderId>`。
 */
function readPinDragScope(dataTransfer: DataTransfer | null): PinDragScope | null {
  if (!dataTransfer) return null
  const raw = dataTransfer.getData(PIN_SCOPE_DRAG_MIME)
  if (raw === 'global') return { kind: 'global' }
  const matched = /^folder:(.+)$/.exec(raw)
  if (!matched) return null
  const value = matched[1] ?? ''
  if (/^\d+$/.test(value)) {
    const groupId = Number.parseInt(value, 10)
    return Number.isFinite(groupId) && groupId > 0 ? { kind: 'folder', groupId } : null
  }
  return value.length > 0 ? { kind: 'freeFolder', folderId: value } : null
}

/** 生成自由文件夹唯一 id（优先 crypto.randomUUID，测试/旧环境回退时间戳+随机数）。 */
function newFreeFolderId(): string {
  try {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
      return crypto.randomUUID()
    }
  } catch {
    // 忽略：回退到下方兜底 id。
  }
  return `f-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
}

/** 分组偏好键（jm.* 前缀：新键统一口径）。 */
const GROUP_MODE_KEY = 'jm.sidebar.groupMode'
/** 排序偏好键：与分组正交，单独持久化。 */
const SORT_MODE_KEY = 'jm.sidebar.sortMode'

/** 
 * 拖拽负载的 MIME 类型。
 *
 * 自定义类型（而非 `text/plain`）：置顶区据此判断「这次拖的是服务器行」，
 * 不会把外部拖进来的文本/文件误当成置顶操作。值只放实例 id。
 */
function readStoredMode(): GroupMode {
  try {
    const value = localStorage.getItem(GROUP_MODE_KEY)
    return GROUP_MODES.includes(value as GroupMode) ? (value as GroupMode) : DEFAULT_GROUP_MODE
  } catch {
    return DEFAULT_GROUP_MODE
  }
}

/** 读排序偏好（历史值 `name`/`created` 仍在 `SORT_MODES` 内，无需迁移）。 */
function readStoredSort(): SortMode {
  try {
    const value = localStorage.getItem(SORT_MODE_KEY)
    return SORT_MODES.includes(value as SortMode) ? (value as SortMode) : DEFAULT_SORT_MODE
  } catch {
    return DEFAULT_SORT_MODE
  }
}

export interface SidebarResourcePanelProps {
  /** 已加载的实例窗口（服务端搜索落定后）。 */
  instances: InstanceInfo[]
  /** 节点列表（分组头/悬停卡取节点名）。 */
  nodes: NodeInfo[]
  /** 服务端搜索落定值（受控；防抖在接线层）。 */
  query: string
  groupState?: 'pending' | 'failed' | 'ready'
  folderFocus?: { id: number | null; onChange: (id: number | null) => void }
  pending?: boolean
  searchFailed?: boolean
  onQueryChange: (value: string) => void
  /** 已加载条数（截断提示用）。 */
  loadedCount: number
  /** 权威总数（截断提示用）。 */
  totalCount?: number
  /** 实例所属的首个拓扑群组。 */
  networkOf: ReadonlyMap<number, TopologyNetwork>
  /** 后端组织分组树（「按分组」分组方式用；`GET /instance-groups` 的扁平节点）。 */
  groupTree: InstanceGroupNode[]
  /** 打开服务器（接线层负责导航与「最近打开」记账）。 */
  onOpen: (inst: StorableInstance) => void
  /** 接入持久化后，undefined 表示尚未成功读取，不能当成空布局写回。 */
  freeLayout?: SidebarFreeLayout
  onRetryFreeLayout?: () => void
  /** 传递操作，保存层将它应用到最新已确认的布局；缺省时仅本地演示。 */
  onSaveFreeLayout?: (edit: FreeLayoutEdit) => Promise<void>
  /** 当前路由选中的实例 id（用于行高亮；null/缺省表示无选中）。 */
  activeInstanceId?: number | null
  /** 分组 / 标签 / 生命周期写动作、权限与 toast 回执（应用接线层注入）。 */
  actions: SidebarResourceActions
}

/** 
 * 侧栏资源面板：**搜索 + 筛选 + 一个分组方式下拉 + 服务器列表**，另加常驻置顶段。
 *
 * 【为什么只剩这些】此前尝试过「固定三段（置顶 / 分组树 / 标签）」，结论是标签是次要维度，
 * 平铺或折叠都会挤占侧栏；分组树常驻则把侧栏变成第二棵树。侧栏的职责是**快速定位一台服务器**，
 * 故收敛为：置顶（少量）、分组方式（下拉选一个维度）、列表（按该维度分段）。
 */
export function SidebarResourcePanel({
  instances,
  nodes,
  query,
  onQueryChange,
  folderFocus,
  groupState = 'ready',
  pending: searchPending = false,
  searchFailed: instanceSearchFailed = false,
  loadedCount,
  totalCount,
  networkOf,
  groupTree,
  onOpen,
  freeLayout,
  onSaveFreeLayout,
  onRetryFreeLayout,
  activeInstanceId = null,
  actions,
}: SidebarResourcePanelProps) {
  const { t } = useTranslation()
  const [statusFilter, setStatusFilter] = useState<Set<StatusFilterKey>>(() => new Set())
  const [selectedMode, setMode] = useState<GroupMode>(readStoredMode)
  const [localFolder, setLocalFolder] = useState<number | null>(null)
  const { id: focusId, onChange: setFocusId } = folderFocus ?? { id: localFolder, onChange: setLocalFolder }
  // 搜索由接线层请求全局结果，临时平铺以免目标藏在折叠的分支中。
  const searching = query.trim().length > 0
  const mode = searching ? 'all' : selectedMode
  const pending = searchPending || (mode === 'groupTree' && groupState === 'pending')
  const searchFailed = instanceSearchFailed || (mode === 'groupTree' && groupState === 'failed')
  const path = useMemo(
    () => mode === 'groupTree' && focusId != null ? groupPathOf(groupTree, focusId) : [],
    [mode, groupTree, focusId],
  )
  const currentFolder = path.at(-1)
  const hasFilter = statusFilter.size > 0
  const truncated = totalCount !== undefined && loadedCount < totalCount
  const [sort, setSort] = useState<SortMode>(readStoredSort)
  /** 拖拽中的服务器（原生 HTML5 拖拽：`dataTransfer` 只需带 id）。 */
  const [draggingId, setDraggingId] = useState<number | null>(null)
  /** 拖拽中的分组 id（用于嵌套/移到根与前端防环）。 */
  const [draggingGroupId, setDraggingGroupId] = useState<number | null>(null)
  /** 当前高亮的分组落点 id。 */
  const [dropTargetGroupId, setDropTargetGroupId] = useState<number | null>(null)
  /** 置顶区是否处于拖放高亮（`dragover` 期间为 true）。 */
  const [pinDropActive, setPinDropActive] = useState(false)
  /** 当前高亮的文件夹内置顶落点（分组 id）。 */
  const [dropTargetFolderPinId, setDropTargetFolderPinId] = useState<number | null>(null)
  /** 自由模式拖拽源（实例/文件夹，面板持有）。 */
  const [freeDrag, setFreeDrag] = useState<FreeDragPayload | null>(null)
  /** 自由模式当前落点（行 key + 位置）。 */
  const [freeDropTarget, setFreeDropTarget] = useState<{
    key: string
    position: FreeDropPosition
  } | null>(null)
  /** 非自由模式下「实例拖到实例行/全局置顶行聚合」的当前落点高亮键。 */
  const [mergeDropKey, setMergeDropKey] = useState<string | null>(null)
  const layoutReady = !onSaveFreeLayout || freeLayout !== undefined
  const [demoLayout, setDemoLayout] = useState(() => normalizeSidebarFreeLayout(onSaveFreeLayout ? undefined : freeLayout))
  const freeLayoutState = onSaveFreeLayout && freeLayout ? freeLayout : demoLayout
  /** 自由模式文件夹对话框（新建/重命名）。 */
  const [folderDialog, setFolderDialog] = useState<
    { mode: 'create' } | { mode: 'rename'; folderId: string; current: string } | null
  >(null)
  const [folderName, setFolderName] = useState('')
  const [folderSubmitting, setFolderSubmitting] = useState(false)
  /** 分组名对话框（新建根/新建子组/重命名）。 */
  const [groupDialog, setGroupDialog] = useState<
    | { mode: 'create-root' }
    | { mode: 'create-child'; parentId: number; parentName: string }
    | { mode: 'rename'; id: number; current: string }
    | null
  >(null)
  const [groupName, setGroupName] = useState('')
  const [groupSubmitting, setGroupSubmitting] = useState(false)
  /** 合并对话框（源分组 + 目标分组选择）。 */
  const [mergeDialog, setMergeDialog] = useState<{ source: InstanceGroupNode } | null>(null)
  const [mergeTargetId, setMergeTargetId] = useState<number | null>(null)
  const [mergeSubmitting, setMergeSubmitting] = useState(false)
  /** 标签编辑对话框目标（保存原始标签，合并时保留 region:/zone:）。 */
  const [tagsTarget, setTagsTarget] = useState<{
    id: number
    name: string
    tags: string[]
    labels?: InstanceInfo['labels']
  } | null>(null)
  const [tagsSaving, setTagsSaving] = useState(false)
  /** 生命周期操作二次确认目标（启停重启先弹 DangerConfirm，确认后才调用 action）。 */
  const [lifecycleConfirm, setLifecycleConfirm] = useState<{
    id: number
    name: string
    op: LifecycleOp
  } | null>(null)

  const favorites = useFavoriteServers()
  const folderPins = useFolderPins()

  /** 拖拽态收尾：拖拽结束/取消时把所有落点高亮一并清掉。 */
  const handleDragStateChange = (id: number | null) => {
    setDraggingId(id)
    setMergeDropKey(null)
    if (id === null) {
      setDropTargetFolderPinId(null)
      setDropTargetGroupId(null)
      setPinDropActive(false)
      setFreeDrag(null)
      setFreeDropTarget(null)
    }
  }

  const toggleStatusFilter = (key: StatusFilterKey) => {
    setStatusFilter((prev) => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const changeMode = (next: GroupMode) => {
    if (searching) onQueryChange('')
    setFocusId(null)
    setMode(next)
    try {
      localStorage.setItem(GROUP_MODE_KEY, next)
    } catch {
      // localStorage 不可用（隐私模式等）：仅本会话生效，不阻断交互。
    }
  }

  const changeSort = (next: SortMode) => {
    setSort(next)
    try {
      localStorage.setItem(SORT_MODE_KEY, next)
    } catch {
      // 同上：不可持久化不影响本次交互。
    }
  }

  const loadedById = useMemo(() => new Map(instances.map((inst) => [inst.id, inst])), [instances])
  const nodeLabelOf = useMemo(() => new Map(nodes.map((node) => [node.id, node.name])), [nodes])
  /** 按 id 取实例名（当前窗口优先，未加载的收藏回落收藏快照）。 */
  const nameOfInstance = (id: number): string =>
    loadedById.get(id)?.name ?? favorites.find((item) => item.id === id)?.name ?? `#${id}`
  /** 按 id 取可收藏快照（拖入全局置顶区时用）。 */
  const storableOfInstance = (id: number): StorableInstance | null => {
    const inst = loadedById.get(id)
    if (inst) return toStorable({ kind: 'instance', inst })
    return favorites.find((item) => item.id === id) ?? null
  }
  const nodeOrder = useMemo(() => new Map(nodes.map((node, index) => [node.id, index])), [nodes])
  const nodeById = useMemo(() => new Map(nodes.map((node) => [node.id, node])), [nodes])

  const notify = actions.notify

  const openCreateRootDialog = () => {
    setGroupName('')
    setGroupDialog({ mode: 'create-root' })
  }
  const openCreateChildDialog = (node: InstanceGroupNode) => {
    setGroupName('')
    setGroupDialog({ mode: 'create-child', parentId: node.id, parentName: node.name })
  }
  const openRenameGroupDialog = (node: InstanceGroupNode) => {
    setGroupName(node.name)
    setGroupDialog({ mode: 'rename', id: node.id, current: node.name })
  }

  const submitGroupDialog = async () => {
    const trimmed = groupName.trim()
    if (!trimmed || !groupDialog || !actions.canWrite) return
    setGroupSubmitting(true)
    try {
      if (groupDialog.mode === 'create-root') {
        await actions.onCreateGroup({ name: trimmed })
        notify('success', t('sidebarResource.groupCreated'))
      } else if (groupDialog.mode === 'create-child') {
        await actions.onCreateGroup({ name: trimmed, parentId: groupDialog.parentId })
        notify('success', t('sidebarResource.groupCreated'))
      } else {
        await actions.onUpdateGroup({ id: groupDialog.id, name: trimmed })
        notify('success', t('sidebarResource.groupRenamed'))
      }
      setGroupDialog(null)
    } catch (err) {
      notify('error', apiErrorMessage(err, t(groupDialog.mode === 'rename' ? 'instanceGroups.renameFailed' : 'instanceGroups.createFailed')))
    } finally {
      setGroupSubmitting(false)
    }
  }

  const updateGroup = async (
    id: number,
    patch: { parentId?: number | null; marker?: string; name?: string },
    successKey: string,
  ): Promise<boolean> => {
    if (!actions.canWrite) return false
    try {
      await actions.onUpdateGroup({ id, ...patch })
      notify('success', t(successKey))
      return true
    } catch (err) {
      notify('error', apiErrorMessage(err, t('sidebarResource.groupUpdateFailed')))
      return false
    }
  }

  const handleDeleteGroup = async (node: InstanceGroupNode) => {
    if (!actions.canWrite) return
    try {
      await actions.onDeleteGroup(node.id)
      notify('success', t('instanceGroups.deleted'))
    } catch (err) {
      notify('error', apiErrorMessage(err, t('instanceGroups.deleteNotEmpty')))
    }
  }

  const openMergeDialog = (node: InstanceGroupNode) => {
    if (!actions.canWrite) return
    setMergeTargetId(null)
    setMergeDialog({ source: node })
  }

  const submitMerge = async () => {
    if (!mergeDialog || mergeTargetId == null || !actions.canWrite) return
    if (!canMergeGroupInto(groupTree, mergeDialog.source.id, mergeTargetId)) {
      notify('error', t('sidebarResource.cycleForbidden'))
      return
    }
    setMergeSubmitting(true)
    try {
      const res = await actions.onMergeGroups({ id: mergeDialog.source.id, targetGroupId: mergeTargetId })
      if (res) {
        notify(
          'success',
          t('sidebarResource.mergeSuccessDetail', {
            members: res.movedMembers ?? 0,
            duplicates: res.duplicateMembers ?? 0,
            children: res.movedChildren ?? 0,
          }),
        )
      } else {
        notify('success', t('sidebarResource.mergeSuccess'))
      }
      setMergeDialog(null)
      setMergeTargetId(null)
    } catch (err) {
      notify('error', apiErrorMessage(err, t('sidebarResource.mergeFailed')))
    } finally {
      setMergeSubmitting(false)
    }
  }

  const addInstancesToGroup = async (groupId: number, instanceIds: number[]): Promise<boolean> => {
    if (!actions.canWrite || instanceIds.length === 0) return false
    try {
      const res = await actions.onAddGroupMembers({ id: groupId, instanceIds })
      const added = typeof res?.added === 'number' ? res.added : instanceIds.length
      if (added === 0) notify('success', t('sidebarResource.alreadyInGroup'))
      else notify('success', t('sidebarResource.addedToGroup', { count: added }))
      return true
    } catch (err) {
      notify('error', apiErrorMessage(err, t('sidebarResource.addToGroupFailed')))
      return false
    }
  }

  const reparentGroup = async (groupId: number, newParentId: number | null) => {
    if (!actions.canWrite) return
    const source = groupTree.find((node) => node.id === groupId)
    if (!source) return
    if (source.parentId === newParentId) return
    if (!canReparentGroup(groupTree, groupId, newParentId)) {
      notify('error', t('sidebarResource.cycleForbidden'))
      return
    }
    await updateGroup(
      groupId,
      { parentId: newParentId },
      newParentId === null ? 'sidebarResource.movedToRoot' : 'sidebarResource.movedToGroup',
    )
  }

  const saveTags = async (merged: string[]): Promise<boolean> => {
    if (!tagsTarget) return false
    setTagsSaving(true)
    try {
      await actions.onUpdateTags({
        id: tagsTarget.id,
        tags: mergeEditedTags(tagsTarget.tags, merged),
        expectedTags: tagsTarget.tags,
      })
      notify('success', t('grouping.tagsSaved'))
      return true
    } catch {
      return false
    } finally {
      setTagsSaving(false)
    }
  }

  /** 取消全局置顶并回执 toast（幂等；仅来源确实在全局置顶时由调用方触发）。 */
  const unpinGlobalInstance = (id: number) => {
    unpinFavoriteServer(id)
    notify('success', t('sidebarResource.unpinnedGlobal'))
  }

  /** 取消文件夹内置顶并回执 toast（幂等）。 */
  const unpinFolderInstance = (groupId: number, id: number) => {
    unpinInstanceFromFolder(groupId, id)
    notify('success', t('sidebarResource.unpinnedFromFolder'))
  }

  /** 文件夹树内实例行菜单：置顶到文件夹 / 取消文件夹置顶。 */
  const toggleFolderPin = (groupId: number, instanceId: number, groupName?: string) => {
    if (!actions.canWrite) return
    if (isFolderPinned(groupId, instanceId, folderPins)) {
      unpinInstanceFromFolder(groupId, instanceId)
      notify('success', t('sidebarResource.unpinnedFromFolder'))
    } else {
      pinInstanceToFolder(groupId, instanceId)
      notify('success', t('sidebarResource.pinnedToFolder', { group: groupName ?? `#${groupId}` }))
    }
  }

  /** 拖实例到分组行：加入分组；若来自置顶区则同时取消对应置顶（落到普通成员）。 */
  const handleDropInstanceOnGroup = async (
    groupId: number,
    instanceId: number,
    scope: PinDragScope | null,
  ) => {
    if (!actions.canWrite) return
    const ok = await addInstancesToGroup(groupId, [instanceId])
    if (!ok) return
    if (scope?.kind === 'global') unpinGlobalInstance(instanceId)
    else if (scope?.kind === 'folder') unpinFolderInstance(scope.groupId, instanceId)
    else if (scope?.kind === 'freeFolder') void applyFreeLayout((layout) => unpinInstanceInFreeFolder(layout, scope.folderId, instanceId))
  }

  /** 拖实例到某分组的文件夹内置顶区：不是成员先入组，再置顶到该文件夹。 */
  const handleDropOnFolderPin = async (
    groupId: number,
    groupName: string,
    sourceId: number,
    scope: PinDragScope | null,
  ) => {
    if (!actions.canWrite || sourceId <= 0) return
    const group = groupTree.find((node) => node.id === groupId)
    const alreadyMember = (group?.memberInstanceIds ?? []).includes(sourceId)
    try {
      if (!alreadyMember) {
        await actions.onAddGroupMembers({ id: groupId, instanceIds: [sourceId] })
      }
      pinInstanceToFolder(groupId, sourceId, 'move')
      if (scope?.kind === 'global') unpinGlobalInstance(sourceId)
      else if (scope?.kind === 'folder' && scope.groupId !== groupId) notify('success', t('sidebarResource.unpinnedFromFolder'))
      else if (scope?.kind === 'freeFolder') {
        void applyFreeLayout((layout) => unpinInstanceInFreeFolder(layout, scope.folderId, sourceId))
      }
      notify('success', t('sidebarResource.pinnedToFolder', { group: groupName }))
    } catch (err) {
      notify('error', apiErrorMessage(err, t('sidebarResource.pinToFolderFailed')))
    }
  }

  /** 拖实例到全局置顶区：幂等收藏；若来自文件夹置顶则移除原文件夹置顶。 */
  const handleDropOnGlobalPin = (id: number, scope: PinDragScope | null) => {
    if (!actions.canWrite) return
    const storable = storableOfInstance(id)
    if (!storable) {
      notify('error', t('sidebarResource.instanceNotLoaded'))
      return
    }
    const alreadyPinned = favorites.some((item) => item.id === id)
    const pin = () => {
      pinFavoriteServer(storable)
      if (!alreadyPinned) notify('success', t('sidebarResource.pinnedToGlobal'))
    }
    if (scope?.kind === 'freeFolder') {
      void applyFreeLayout(
        (layout) => unpinInstanceInFreeFolder(layout, scope.folderId, id),
        { key: 'sidebarResource.unpinnedFromFolder' },
        pin,
      )
      return
    }
    if (scope?.kind === 'folder') unpinFolderInstance(scope.groupId, id)
    pin()
  }

  /** 松手在列表空白根区域：置顶来源的实例恢复普通列表（取消对应置顶）。 */
  const handleDropPinOnBlank = (id: number, scope: PinDragScope | null) => {
    if (id <= 0 || !scope) return
    if (scope.kind === 'global') unpinGlobalInstance(id)
    else if (scope.kind === 'folder') unpinFolderInstance(scope.groupId, id)
    else {
      void applyFreeLayout(
        (layout) => unpinInstanceInFreeFolder(layout, scope.folderId, id),
        { key: 'sidebarResource.unpinnedFromFolder' },
      )
    }
  }

  /** 清理所有与服务端无关的拖拽/落点态（drop 之后调用）。 */
  const clearDragState = () => {
    setDraggingId(null)
    setDraggingGroupId(null)
    setDropTargetGroupId(null)
    setDropTargetFolderPinId(null)
    setFreeDrag(null)
    setFreeDropTarget(null)
    setMergeDropKey(null)
    setPinDropActive(false)
  }

  /** 自由模式拖拽收尾（只清自由模式相关状态）。 */
  const clearFreeDragState = () => {
    setDraggingId(null)
    setFreeDrag(null)
    setFreeDropTarget(null)
    setMergeDropKey(null)
  }

  // 列表、全局置顶、搜索、状态筛选和排序都以同一份节点与实例状态为准。
  const { instanceRows, pinnedRows } = useMemo(() => {
    const toRow = (inst: InstanceInfo): PanelRow => ({
      kind: 'instance', inst, offline: nodeById.get(inst.nodeId)?.status === 0,
    })
    const matches = (row: PanelRow) => statusFilter.size === 0 || statusFilter.has(sidebarInstanceStatus(row).filter)
    return {
      instanceRows: instances.map(toRow).filter(matches),
      pinnedRows: favorites
        .filter(snap => !searching || loadedById.has(snap.id))
        .map((snap): PanelRow => {
          const inst = loadedById.get(snap.id)
          return inst ? toRow(inst) : { kind: 'snapshot', snap }
        })
        .filter(matches),
    }
  }, [instances, favorites, loadedById, nodeById, searching, statusFilter])

  /** 置顶区里已出现的实例 id：从下面的分组列表中剔除，避免同一台出现两次。 */
  const pinnedIdSet = useMemo(() => new Set(pinnedRows.map(rowId)), [pinnedRows])

  /** 分组列表的数据源：窗口内实例，去掉已在置顶区的那些。 */
  const rows = useMemo<PanelRow[]>(
    () => instanceRows.filter((row) => !pinnedIdSet.has(rowId(row))),
    [instanceRows, pinnedIdSet],
  )

  const visibleRowIds = useMemo(() => rows.map((row) => rowId(row)), [rows])

  /** 所有入口共用读取门控。保存确认前不改变收藏、分组置顶或展示模式。 */
  const applyFreeLayout = async (
    mutate: FreeLayoutEdit,
    success?: { key: string; params?: Record<string, unknown> },
    afterSave?: () => void,
  ) => {
    if (!layoutReady) return false
    const capacityError = new Error(t('sidebarResource.freeLayoutFull'))
    const edit: FreeLayoutEdit = (current) => {
      const next = mutate(current)
      if (!freeLayoutFits(next)) throw capacityError
      return next
    }
    try {
      if (onSaveFreeLayout) await onSaveFreeLayout(edit)
      else setDemoLayout(edit(freeLayoutState))
    } catch (err) {
      notify('error', err === capacityError ? capacityError.message : apiErrorMessage(err, t('sidebarResource.freeLayoutSaveFailed')))
      return false
    }
    afterSave?.()
    if (success) notify('success', t(success.key, { ...success.params }))
    return true
  }

  /**
   * 统一聚合入口：任意模式下把两个实例合并成自由文件夹并切到自由模式。
   * 生成自动名称后保存完整布局，等保存成功再取消双方原有置顶。
   */
  const mergeInstancesIntoFreeFolder = (sourceId: number, targetId: number) => {
    if (
      !Number.isInteger(sourceId) ||
      !Number.isInteger(targetId) ||
      sourceId <= 0 ||
      targetId <= 0 ||
      sourceId === targetId
    ) {
      return
    }
    clearDragState()
    clearFreeDragState()
    const name = autoFreeFolderName(nameOfInstance(sourceId), nameOfInstance(targetId))
    const folderId = newFreeFolderId()
    void applyFreeLayout(
      (layout) => foldInstancesIntoFreeFolder(layoutThroughTarget(layout, visibleRowIds, targetId), sourceId, targetId, { id: folderId, name }),
      { key: 'sidebarResource.freeFolderCreatedFromDrop', params: { name } },
      () => {
        unpinFavoriteServer(sourceId)
        unpinFavoriteServer(targetId)
        removeInstanceFromAllFolderPins(sourceId)
        removeInstanceFromAllFolderPins(targetId)
        changeMode('free')
      },
    )
  }

  const openCreateFolderDialog = () => {
    setFolderName('')
    setFolderDialog({ mode: 'create' })
  }
  const openRenameFolderDialog = (folder: SidebarFreeFolderNode) => {
    setFolderName(folder.name)
    setFolderDialog({ mode: 'rename', folderId: folder.id, current: folder.name })
  }
  const submitFolderDialog = async () => {
    const name = folderName.trim()
    if (!name || !folderDialog || folderSubmitting) return
    setFolderSubmitting(true)
    try {
      const { mode } = folderDialog
      const id = mode === 'create' ? newFreeFolderId() : folderDialog.folderId
      const saved = await applyFreeLayout((layout) => {
        if (mode === 'rename') return renameFreeFolder(layout, id, name)
        // 优先保持新文件夹在可见列表末尾。容量紧张时只新增文件夹，未编排的行继续由视图展示。
        const ordered = createEmptyFreeFolder(appendUnplacedInstances(layout, visibleRowIds), { id, name })
        return freeLayoutFits(ordered) ? ordered : createEmptyFreeFolder(layout, { id, name })
      }, { key: mode === 'create' ? 'sidebarResource.freeFolderCreated' : 'sidebarResource.freeFolderRenamed' })
      if (saved) setFolderDialog(null)
    } finally {
      setFolderSubmitting(false)
    }
  }
  const handleDeleteFreeFolder = (folder: SidebarFreeFolderNode) => {
    void applyFreeLayout((layout) => deleteFreeFolder(layout, folder.id), {
      key: 'sidebarResource.freeFolderDissolved',
    })
  }
  const toggleFreeFolderPinned = (folder: SidebarFreeFolderNode) => {
    const nextPinned = !folder.folderPinned
    void applyFreeLayout((layout) => setFreeFolderPinned(layout, folder.id, nextPinned), {
      key: nextPinned ? 'sidebarResource.freeFolderPinned' : 'sidebarResource.freeFolderUnpinned',
    })
  }
  const toggleFreeFolderPin = (folderId: string, instanceId: number, folderName?: string) => {
    const folder = findFreeFolder(freeLayoutState, folderId)
    const pinned = folder?.pinned?.includes(instanceId) ?? false
    if (pinned) {
      void applyFreeLayout((layout) => unpinInstanceInFreeFolder(layout, folderId, instanceId), {
        key: 'sidebarResource.unpinnedFromFolder',
      })
    } else {
      void applyFreeLayout((layout) => pinInstanceInFreeFolder(layout, folderId, instanceId), {
        key: 'sidebarResource.pinnedToFolder',
        params: { group: folderName ?? folder?.name ?? folderId },
      })
    }
  }

  const startFreeInstanceDrag = (
    event: ReactDragEvent<HTMLDivElement>,
    instanceId: number,
    folderId?: string,
    pinned?: boolean,
  ) => {
    event.stopPropagation()
    const payload: FreeDragPayload = { kind: 'instance', instanceId }
    event.dataTransfer.setData(FREE_LAYOUT_MIME, serializeFreeDragPayload(payload))
    event.dataTransfer.setData(SERVER_DRAG_MIME, String(instanceId))
    if (pinned && folderId) event.dataTransfer.setData(PIN_SCOPE_DRAG_MIME, `folder:${folderId}`)
    event.dataTransfer.effectAllowed = 'copyMove'
    setFreeDrag(payload)
    setDraggingId(instanceId)
    setFreeDropTarget(null)
    setMergeDropKey(null)
  }
  const startFreeFolderDrag = (event: ReactDragEvent<HTMLDivElement>, folderId: string) => {
    event.stopPropagation()
    const payload: FreeDragPayload = { kind: 'folder', folderId }
    event.dataTransfer.setData(FREE_LAYOUT_MIME, serializeFreeDragPayload(payload))
    event.dataTransfer.effectAllowed = 'move'
    setFreeDrag(payload)
    setFreeDropTarget(null)
    setMergeDropKey(null)
  }
  const resolveFreeInstanceSource = (
    dataTransfer: DataTransfer,
  ): { instanceId: number; scope: PinDragScope | null } | null => {
    const payload = readFreeDragPayload(dataTransfer)
    if (payload?.kind === 'instance' && payload.instanceId > 0) {
      return { instanceId: payload.instanceId, scope: readPinDragScope(dataTransfer) }
    }
    if (payload?.kind === 'folder') return null
    if (dataTransfer.types.includes(SERVER_DRAG_MIME)) {
      const instanceId = readServerDragId(dataTransfer)
      if (instanceId > 0) return { instanceId, scope: readPinDragScope(dataTransfer) }
    }
    return null
  }
  const instanceDropPositionOf = (
    event: ReactDragEvent<HTMLDivElement>,
    fallback?: FreeDropPosition,
  ): 'before' | 'after' | 'center' => {
    const rect = event.currentTarget.getBoundingClientRect()
    if (rect.height > 0) return freeInstanceDropPosition(event.clientY, rect.top, rect.height)
    if (fallback === 'before' || fallback === 'after' || fallback === 'center') return fallback
    return 'center'
  }
  const folderDropPositionOf = (
    event: ReactDragEvent<HTMLDivElement>,
    fallback?: FreeDropPosition,
  ): 'before' | 'after' => {
    const rect = event.currentTarget.getBoundingClientRect()
    if (rect.height > 0) return freeFolderDropPosition(event.clientY, rect.top, rect.height)
    return fallback === 'before' ? 'before' : 'after'
  }

  const handleFreeInstanceRowDragOver = (
    event: ReactDragEvent<HTMLDivElement>,
    line: Extract<SidebarFlatLine, { kind: 'server' }>,
  ) => {
    const types = event.dataTransfer.types
    if (!types.includes(FREE_LAYOUT_MIME) && !types.includes(SERVER_DRAG_MIME)) return
    const targetId = rowId(line.row)
    const key = line.key
    if (freeDrag?.kind === 'folder') {
      if (line.folderId != null) return
      event.preventDefault()
      event.stopPropagation()
      event.dataTransfer.dropEffect = 'move'
      const rect = event.currentTarget.getBoundingClientRect()
      const position =
        rect.height > 0 ? freeFolderDropPosition(event.clientY, rect.top, rect.height) : 'after'
      setFreeDropTarget((prev) =>
        prev && prev.key === key && prev.position === position ? prev : { key, position },
      )
      return
    }
    if (freeDrag?.kind === 'instance' && freeDrag.instanceId === targetId) {
      event.stopPropagation()
      setFreeDropTarget((prev) => (prev?.key === key ? null : prev))
      return
    }
    event.preventDefault()
    event.stopPropagation()
    event.dataTransfer.dropEffect = 'move'
    const position = line.folderId != null ? folderDropPositionOf(event) : instanceDropPositionOf(event)
    setFreeDropTarget((prev) =>
      prev && prev.key === key && prev.position === position ? prev : { key, position },
    )
  }

  const handleFreeFolderRowDragOver = (
    event: ReactDragEvent<HTMLDivElement>,
    line: Extract<SidebarFlatLine, { kind: 'free-folder' }>,
  ) => {
    const types = event.dataTransfer.types
    if (!types.includes(FREE_LAYOUT_MIME) && !types.includes(SERVER_DRAG_MIME)) return
    event.preventDefault()
    event.stopPropagation()
    event.dataTransfer.dropEffect = 'move'
    const key = line.key
    if (freeDrag?.kind === 'folder') {
      const rect = event.currentTarget.getBoundingClientRect()
      const position =
        rect.height > 0 ? freeFolderDropPosition(event.clientY, rect.top, rect.height) : 'after'
      setFreeDropTarget((prev) =>
        prev && prev.key === key && prev.position === position ? prev : { key, position },
      )
      return
    }
    setFreeDropTarget((prev) =>
      prev && prev.key === key && prev.position === 'inside' ? prev : { key, position: 'inside' },
    )
  }

  const handleFreeRowDragLeave = (event: ReactDragEvent<HTMLDivElement>, key: string) => {
    if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
    setFreeDropTarget((prev) => (prev?.key === key ? null : prev))
  }

  const releasePin = (scope: PinDragScope | null, id: number) => {
    if (scope?.kind === 'global') unpinGlobalInstance(id)
    else if (scope?.kind === 'folder') unpinFolderInstance(scope.groupId, id)
  }

  const handleFreeInstanceRowDrop = (
    event: ReactDragEvent<HTMLDivElement>,
    line: Extract<SidebarFlatLine, { kind: 'server' }>,
  ) => {
    event.preventDefault()
    event.stopPropagation()
    const targetId = rowId(line.row)
    const fallback = freeDropTarget?.key === line.key ? freeDropTarget.position : undefined
    const dt = event.dataTransfer
    const payload = readFreeDragPayload(dt)
    const scope = readPinDragScope(dt)
    clearFreeDragState()
    if (!payload && !dt.types.includes(SERVER_DRAG_MIME)) return
    if (payload?.kind === 'folder') {
      if (line.folderId != null) return
      const position = folderDropPositionOf(event, fallback)
      void applyFreeLayout((layout) =>
        moveFolderInRoot(layoutThroughTarget(layout, visibleRowIds, targetId), payload.folderId, { kind: 'instance', instanceId: targetId }, position),
      )
      return
    }
    const instanceId = payload?.kind === 'instance' ? payload.instanceId : readServerDragId(dt)
    if (instanceId <= 0 || instanceId === targetId) return
    // 文件夹内只移动顺序，避免拖到成员中间时意外在根目录另建文件夹。
    const position = line.folderId != null
      ? folderDropPositionOf(event, fallback)
      : instanceDropPositionOf(event, fallback)
    if (position === 'center') {
      mergeInstancesIntoFreeFolder(instanceId, targetId)
      return
    }
    void applyFreeLayout(
      (layout) => moveInstanceRelative(layoutThroughTarget(layout, visibleRowIds, targetId), instanceId, targetId, position),
      undefined,
      () => releasePin(scope, instanceId),
    )
  }

  const handleFreeFolderRowDrop = (
    event: ReactDragEvent<HTMLDivElement>,
    line: Extract<SidebarFlatLine, { kind: 'free-folder' }>,
  ) => {
    event.preventDefault()
    event.stopPropagation()
    const folder = line.folder
    const fallback = freeDropTarget?.key === line.key ? freeDropTarget.position : undefined
    const dt = event.dataTransfer
    const payload = readFreeDragPayload(dt)
    const scope = readPinDragScope(dt)
    clearFreeDragState()
    if (payload?.kind === 'folder') {
      if (payload.folderId === folder.id) return
      const position = folderDropPositionOf(event, fallback)
      void applyFreeLayout((layout) =>
        moveFolderInRoot(layout, payload.folderId, { kind: 'folder', folderId: folder.id }, position),
      )
      return
    }
    const source = resolveFreeInstanceSource(dt)
    if (!source) return
    void applyFreeLayout(
      (layout) => moveInstanceToFolder(layout, source.instanceId, folder.id),
      undefined,
      () => releasePin(scope, source.instanceId),
    )
  }

  const handleFreeFolderPinDrop = (event: ReactDragEvent<HTMLDivElement>, folder: SidebarFreeFolderNode) => {
    event.preventDefault()
    event.stopPropagation()
    setFreeDropTarget(null)
    const dt = event.dataTransfer
    const payload = readFreeDragPayload(dt)
    const scope = readPinDragScope(dt)
    clearFreeDragState()
    if (payload?.kind === 'folder') return
    const instanceId = payload?.kind === 'instance' ? payload.instanceId : readServerDragId(dt)
    if (instanceId <= 0) return
    void applyFreeLayout(
      (layout) => pinInstanceInFreeFolder(layout, folder.id, instanceId),
      { key: 'sidebarResource.pinnedToFolder', params: { group: folder.name } },
      () => releasePin(scope, instanceId),
    )
  }

  /** 自由模式空白处：实例拖到空白回根末尾；带 pin scope 的置顶行取消置顶；文件夹不接收。 */
  const handleFreeRootDrop = (event: ReactDragEvent<HTMLDivElement>) => {
    const dt = event.dataTransfer
    const payload = readFreeDragPayload(dt)
    const scope = readPinDragScope(dt)
    if (payload?.kind === 'folder') return
    if (payload?.kind === 'instance') {
      event.preventDefault()
      const id = payload.instanceId
      clearFreeDragState()
      void applyFreeLayout(
        (layout) => moveInstanceToRoot(appendUnplacedInstances(layout, visibleRowIds), id, null),
        undefined,
        () => releasePin(scope, id),
      )
      return
    }
    if (!scope || !dt.types.includes(SERVER_DRAG_MIME)) return
    event.preventDefault()
    clearFreeDragState()
    const id = readServerDragId(dt)
    if (id > 0) handleDropPinOnBlank(id, scope)
  }

  const sections = useMemo(
    () =>
      mode === 'free' || mode === 'groupTree'
        ? []
        : buildSections({
            rows,
            mode,
            nodeLabelOf,
            nodeOrder,
            networkOf,
            sort,
            labels: { ungrouped: t('sidebarResource.ungrouped') },
          }),
    [rows, mode, nodeLabelOf, nodeOrder, networkOf, sort, t],
  )

  /** 目录只在进入后查询子树。根视图按可见成员关系计数，避免把首屏外的成员当成空目录。 */
  const treeLines = useMemo(
    () =>
      mode === 'groupTree'
        ? buildGroupTreeLines({
            rows,
            groupTree,
            collapsedGroups: actions.collapsedGroups,
            folderPins,
            sort,
            focusId: currentFolder?.id,
            hideEmpty: hasFilter,
            countBeyondWindow: truncated && !hasFilter ? { pinnedIds: pinnedIdSet } : undefined,
            draggingInstanceId: draggingId,
          })
        : [],
    [mode, rows, groupTree, actions.collapsedGroups, folderPins, sort, currentFolder, hasFilter, truncated, pinnedIdSet, draggingId],
  )

  const ungroupedLines = useMemo(
    () => mode === 'groupTree' && !currentFolder ? buildUngroupedLines({
      rows, groupTree, sort, collapsedGroups: actions.collapsedGroups, label: t('sidebarResource.ungrouped'),
    }) : [],
    [mode, currentFolder, rows, groupTree, sort, actions.collapsedGroups, t],
  )

  const freeDraggingInstanceId =
    mode === 'free' ? (freeDrag?.kind === 'instance' ? freeDrag.instanceId : draggingId) : null

  /** 自由模式行序列：文件夹头 + 文件夹内置顶头/成员 + 根实例 + 可见未纳入布局的实例。 */
  const freeLines = useMemo(
    () =>
      mode === 'free'
        ? buildFreeLayoutLines({
            rows,
            layout: freeLayoutState,
            collapsedGroups: actions.collapsedGroups,
            draggingInstanceId: freeDraggingInstanceId,
          })
        : [],
    [mode, rows, freeLayoutState, actions.collapsedGroups, freeDraggingInstanceId],
  )

  /** 
   * 扁平行模型（虚拟化的输入）：组头/组内实例/分段行/自由模式行统一成一条序列。
   * 两种渲染形态共用同一份窗口计算——否则分组方式切换会各走一条渲染路径，容易出现两套漂移。
   */
  const lines = useMemo(() => {
    const list = flattenSidebarLines({
      mode, sections, treeLines, freeLines, collapsedSections: actions.collapsedGroups,
    })
    if (mode === 'free' && hasFilter) {
      return list.filter(line => line.kind !== 'free-folder' || line.count > 0)
    }
    return ungroupedLines.length > 0 ? list.concat(ungroupedLines) : list
  }, [mode, sections, treeLines, freeLines, actions.collapsedGroups, hasFilter, ungroupedLines])

  // 行间距包含在固定行高内，避免虚拟滚动的累计误差。
  const rowSizes = useMemo(
    () =>
      lines.map((line) => {
        if (line.kind === 'server') return SERVER_ROW_HEIGHT
        if (line.kind === 'folder-pin-head' || line.kind === 'free-folder-pin-head') {
          return FOLDER_PIN_HEAD_HEIGHT
        }
        if (line.kind === 'free-folder') return FREE_FOLDER_HEIGHT
        return GROUP_HEAD_HEIGHT
      }),
    [lines],
  )

  const { containerRef, onScroll, range, totalSize } = useVirtualRows({
    total: lines.length,
    itemSize: SERVER_ROW_HEIGHT,
    // 侧栏可视区通常 400~900px，回退值取 900 是为了首帧（未测量前）不留空白。
    fallbackViewportSize: 900,
    fallbackCrossSize: 240,
    // 侧栏滚动很快（滚轮一拨就是半屏），overscan 取 8 行≈350px，够覆盖一次快速滚动。
    overscan: 8,
    sizes: rowSizes,
  })

  useSidebarDragScroll(containerRef, draggingId != null || draggingGroupId != null || freeDrag != null)

  // 切换目录或缩小结果集时不能沿用深层列表的滚动偏移。
  useLayoutEffect(() => {
    const el = containerRef.current
    if (el && el.scrollTop !== 0) {
      el.scrollTop = 0
      onScroll()
    }
  }, [containerRef, onScroll, mode, currentFolder?.id, sort, statusFilter, query])

  const visibleLines = lines.slice(range.start, range.end)

  /** 
   * 指标取数边界改到**真实可见行**（本轮性能修复的核心之一）。
   *
   * 【修的是什么】此前接线层把整个窗口（最多 100 台）交给 `useInstanceWindowMetrics`，
   * 而该 hook 单次只取前 50 个目标（batch 端点硬上限）——于是第 51 台以后的服务器**永远没有
   * 指标**，滚动到那里只看到空白；同时那 50 个目标里还有大量行根本不在视口内，纯属浪费请求。
   *
   * 【现在】面板就是这张虚拟表的拥有者（b：窗口归属虚拟表），按 `range` 切片后
   * 只把**看得见的那 20 来台**交给同一个 hook。目标数从「固定 50」降到「可视行数」，
   * 且滚到哪取到哪，滚动时由 hook 内已有的 300ms 防抖 + `keepPreviousData` 兜住。
   */
  /*
    全局置顶行虽然从下方虚拟列表剔除了，仍必须进入指标取数集合；否则置顶后会丢失
    CPU/内存/TPS 快照，和普通卡片不一致。置顶数量有上限且优先级更高，故排在前面。
  */
  const visibleInstances = useMemo(() => {
    const live = (row: PanelRow) => row.kind === 'instance' && sidebarInstanceStatus(row).live ? [row.inst] : []
    return [
      ...pinnedRows.flatMap(live),
      ...visibleLines.flatMap(line => line.kind === 'server' ? live(line.row) : []),
    ]
  }, [pinnedRows, visibleLines])
  // 轻量模式：运行中实例只取末点（当前/最大人数、TPS、CPU、内存），不画心跳带。
  // 1h raw × 5 指标 × 一屏几十台实测 575KB/次；换 24h+5m 预聚合档后小两个数量级。
  const metrics = useInstanceWindowMetrics(visibleInstances, { light: true })

  const rowMenu = useMemo<RowMenuProps>(
    () => ({
      actions,
      groupTree,
      nodeById,
      onEditTags: (row) => {
        if (!actions.canWrite) return
        const inst = row.kind === 'instance' ? row.inst : undefined
        if (!inst) return
        setTagsTarget({ id: inst.id, name: inst.name, labels: inst.labels, tags: parseTags(inst.tags) })
      },
      onRequestLifecycle: (row, op) => {
        const inst = row.kind === 'instance' ? row.inst : undefined
        if (!inst) return
        setLifecycleConfirm({ id: inst.id, name: inst.name, op })
      },
    }),
    [actions, groupTree, nodeById],
  )

  // 拖拽钉行：原生 HTML5 拖拽期间源元素若被虚拟窗口卸载，浏览器会直接取消拖拽；
  // 把正在拖的行/分组补挂到窗口外（仍留在 DOM），拖完清除拖拽态即恢复虚拟化。
  const pinnedDraggedLine = useMemo<SidebarFlatLine | null>(() => {
    if (mode === 'free' && freeDrag?.kind === 'folder') {
      const idx = lines.findIndex(
        (line) => line.kind === 'free-folder' && line.folder.id === freeDrag.folderId,
      )
      if (idx >= 0 && (idx < range.start || idx >= range.end)) return lines[idx] ?? null
    }
    if (mode === 'groupTree' && draggingGroupId != null) {
      const idx = lines.findIndex((line) => line.kind === 'group-branch' && line.node.id === draggingGroupId)
      if (idx >= 0 && (idx < range.start || idx >= range.end)) return lines[idx] ?? null
    }
    if (draggingId != null) {
      const idx = lines.findIndex((line) => line.kind === 'server' && rowId(line.row) === draggingId)
      if (idx >= 0 && (idx < range.start || idx >= range.end)) return lines[idx] ?? null
    }
    return null
  }, [mode, freeDrag, draggingGroupId, draggingId, lines, range.start, range.end])

  // 实例行、分隔线等未接收的拖放也会冒泡，只有根提示和真实空白是移回根目录的目标。
  const isRootTarget = (event: ReactDragEvent<HTMLDivElement>) =>
    event.target === event.currentTarget ||
    (event.target instanceof Element && Boolean(event.target.closest('[data-testid="sidebar-group-root-drop-hint"]')))

  const renderLine = (line: SidebarFlatLine) => {
    if (line.kind === 'section-head') {
      return (
        <SectionHeader
          key={line.key}
          label={line.label}
          count={line.count}
          collapsed={line.collapsed}
          onToggle={() => actions.onToggleGroupCollapsed(line.branchKey)}
        />
      )
    }
    if (line.kind === 'free-folder') {
      return (
        <FreeFolderRow
          key={line.key}
          folder={line.folder}
          count={line.count}
          collapsed={line.collapsed}
          dropPosition={freeDropTarget?.key === line.key ? freeDropTarget.position : null}
          dragging={freeDrag?.kind === 'folder' && freeDrag.folderId === line.folder.id}
          onToggle={() => actions.onToggleGroupCollapsed(freeFolderBranchKey(line.folder.id))}
          onRename={() => openRenameFolderDialog(line.folder)}
          onTogglePin={() => toggleFreeFolderPinned(line.folder)}
          onDissolve={() => handleDeleteFreeFolder(line.folder)}
          onDragStart={(event) => startFreeFolderDrag(event, line.folder.id)}
          onDragEnd={clearFreeDragState}
          onDragOver={(event) => handleFreeFolderRowDragOver(event, line)}
          onDragLeave={(event) => handleFreeRowDragLeave(event, line.key)}
          onDrop={(event) => handleFreeFolderRowDrop(event, line)}
        />
      )
    }
    if (line.kind === 'free-folder-pin-head') {
      const pinKey = line.key
      return (
        <FreeFolderPinHead
          key={line.key}
          folder={line.folder}
          canAccept={freeDrag?.kind !== 'folder'}
          dropActive={freeDropTarget?.key === pinKey && freeDropTarget.position === 'inside'}
          onDropActiveChange={(active) =>
            setFreeDropTarget((prev) => {
              if (active) {
                return prev?.key === pinKey && prev.position === 'inside'
                  ? prev
                  : { key: pinKey, position: 'inside' }
              }
              return prev?.key === pinKey ? null : prev
            })
          }
          onDrop={(event) => handleFreeFolderPinDrop(event, line.folder)}
        />
      )
    }
    if (line.kind === 'folder-pin-head') {
      return (
        <FolderPinHead
          key={line.key}
          node={line.node}
          depth={line.depth}
          canWrite={actions.canWrite}
          dropActive={dropTargetFolderPinId === line.node.id}
          onDropActiveChange={(active) =>
            setDropTargetFolderPinId((cur) =>
              active ? line.node.id : cur === line.node.id ? null : cur,
            )
          }
          onDropInstance={(sourceId, scope) => {
            setDraggingId(null)
            setDropTargetFolderPinId(null)
            void handleDropOnFolderPin(line.node.id, line.node.name, sourceId, scope)
          }}
        />
      )
    }
    if (line.kind === 'group-branch') {
      return (
        <GroupTreeBranch
          key={line.key}
          node={line.node}
          label={line.label}
          depth={line.depth}
          count={line.count}
          hasChildren={line.hasChildren}
          remoteOnly={!line.hasChildren && line.count > 0}
          collapsed={line.collapsed}
          canWrite={actions.canWrite}
          writeDeniedHint={!actions.canWrite ? t('sidebarResource.writeDenied') : undefined}
          dropTarget={dropTargetGroupId === line.node.id}
          dragging={draggingGroupId === line.node.id}
          groupTree={groupTree}
          onToggle={() => actions.onToggleGroupCollapsed(groupBranchKey(line.node.id))}
          onEnter={() => setFocusId(line.node.id)}
          onCreateChild={() => openCreateChildDialog(line.node)}
          onRename={() => openRenameGroupDialog(line.node)}
          onMarker={(marker) => void updateGroup(line.node.id, { marker }, 'sidebarResource.markerSaved')}
          onMerge={() => openMergeDialog(line.node)}
          onMoveRoot={() => void reparentGroup(line.node.id, null)}
          onDelete={() => void handleDeleteGroup(line.node)}
          onDropTargetEnter={() => setDropTargetGroupId(line.node.id)}
          onDropTargetLeave={() => setDropTargetGroupId((cur) => (cur === line.node.id ? null : cur))}
          onDropInstances={(ids, scope) => {
            const first = ids[0]
            if (first != null) void handleDropInstanceOnGroup(line.node.id, first, scope ?? null)
          }}
          onDropGroup={(sourceId) => void reparentGroup(sourceId, line.node.id)}
          onDragGroupStateChange={setDraggingGroupId}
        />
      )
    }
    const rowInstId = rowId(line.row)
    const isFree = mode === 'free'
    const freeFolder =
      isFree && line.folderId != null ? findFreeFolder(freeLayoutState, line.folderId) : undefined
    const freePinned = Boolean(freeFolder?.pinned?.includes(rowInstId))
    const freeDropPos = isFree && freeDropTarget?.key === line.key ? freeDropTarget.position : null
    const freeModeProps = isFree
      ? {
          dataSlot:
            line.pinScope === 'folder' ? 'sidebar-free-folder-pin-row' : 'sidebar-resource-row',
          testId:
            line.pinScope === 'folder' ? 'sidebar-free-folder-pin-row' : 'sidebar-resource-row',
          dropPosition: freeDropPos,
          dragging: freeDrag?.kind === 'instance' && freeDrag.instanceId === rowInstId,
          onDragStart: (event: ReactDragEvent<HTMLDivElement>) =>
            startFreeInstanceDrag(
              event,
              rowInstId,
              line.folderId,
              line.pinScope === 'folder',
            ),
          onDragEnd: clearFreeDragState,
          onDragOver: (event: ReactDragEvent<HTMLDivElement>) =>
            handleFreeInstanceRowDragOver(event, line),
          onDragLeave: (event: ReactDragEvent<HTMLDivElement>) =>
            handleFreeRowDragLeave(event, line.key),
          onDrop: (event: ReactDragEvent<HTMLDivElement>) =>
            handleFreeInstanceRowDrop(event, line),
        }
      : undefined
    const folderGroupName =
      line.groupId != null
        ? groupTree.find((node) => node.id === line.groupId)?.name
        : freeFolder?.name
    return (
      <ServerRow
        key={line.key}
        row={line.row}
        nodeLabel={nodeLabelOf.get(rowNodeId(line.row)) ?? `#${rowNodeId(line.row)}`}
        pinned={favorites.some((item) => item.id === rowInstId)}
        folderPinned={
          isFree
            ? freePinned
            : line.groupId != null && isFolderPinned(line.groupId, rowInstId, folderPins)
        }
        pinScope={line.pinScope}
        metrics={metrics}
        indent={line.indent}
        showPort={!isFree && sort === 'port'}
        currentGroupId={line.groupId}
        freeFolderId={isFree ? line.folderId : undefined}
        draggingId={draggingId}
        menu={rowMenu}
        onOpen={() => onOpen(toStorable(line.row))}
        onTogglePin={() => toggleFavoriteServer(toStorable(line.row))}
        onToggleFolderPin={
          line.groupId != null
            ? () => toggleFolderPin(line.groupId as number, rowInstId, folderGroupName)
            : isFree && line.folderId != null
              ? () => toggleFreeFolderPin(line.folderId as string, rowInstId, folderGroupName)
              : undefined
        }
        freeMode={freeModeProps}
        selected={activeInstanceId != null && rowInstId === activeInstanceId}
        mergeDropActive={!isFree && mergeDropKey === line.key}
        onMergeDropEnter={isFree ? undefined : () => setMergeDropKey(line.key)}
        onMergeDropLeave={
          isFree
            ? undefined
            : () => setMergeDropKey((cur) => (cur === line.key ? null : cur))
        }
        onMergeDrop={
          isFree ? undefined : (sourceId) => mergeInstancesIntoFreeFolder(sourceId, rowInstId)
        }
        draggable
        onDragStateChange={handleDragStateChange}
      />
    )
  }

  const mergeTargets = useMemo(
    () => mergeDialog ? mergeTargetGroups(groupTree, mergeDialog.source.id) : [],
    [groupTree, mergeDialog],
  )
  const groupDialogTitle =
    groupDialog?.mode === 'rename'
      ? t('instanceGroups.renameTitle')
      : groupDialog?.mode === 'create-child'
        ? t('instanceGroups.createChildTitle', { parent: groupDialog.parentName })
        : t('instanceGroups.createRootTitle')
  const lifecycleTitle = lifecycleConfirm
    ? t(
        lifecycleConfirm.op === 'start'
          ? 'danger.startInstanceTitle'
          : lifecycleConfirm.op === 'stop'
            ? 'danger.stopInstanceTitle'
            : 'danger.restartInstanceTitle',
        { name: lifecycleConfirm.name },
      )
    : ''
  const lifecycleDescription = lifecycleConfirm
    ? t(
        lifecycleConfirm.op === 'start'
          ? 'danger.startInstanceDesc'
          : lifecycleConfirm.op === 'stop'
            ? 'danger.stopInstanceDesc'
            : 'danger.restartInstanceDesc',
      )
    : undefined
  const lifecycleConfirmLabel = lifecycleConfirm
    ? t(
        lifecycleConfirm.op === 'start'
          ? 'instances.start'
          : lifecycleConfirm.op === 'stop'
            ? 'instances.stop'
            : 'instances.restart',
      )
    : undefined

  return (
    <div data-testid="sidebar-resource-panel" className="@container/resources relative flex min-h-0 flex-1 flex-col">
      <ServerListToolbar
        mode={selectedMode}
        onModeChange={changeMode}
        query={query}
        onQueryChange={onQueryChange}
        sort={sort}
        onSortChange={changeSort}
        statusFilter={statusFilter}
        onToggleFilter={toggleStatusFilter}
        onClearFilters={() => setStatusFilter(new Set())}
        create={mode === 'groupTree' ? {
          label: t(currentFolder ? 'instanceGroups.newChild' : 'sidebarResource.newGroup'),
          onClick: currentFolder ? () => openCreateChildDialog(currentFolder) : openCreateRootDialog,
          disabled: !actions.canWrite || groupState !== 'ready',
          title: !actions.canWrite ? t('sidebarResource.writeDenied') : undefined,
        } : mode === 'free' ? {
          label: t('sidebarResource.newFolder'),
          onClick: openCreateFolderDialog,
          disabled: !layoutReady,
        } : undefined}
      />

      {onRetryFreeLayout && (
        <div role="alert" className="flex items-center gap-2 px-2 py-1 text-xs text-muted-foreground">
          <span>{t('sidebarResource.freeLayoutLoadFailed')}</span>
          <Button type="button" size="sm" variant="outline" onClick={onRetryFreeLayout}>
            {t('common.retry')}
          </Button>
        </div>
      )}

      {/*
        置顶区（独立于分组，用户要求）：拖任意服务器行到这里即置顶。
        它**不参与**下面的虚拟化——收藏数量是人手工攒的（`FAVORITES_LIMIT=32` 上限），
        列表短、且是拖放落点（护栏要求：拖拽依赖元素持续存在，不能进滚动回收的集合）。
      */}
      {searching && (
        <div className="mx-3 mb-1 text-[11px] text-muted-foreground" role="status">
          {t('sidebarResource.globalResults')}
        </div>
      )}
      <PinnedZone
        rows={searching && (pending || searchFailed) ? [] : pinnedRows}
        active={pinDropActive}
        draggingId={draggingId}
        nodeLabelOf={nodeLabelOf}
        metrics={metrics}
        menu={rowMenu}
        onOpen={onOpen}
        onUnpin={(id) => {
          unpinFavoriteServer(id)
          notify('success', t('sidebarResource.unpinnedGlobal'))
        }}
        onDropRow={(id, scope) => {
          setPinDropActive(false)
          handleDropOnGlobalPin(id, scope)
        }}
        onDragStateChange={handleDragStateChange}
        onDropActiveChange={setPinDropActive}
        mergeDropKey={mergeDropKey}
        onMergeDropEnter={(key) => setMergeDropKey(key)}
        onMergeDropLeave={(key) => setMergeDropKey((cur) => (cur === key ? null : cur))}
        onMergeDrop={(sourceId, targetId) => mergeInstancesIntoFreeFolder(sourceId, targetId)}
        activeInstanceId={activeInstanceId}
      />
      <FolderLocation path={path} onNavigate={setFocusId} />

      {/*
        虚拟化列表：千级实例时只挂载可视窗口内的行（约 20 行），DOM 量从 N 降到常数。
        `data-slot` 保留在滚动容器上，原有选择器（含测试）不受影响。
        段容器 `sidebar-resource-section` 在虚拟化下不再按段包裹（段会被窗口切断），
        其语义改由行上的 `data-section` 承担。
        容器本身也是分组拖拽的「根落点」：把分组拖到空白处即移回根。
      */}
      <div
        ref={containerRef}
        onScroll={onScroll}
        onDragOver={(event) => {
          if (mode === 'free') {
            // 自由模式空白处接受实例拖拽（含置顶行）；文件夹拖拽不接收。
            const types = event.dataTransfer.types
            const draggedPayload = freeDrag ?? readFreeDragPayload(event.dataTransfer)
            const acceptsInstance =
              draggedPayload?.kind === 'instance' ||
              (types.includes(PIN_SCOPE_DRAG_MIME) && types.includes(SERVER_DRAG_MIME))
            if (!acceptsInstance) return
            event.preventDefault()
            event.dataTransfer.dropEffect = 'move'
            return
          }
          if (!actions.canWrite) return
          const types = event.dataTransfer.types
          if (types.includes(GROUP_DRAG_MIME) && !isRootTarget(event)) return
          if (!types.includes(GROUP_DRAG_MIME) && !types.includes(SERVER_DRAG_MIME)) return
          event.preventDefault()
          event.dataTransfer.dropEffect = 'move'
        }}
        onDrop={(event) => {
          if (mode === 'free') {
            handleFreeRootDrop(event)
            return
          }
          if (!actions.canWrite) return
          const types = event.dataTransfer.types
          if (types.includes(GROUP_DRAG_MIME)) {
            if (!isRootTarget(event)) return
            event.preventDefault()
            const groupId = Number.parseInt(event.dataTransfer.getData(GROUP_DRAG_MIME), 10)
            clearDragState()
            if (Number.isFinite(groupId) && groupId > 0) void reparentGroup(groupId, null)
            return
          }
          if (types.includes(SERVER_DRAG_MIME)) {
            event.preventDefault()
            const id = readServerDragId(event.dataTransfer)
            const scope = readPinDragScope(event.dataTransfer)
            clearDragState()
            handleDropPinOnBlank(id, scope)
          }
        }}
        data-slot="sidebar-resource-list"
        data-folder-id={currentFolder?.id}
        aria-busy={pending}
        data-group-root-drop-active={
          mode !== 'free' && draggingGroupId !== null && actions.canWrite ? 'true' : undefined
        }
        className={cn(
          'min-h-0 flex-1 overflow-y-auto scrollbar-none px-[9px] pb-[12px]',
          mode === 'free' && freeDrag?.kind === 'instance' && 'ring-1 ring-inset ring-primary/10',
          mode !== 'free' && draggingGroupId !== null && actions.canWrite && 'ring-1 ring-inset ring-primary/30',
        )}
      >
        {mode !== 'free' && draggingGroupId !== null && actions.canWrite && (
          <div
            data-testid="sidebar-group-root-drop-hint"
            className="mb-[4px] rounded-md border border-dashed border-primary/50 bg-primary/5 px-[8px] py-[5px] text-center text-[10px] text-primary"
          >
            {t('sidebarResource.rootDropHint')}
          </div>
        )}
        {pending ? (
          <div role="status" className="space-y-2 px-1 py-2" aria-label={t('common.loading')}>
            <div className="h-7 rounded-md bg-muted motion-safe:animate-pulse" />
            <div className="h-7 w-3/4 rounded-md bg-muted motion-safe:animate-pulse" />
          </div>
        ) : searchFailed ? (
          <p role="alert" className="px-2 py-3 text-xs text-muted-foreground">{t('sidebarResource.searchFailed')}</p>
        ) : lines.length === 0 ? (
          mode === 'groupTree' && groupTree.length === 0 && !hasFilter ? (
            <div data-testid="sidebar-group-empty" className="px-[8px] py-[10px] text-[11px] text-muted-foreground">
              <p className="font-medium text-foreground/80">{t('sidebarResource.noGroups')}</p>
              <p className="mt-0.5 text-[10px] leading-relaxed text-muted-foreground/70">
                {t('sidebarResource.noGroupsHint')}
              </p>
              {actions.canWrite && (
                <Button type="button" variant="outline" size="xs" className="mt-2" onClick={openCreateRootDialog}>
                  <FolderPlus className="size-3" /> {t('sidebarResource.newGroup')}
                </Button>
              )}
            </div>
          ) : !currentFolder && pinnedRows.length > 0 ? null : (
            <p className="px-2 py-3 text-xs text-muted-foreground">
              {t(currentFolder && !hasFilter
                ? currentFolder.instanceCount > 0 ? 'sidebarResource.pinnedElsewhere' : 'sidebarResource.emptyFolder'
                : 'sidebarResource.empty')}
            </p>
          )
        ) : (
          // 上占位 + 窗口 + 下占位：占位撑出完整滚动高度，窗口内才是真实 DOM。
          <div key={mode + ':' + (currentFolder?.id ?? 'root')} style={{ height: totalSize }}
            className="motion-safe:animate-[jm-page-in_140ms_ease-out]">
            <div style={{ height: range.before }} />
            {/* 拖出虚拟窗口后仍在同一组 key 中保留源节点，避免重挂导致浏览器取消拖拽。 */}
            {(pinnedDraggedLine ? [...visibleLines, pinnedDraggedLine] : visibleLines).map((line) => (
              <div key={line.key} className={line === pinnedDraggedLine ? 'pointer-events-none absolute -left-[9999px] top-0' : 'contents'}>
                {renderLine(line)}
              </div>
            ))}
            <div style={{ height: range.after }} />
          </div>
        )}

        {!pending && truncated && (
          <p className="px-[8px] pt-[8px] text-[10px] leading-relaxed text-muted-foreground/70">
            {t('sidebarResource.truncated', { loaded: loadedCount, total: totalCount })}
          </p>
        )}
      </div>

      {tagsTarget && (
        <InstanceTagsDialog
          instanceName={tagsTarget.name}
          labels={tagsTarget.labels}
          tags={editableTagsOf(tagsTarget.tags)}
          lockedTags={lockedTagsOf(tagsTarget.tags)}
          saving={tagsSaving}
          onClose={() => {
            if (!tagsSaving) setTagsTarget(null)
          }}
          onSave={saveTags}
        />
      )}

      <Dialog open={groupDialog !== null} onOpenChange={(open) => { if (!open && !groupSubmitting) setGroupDialog(null) }}>
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-md`}>
          <DialogHeader>
            <DialogTitle>{groupDialogTitle}</DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="space-y-3">
            {groupDialog && groupDialog.mode !== 'rename' && (
              <div>
                <label className="text-xs font-medium text-muted-foreground">
                  {t('sidebarResource.parentGroup')}
                </label>
                <NativeSelect
                  aria-label={t('sidebarResource.parentGroup')}
                  value={groupDialog.mode === 'create-child' ? String(groupDialog.parentId) : ''}
                  onChange={(event) => {
                    const raw = event.target.value
                    if (!raw) {
                      setGroupDialog({ mode: 'create-root' })
                      return
                    }
                    const id = Number.parseInt(raw, 10)
                    const parent = groupTree.find((node) => node.id === id)
                    if (parent) setGroupDialog({ mode: 'create-child', parentId: parent.id, parentName: parent.name })
                  }}
                  className="mt-1 w-full"
                >
                  <option value="">{t('sidebarResource.rootGroup')}</option>
                  {[...groupTree]
                    .sort((a, b) => groupDisplayLabel(groupTree, a).localeCompare(groupDisplayLabel(groupTree, b)))
                    .map((group) => (
                      <option key={group.id} value={String(group.id)}>
                        {groupDisplayLabel(groupTree, group)}
                      </option>
                    ))}
                </NativeSelect>
              </div>
            )}
            <Input
              autoFocus
              data-testid="sidebar-group-name-input"
              value={groupName}
              onChange={(event) => setGroupName(event.target.value)}
              placeholder={t('instanceGroups.namePlaceholder')}
              maxLength={128}
              onKeyDown={(event) => {
                if (event.key === 'Enter') void submitGroupDialog()
              }}
            />
          </ScrollableDialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setGroupDialog(null)} disabled={groupSubmitting}>
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              data-testid="sidebar-group-name-submit"
              onClick={() => void submitGroupDialog()}
              disabled={!groupName.trim() || groupSubmitting}
            >
              {t('common.confirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={folderDialog !== null}
        onOpenChange={(open) => {
          if (!open && !folderSubmitting) setFolderDialog(null)
        }}
      >
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-md`}>
          <DialogHeader>
            <DialogTitle>
              {t(
                folderDialog?.mode === 'rename'
                  ? 'sidebarResource.renameFolderTitle'
                  : 'sidebarResource.newFolderTitle',
              )}
            </DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="space-y-3">
            <Input
              autoFocus
              data-testid="sidebar-free-folder-name-input"
              value={folderName}
              disabled={folderSubmitting}
              onChange={(event) => setFolderName(event.target.value)}
              placeholder={t('sidebarResource.folderNamePlaceholder')}
              maxLength={128}
              onKeyDown={(event) => {
                if (event.key === 'Enter' && !event.nativeEvent.isComposing) void submitFolderDialog()
              }}
            />
          </ScrollableDialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" disabled={folderSubmitting} onClick={() => setFolderDialog(null)}>
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              data-testid="sidebar-free-folder-name-submit"
              onClick={submitFolderDialog}
              disabled={folderSubmitting || !layoutReady || !folderName.trim()}
            >
              {t('common.confirm')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={mergeDialog !== null} onOpenChange={(open) => { if (!open && !mergeSubmitting) setMergeDialog(null) }}>
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-md`}>
          <DialogHeader>
            <DialogTitle>
              {t('sidebarResource.mergeDialogTitle', { name: mergeDialog?.source.name ?? '' })}
            </DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="space-y-3">
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t('sidebarResource.mergeDialogHint')}
            </p>
            <NativeSelect
              aria-label={t('sidebarResource.mergeTarget')}
              value={mergeTargetId == null ? '' : String(mergeTargetId)}
              onChange={(event) => {
                const next = Number.parseInt(event.target.value, 10)
                setMergeTargetId(Number.isFinite(next) && next > 0 ? next : null)
              }}
              className="w-full"
            >
              <option value="">{t('sidebarResource.mergeTargetPlaceholder')}</option>
              {mergeTargets.map((target) => (
                <option key={target.id} value={String(target.id)}>
                  {groupPathOf(groupTree, target.id).map((g) => g.name).join(' / ') || target.name}
                </option>
              ))}
            </NativeSelect>
          </ScrollableDialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setMergeDialog(null)} disabled={mergeSubmitting}>
              {t('common.cancel')}
            </Button>
            <Button
              type="button"
              variant="destructive"
              data-testid="sidebar-group-merge-submit"
              onClick={() => void submitMerge()}
              disabled={mergeTargetId == null || mergeSubmitting}
            >
              {t('sidebarResource.mergeAction')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 生命周期二次确认：菜单只打开本弹窗，确认后才调用启停重启 action。 */}
      <DangerConfirm
        open={lifecycleConfirm !== null}
        title={lifecycleTitle}
        description={lifecycleDescription}
        confirmLabel={lifecycleConfirmLabel}
        onCancel={() => setLifecycleConfirm(null)}
        onConfirm={() => {
          if (!lifecycleConfirm) return
          const { id, op } = lifecycleConfirm
          setLifecycleConfirm(null)
          const current = loadedById.get(id)
          if (!actions.canOperate || !current || !sidebarLifecycleControls(current, nodeById.get(current.nodeId)?.status === 0)[op]) {
            notify('error', t(!actions.canOperate ? 'permissions.operateDenied' : `sidebarResource.${op}Unavailable`))
            return
          }
          if (op === 'start') actions.onStartInstance(id)
          else if (op === 'stop') actions.onStopInstance(id)
          else actions.onRestartInstance(id)
        }}
      />
    </div>
  )
}

/** 
 * 行尾：在线人数「当前/最大」。
 *
 * 三种情形分别处理，都不写占位符（这一列极窄，`--` 比空白更干扰扫读）：
 * - 都有值 → `16/50`；
 * - 只有当前人数（上限缺测，如代理未提供 maxplayers）→ `16人`；
 * - 都没有 → 空。
 *
 * 取整与「上限缺测」的判定都在 `lib/console/metric-display`（与悬停卡共用同一份实现，
 * 避免两处各写一遍、只修对一处——那正是悬浮卡显示 `18.208000000000002` 的成因）。
 */
function rowPlayerText(snapshot: InstanceMetricSnapshot | undefined): string {
  if (!snapshot) return ''
  return formatPlayersRatio(snapshot.players, snapshot.playersMax)
}

/** 实例行菜单的共享上下文（右键菜单与「更多」下拉共用同一份动作）。 */
interface RowMenuProps {
  actions: SidebarResourceActions
  groupTree: InstanceGroupNode[]
  nodeById: Map<number, NodeInfo>
  onEditTags: (row: PanelRow) => void
  /** 生命周期操作先打开二次确认框（不直接调用 action）。 */
  onRequestLifecycle: (row: PanelRow, op: LifecycleOp) => void
}

type MenuVariant = 'context' | 'dropdown'

/** 菜单项适配器：同一组动作同时服务右键菜单与「更多」下拉（触屏/窄屏入口）。 */
function SidebarMenuItem({
  menu,
  children,
  disabled,
  onSelect,
  className,
  itemVariant = 'default',
  title,
  testId,
}: {
  menu: MenuVariant
  children?: ReactNode
  disabled?: boolean
  onSelect?: (event: Event) => void
  className?: string
  itemVariant?: 'default' | 'destructive'
  title?: string
  testId?: string
}) {
  const props = {
    disabled,
    onSelect,
    className,
    variant: itemVariant,
    title,
    'data-testid': testId,
  }
  return menu === 'context' ? (
    <ContextMenuItem {...props}>{children}</ContextMenuItem>
  ) : (
    <DropdownMenuItem {...props}>{children}</DropdownMenuItem>
  )
}

function SidebarMenuSeparator({ menu }: { menu: MenuVariant }) {
  return menu === 'context' ? <ContextMenuSeparator /> : <DropdownMenuSeparator />
}

function SidebarMenuSub({ menu, children }: { menu: MenuVariant; children?: ReactNode }) {
  return menu === 'context' ? <ContextMenuSub>{children}</ContextMenuSub> : <DropdownMenuSub>{children}</DropdownMenuSub>
}

function SidebarMenuSubTrigger({
  menu,
  children,
  disabled,
  title,
  testId,
}: {
  menu: MenuVariant
  children?: ReactNode
  disabled?: boolean
  title?: string
  testId?: string
}) {
  return menu === 'context' ? (
    <ContextMenuSubTrigger disabled={disabled} title={title} data-testid={testId}>
      {children}
    </ContextMenuSubTrigger>
  ) : (
    <DropdownMenuSubTrigger disabled={disabled} title={title} data-testid={testId}>
      {children}
    </DropdownMenuSubTrigger>
  )
}

function SidebarMenuSubContent({ menu, children }: { menu: MenuVariant; children?: ReactNode }) {
  return menu === 'context' ? (
    <ContextMenuSubContent className="max-h-72 overflow-y-auto">{children}</ContextMenuSubContent>
  ) : (
    <DropdownMenuSubContent className="max-h-72 overflow-y-auto">{children}</DropdownMenuSubContent>
  )
}

/** 分组的完整路径文案（同名分组靠路径区分）。 */
function groupDisplayLabel(groupTree: InstanceGroupNode[], node: InstanceGroupNode): string {
  const path = groupPathOf(groupTree, node.id)
  if (path.length === 0) return node.name
  return path.map((item) => item.name).join(' / ')
}

/** 实例连接地址（节点 host:serverPort；缺主机/端口返回 null）。 */
function addressOfRow(row: PanelRow, nodeById: Map<number, NodeInfo>): string | null {
  if (row.kind !== 'instance') return null
  const node = nodeById.get(row.inst.nodeId)
  const host = node?.host?.trim()
  const port = row.inst.serverPort
  if (!host || !Number.isInteger(port) || port <= 0) return null
  const formatted = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host
  return `${formatted}:${port}`
}

/** 实例行菜单动作：打开 / 置顶 / 启停重启 / 编辑标签 / 分组归属 / 复制 ID 与地址。 */
function InstanceRowMenuItems({
  menu,
  row,
  pinned,
  folderPinned = false,
  currentGroupId,
  freeFolderId,
  rowMenu,
  onOpen,
  onTogglePin,
  onToggleFolderPin,
}: {
  menu: MenuVariant
  row: PanelRow
  pinned: boolean
  /** 该行当前是否置顶在其所在文件夹内。 */
  folderPinned?: boolean
  currentGroupId?: number
  /** 自由模式下该行所属文件夹 id（用于显示置顶/取消文件夹置顶）。 */
  freeFolderId?: string
  rowMenu: RowMenuProps
  onOpen: () => void
  onTogglePin: () => void
  onToggleFolderPin?: () => void
}) {
  const { t } = useTranslation()
  const { actions, groupTree } = rowMenu
  const inst = row.kind === 'instance' ? row.inst : undefined
  const controls = sidebarLifecycleControls(inst, !!inst && rowMenu.nodeById.get(inst.nodeId)?.status === 0)
  const writeDenied = !actions.canWrite ? t('sidebarResource.writeDenied') : undefined
  const notLoadedHint = !inst ? t('sidebarResource.instanceNotLoaded') : undefined
  const operateHint = !actions.canOperate ? t('permissions.operateDenied') : undefined
  const startHint = operateHint ?? notLoadedHint ?? (controls.start ? undefined : t('sidebarResource.startUnavailable'))
  const stopHint = operateHint ?? notLoadedHint ?? (controls.stop ? undefined : t('sidebarResource.stopUnavailable'))
  const restartHint = operateHint ?? notLoadedHint ?? (controls.restart ? undefined : t('sidebarResource.restartUnavailable'))
  const memberOf = inst
    ? groupTree.filter((group) => (group.memberInstanceIds ?? []).includes(inst.id))
    : []
  const groupChoices = useMemo(
    () =>
      [...groupTree].sort((a, b) =>
        groupDisplayLabel(groupTree, a).localeCompare(groupDisplayLabel(groupTree, b)),
      ),
    [groupTree],
  )
  const address = addressOfRow(row, rowMenu.nodeById)

  const addToGroup = (group: InstanceGroupNode) => {
    if (!inst) return
    void actions
      .onAddGroupMembers({ id: group.id, instanceIds: [inst.id] })
      .then((res) => {
        const added = typeof res?.added === 'number' ? res.added : 1
        actions.notify('success', t('sidebarResource.addedToGroup', { count: added }))
      })
      .catch((err) => actions.notify('error', apiErrorMessage(err, t('sidebarResource.addToGroupFailed'))))
  }
  const removeFromGroup = (groupId: number) => {
    if (!inst) return
    void actions
      .onRemoveGroupMembers({ id: groupId, instanceIds: [inst.id] })
      .then(() => actions.notify('success', t('sidebarResource.removedFromGroup')))
      .catch((err) => actions.notify('error', apiErrorMessage(err, t('sidebarResource.removeFromGroupFailed'))))
  }
  const copyValue = (value: string, successKey: string) => {
    void copyToClipboard(value).then((ok) => {
      if (ok) actions.notify('success', t(successKey))
      else actions.notify('error', t('sidebarResource.copyFailed'))
    })
  }

  return (
    <>
      <SidebarMenuItem menu={menu} onSelect={onOpen} testId="sidebar-row-menu-open">
        {t('sidebarResource.menuOpen')}
      </SidebarMenuItem>
      <SidebarMenuItem menu={menu} onSelect={onTogglePin} testId="sidebar-row-menu-pin">
        <Pin className={cn('size-3.5', pinned && 'fill-current')} />
        {t(pinned ? 'sidebarResource.unpin' : 'sidebarResource.pin')}
      </SidebarMenuItem>
      {(currentGroupId != null || freeFolderId != null) && inst && (
        <SidebarMenuItem
          menu={menu}
          disabled={freeFolderId != null ? !onToggleFolderPin : !actions.canWrite || !onToggleFolderPin}
          title={freeFolderId != null ? undefined : writeDenied}
          onSelect={() => onToggleFolderPin?.()}
          testId="sidebar-row-menu-folder-pin"
        >
          <Pin className={cn('size-3.5', folderPinned && 'fill-current')} />
          {t(folderPinned ? 'sidebarResource.unpinFromFolder' : 'sidebarResource.pinToFolder')}
        </SidebarMenuItem>
      )}
      <SidebarMenuSeparator menu={menu} />
      <SidebarMenuItem
        menu={menu}
        disabled={!actions.canOperate || !controls.start}
        title={startHint}
        onSelect={() => rowMenu.onRequestLifecycle(row, 'start')}
        testId="sidebar-row-menu-start"
      >
        <Play className="size-3.5" />
        {t('instances.start')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        disabled={!actions.canOperate || !controls.stop}
        title={stopHint}
        onSelect={() => rowMenu.onRequestLifecycle(row, 'stop')}
        testId="sidebar-row-menu-stop"
      >
        <Square className="size-3.5" />
        {t('instances.stop')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        disabled={!actions.canOperate || !controls.restart}
        title={restartHint}
        onSelect={() => rowMenu.onRequestLifecycle(row, 'restart')}
        testId="sidebar-row-menu-restart"
      >
        <RotateCw className="size-3.5" />
        {t('instances.restart')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        disabled={!actions.canWrite || !inst}
        title={writeDenied ?? notLoadedHint}
        onSelect={() => rowMenu.onEditTags(row)}
        testId="sidebar-row-menu-tags"
      >
        <Tag className="size-3.5" />
        {t('grouping.editTags')}
      </SidebarMenuItem>
      <SidebarMenuSeparator menu={menu} />
      <SidebarMenuSub menu={menu}>
        <SidebarMenuSubTrigger
          menu={menu}
          disabled={!actions.canWrite || !inst || groupTree.length === 0}
          title={writeDenied ?? notLoadedHint}
          testId="sidebar-row-menu-add-to-group"
        >
          <FolderInput className="size-3.5" />
          {t('sidebarResource.addToGroup')}
        </SidebarMenuSubTrigger>
        <SidebarMenuSubContent menu={menu}>
          {groupChoices.length === 0 ? (
            <SidebarMenuItem menu={menu} disabled>
              {t('sidebarResource.noGroups')}
            </SidebarMenuItem>
          ) : (
            groupChoices.map((group) => {
              const already = memberOf.some((item) => item.id === group.id)
              return (
                <SidebarMenuItem
                  key={group.id}
                  menu={menu}
                  disabled={already}
                  title={already ? t('sidebarResource.alreadyInGroup') : undefined}
                  onSelect={() => addToGroup(group)}
                  testId={`sidebar-row-menu-add-group-${group.id}`}
                >
                  {groupDisplayLabel(groupTree, group)}
                </SidebarMenuItem>
              )
            })
          )}
        </SidebarMenuSubContent>
      </SidebarMenuSub>
      {currentGroupId != null && inst && (
        <SidebarMenuItem
          menu={menu}
          disabled={!actions.canWrite}
          title={writeDenied}
          onSelect={() => removeFromGroup(currentGroupId)}
          testId="sidebar-row-menu-remove-current-group"
        >
          <FolderMinus className="size-3.5" />
          {t('sidebarResource.removeFromCurrentGroup')}
        </SidebarMenuItem>
      )}
      {currentGroupId == null && inst && memberOf.length > 0 && (
        <SidebarMenuSub menu={menu}>
          <SidebarMenuSubTrigger
            menu={menu}
            disabled={!actions.canWrite}
            title={writeDenied}
            testId="sidebar-row-menu-remove-from-group"
          >
            <FolderMinus className="size-3.5" />
            {t('sidebarResource.removeFromGroup')}
          </SidebarMenuSubTrigger>
          <SidebarMenuSubContent menu={menu}>
            {memberOf.map((group) => (
              <SidebarMenuItem
                key={group.id}
                menu={menu}
                disabled={!actions.canWrite}
                onSelect={() => removeFromGroup(group.id)}
                testId={`sidebar-row-menu-remove-group-${group.id}`}
              >
                {groupDisplayLabel(groupTree, group)}
              </SidebarMenuItem>
            ))}
          </SidebarMenuSubContent>
        </SidebarMenuSub>
      )}
      <SidebarMenuSeparator menu={menu} />
      <SidebarMenuItem
        menu={menu}
        onSelect={() => copyValue(String(rowId(row)), 'sidebarResource.idCopied')}
        testId="sidebar-row-menu-copy-id"
      >
        <Hash className="size-3.5" />
        {t('sidebarResource.copyId')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        disabled={!address}
        title={!address ? t('sidebarResource.addressUnavailable') : undefined}
        onSelect={() => address && copyValue(address, 'sidebarResource.addressCopied')}
        testId="sidebar-row-menu-copy-address"
      >
        <Copy className="size-3.5" />
        {t('sidebarResource.copyAddress')}
      </SidebarMenuItem>
    </>
  )
}

/** 分组行菜单动作：新建子组 / 重命名 / 标记颜色 / 合并到… / 移到根 / 删除。 */
function GroupRowMenuItems({
  menu,
  node,
  canWrite,
  writeDeniedHint,
  groupTree,
  onCreateChild,
  onRename,
  onMarker,
  onMerge,
  onMoveRoot,
  onDelete,
}: {
  menu: MenuVariant
  node: InstanceGroupNode
  canWrite: boolean
  writeDeniedHint?: string
  groupTree: InstanceGroupNode[]
  onCreateChild: () => void
  onRename: () => void
  onMarker: (marker: string) => void
  onMerge: () => void
  onMoveRoot: () => void
  onDelete: () => void
}) {
  const { t } = useTranslation()
  // 菜单内容只在打开时挂载，不为每个可见组预先枚举或排序候选。
  const hasTarget = useMemo(
    () => canWrite && mergeTargetGroups(groupTree, node.id).length > 0,
    [canWrite, groupTree, node.id],
  )
  const currentMarker = node.marker ?? ''
  return (
    <>
      <SidebarMenuItem
        menu={menu}
        disabled={!canWrite}
        title={writeDeniedHint}
        onSelect={onCreateChild}
        testId="sidebar-group-menu-create-child"
      >
        <FolderPlus className="size-3.5" />
        {t('instanceGroups.newChild')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        disabled={!canWrite}
        title={writeDeniedHint}
        onSelect={onRename}
        testId="sidebar-group-menu-rename"
      >
        <Pencil className="size-3.5" />
        {t('instanceGroups.rename')}
      </SidebarMenuItem>
      <SidebarMenuSub menu={menu}>
        <SidebarMenuSubTrigger menu={menu} disabled={!canWrite} title={writeDeniedHint} testId="sidebar-group-menu-marker">
          <Palette className="size-3.5" />
          {t('sidebarResource.markerColor')}
        </SidebarMenuSubTrigger>
        <SidebarMenuSubContent menu={menu}>
          <SidebarMenuItem
            menu={menu}
            disabled={!canWrite}
            onSelect={() => onMarker('')}
            testId="sidebar-group-menu-marker-none"
          >
            <span className="size-2.5 shrink-0 rounded-full border border-border" aria-hidden="true" />
            {t('sidebarResource.markerNone')}
            {currentMarker === '' && <Check className="ml-auto size-3.5" />}
          </SidebarMenuItem>
          {GROUP_MARKERS.map((marker) => (
            <SidebarMenuItem
              key={marker}
              menu={menu}
              disabled={!canWrite}
              onSelect={() => onMarker(marker)}
              testId={`sidebar-group-menu-marker-${marker}`}
            >
              <span className={cn('size-2.5 shrink-0 rounded-full', markerDotClass(marker))} aria-hidden="true" />
              {t(MARKER_LABEL_KEY[marker] ?? 'sidebarResource.markerNone')}
              {currentMarker === marker && <Check className="ml-auto size-3.5" />}
            </SidebarMenuItem>
          ))}
        </SidebarMenuSubContent>
      </SidebarMenuSub>
      <SidebarMenuItem
        menu={menu}
        disabled={!hasTarget}
        title={writeDeniedHint}
        onSelect={onMerge}
        testId="sidebar-group-menu-merge"
      >
        <Merge className="size-3.5" />
        {t('sidebarResource.mergeGroup')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        disabled={!canWrite || node.parentId == null}
        title={writeDeniedHint}
        onSelect={onMoveRoot}
        testId="sidebar-group-menu-move-root"
      >
        <ArrowUpToLine className="size-3.5" />
        {t('sidebarResource.moveToRoot')}
      </SidebarMenuItem>
      <SidebarMenuSeparator menu={menu} />
      <SidebarMenuItem
        menu={menu}
        disabled={!canWrite}
        title={writeDeniedHint}
        itemVariant="destructive"
        onSelect={onDelete}
        testId="sidebar-group-menu-delete"
      >
        <Trash2 className="size-3.5" />
        {t('common.delete')}
      </SidebarMenuItem>
    </>
  )
}

/**
 * 分组树的一层组头（可交互修订）：折叠箭头 + 标记点 + 名称 + 子树计数 + 更多菜单。
 *
 * 右键与「更多」按钮共用同一组动作（更多按钮对触屏/窄屏常驻可见）；
 * 行本身可拖拽：拖到别的组行=嵌套，拖到列表空白=移回根，前端按 `canReparentGroup` 防环。
 */
function FolderChevron({ collapsed }: { collapsed: boolean }) {
  return <ChevronRight aria-hidden="true" className={cn('size-3.5 shrink-0 transition-transform duration-150 motion-reduce:transition-none', !collapsed && 'rotate-90')} />
}

function FolderGlyph({ collapsed }: { collapsed: boolean }) {
  const Icon = collapsed ? Folder : FolderOpen
  return <Icon aria-hidden="true" className="size-4 shrink-0 fill-primary/10 text-primary/85" />
}

function GroupTreeBranch({
  node,
  label,
  depth,
  count,
  hasChildren,
  remoteOnly,
  onEnter,
  collapsed,
  canWrite,
  writeDeniedHint,
  dropTarget,
  dragging,
  groupTree,
  onToggle,
  onCreateChild,
  onRename,
  onMarker,
  onMerge,
  onMoveRoot,
  onDelete,
  onDropTargetEnter,
  onDropTargetLeave,
  onDropInstances,
  onDropGroup,
  onDragGroupStateChange,
}: {
  node: InstanceGroupNode
  label: string
  depth: number
  count: number
  hasChildren: boolean
  remoteOnly: boolean
  onEnter: () => void
  collapsed: boolean
  canWrite: boolean
  writeDeniedHint?: string
  dropTarget: boolean
  dragging: boolean
  groupTree: InstanceGroupNode[]
  onToggle: () => void
  onCreateChild: () => void
  onRename: () => void
  onMarker: (marker: string) => void
  onMerge: () => void
  onMoveRoot: () => void
  onDelete: () => void
  onDropTargetEnter: () => void
  onDropTargetLeave: () => void
  onDropInstances: (instanceIds: number[], scope?: PinDragScope | null) => void
  onDropGroup: (sourceGroupId: number) => void
  onDragGroupStateChange: (groupId: number | null) => void
}) {
  const { t } = useTranslation()
  const markerClass = markerDotClass(node.marker)
  const menuItems = (menu: MenuVariant) => (
    <GroupRowMenuItems
      menu={menu}
      node={node}
      canWrite={canWrite}
      writeDeniedHint={writeDeniedHint}
      groupTree={groupTree}
      onCreateChild={onCreateChild}
      onRename={onRename}
      onMarker={onMarker}
      onMerge={onMerge}
      onMoveRoot={onMoveRoot}
      onDelete={onDelete}
    />
  )

  const row = (
    <div
      role="treeitem"
      aria-level={depth + 1}
      aria-expanded={hasChildren ? !collapsed : undefined}
      aria-selected={false}
      tabIndex={0}
      data-slot="sidebar-resource-group-branch"
      data-testid={`sidebar-group-row-${node.id}`}
      data-marker={node.marker || undefined}
      title={groupPathOf(groupTree, node.id).map(n => n.name).join(' / ')}
      data-drop-target={dropTarget || undefined}
      draggable={canWrite || undefined}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return
        if (event.key === 'ArrowRight') {
          event.preventDefault()
          onEnter()
        } else if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          if (remoteOnly) onEnter()
          else if (hasChildren) onToggle()
        }
      }}
      onClick={() => {
        if (remoteOnly) onEnter()
        else if (hasChildren) onToggle()
      }}
      onDragStart={(event) => {
        if (!canWrite) return
        event.stopPropagation()
        event.dataTransfer.setData(GROUP_DRAG_MIME, String(node.id))
        event.dataTransfer.effectAllowed = 'move'
        onDragGroupStateChange(node.id)
      }}
      onDragEnd={() => onDragGroupStateChange(null)}
      onDragOver={(event) => {
        if (!canWrite) return
        const types = event.dataTransfer.types
        const hasGroup = types.includes(GROUP_DRAG_MIME)
        const hasServer = types.includes(SERVER_DRAG_MIME)
        if (!hasGroup && !hasServer) return
        event.preventDefault()
        event.stopPropagation()
        event.dataTransfer.dropEffect = hasGroup ? 'move' : 'copy'
        onDropTargetEnter()
      }}
      onDragLeave={(event) => {
        if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
        onDropTargetLeave()
      }}
      onDrop={(event) => {
        if (!canWrite) return
        event.preventDefault()
        event.stopPropagation()
        onDropTargetLeave()
        const groupRaw = event.dataTransfer.getData(GROUP_DRAG_MIME)
        if (groupRaw) {
          const sourceId = Number.parseInt(groupRaw, 10)
          onDragGroupStateChange(null)
          if (Number.isFinite(sourceId) && sourceId > 0) onDropGroup(sourceId)
          return
        }
        const serverId = readServerDragId(event.dataTransfer)
        if (serverId > 0) {
          const pinScope = readPinDragScope(event.dataTransfer)
          onDropInstances([serverId], pinScope)
        }
      }}
      className={cn(
        'group/grp flex h-8 min-w-0 items-center gap-1 rounded-md pr-0.5 text-xs font-medium transition-colors hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring/40',
        depth === 0 ? 'pl-1' : depth === 1 ? 'pl-3 @max-[225px]/resources:pl-2' : 'pl-5 @max-[225px]/resources:pl-3',
        dropTarget && 'bg-primary/10 ring-1 ring-primary/40 ring-inset',
        dragging && 'opacity-50',
        canWrite && 'cursor-grab active:cursor-grabbing',
      )}
      style={{
        borderLeft: node.marker ? `2px solid ${MARKER_BORDER_COLOR[node.marker] ?? '#a1a1aa'}` : undefined,
      }}
    >
      {hasChildren ? (
        <Button
          type="button"
          variant="invisible"
          size="auto"
          onClick={(event) => {
            event.stopPropagation()
            onToggle()
          }}
          aria-label={t('instanceGroups.toggle')}
          title={t('instanceGroups.toggle')}
          className="flex size-[16px] shrink-0 items-center justify-center rounded-[var(--radius-mini)] text-muted-foreground hover:bg-muted-foreground/10 hover:text-foreground"
        >
          <FolderChevron collapsed={collapsed} />
        </Button>
      ) : (
        <span className="size-[16px] shrink-0" aria-hidden="true" />
      )}
      <FolderGlyph collapsed={!hasChildren || collapsed} />
      {markerClass && (
        <span data-testid={`sidebar-group-marker-${node.id}`} className={cn('size-2 shrink-0 rounded-full', markerClass)} />
      )}
      <span className="min-w-0 flex-1 truncate">{label}</span>
      <span className="shrink-0 text-[11px] font-normal tabular-nums text-muted-foreground">{count}</span>
      <Button
        type="button" variant="invisible" size="auto"
        className="size-6 shrink-0 rounded text-muted-foreground hover:bg-background hover:text-primary [@media(hover:none)]:size-8"
        aria-label={t('sidebarResource.enterFolder', { name: label })}
        title={t('sidebarResource.enterFolder', { name: label })}
        onClick={event => {
          event.stopPropagation()
          onEnter()
        }}
      >
        <ArrowRight className="size-3.5" />
      </Button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="invisible"
            size="auto"
            onClick={(event) => event.stopPropagation()}
            aria-label={t('sidebarResource.groupActions')}
            title={t('sidebarResource.groupActions')}
            data-testid={`sidebar-group-more-${node.id}`}
            className="flex size-6 @max-[225px]/resources:size-5 shrink-0 items-center justify-center rounded-md text-muted-foreground/70 transition-opacity hover:bg-muted-foreground/10 hover:text-foreground [@media(hover:none)]:size-8"
          >
            <Ellipsis className="size-3.5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-44" onClick={(event) => event.stopPropagation()}>
          {menuItems('dropdown')}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>{row}</ContextMenuTrigger>
      <ContextMenuContent className="w-44">{menuItems('context')}</ContextMenuContent>
    </ContextMenu>
  )
}

/**
 * 文件夹内置顶分隔线（高 10px）：无可见文字，仅一条横向分隔线。
 *
 * 仍是拖放落点：把任意实例拖到这里即置顶到该文件夹（空态时同样作为落点出现）。
 */
function FolderPinHead({
  node,
  depth,
  canWrite,
  dropActive,
  onDropActiveChange,
  onDropInstance,
}: {
  node: InstanceGroupNode
  depth: number
  canWrite: boolean
  dropActive: boolean
  onDropActiveChange: (active: boolean) => void
  onDropInstance: (sourceId: number, scope: PinDragScope | null) => void
}) {
  const { t } = useTranslation()
  return (
    <div
      data-slot="sidebar-folder-pin-head"
      data-testid={`sidebar-folder-pin-head-${node.id}`}
      data-drop-target={dropActive || undefined}
      aria-label={t('sidebarResource.folderPinnedZone')}
      title={t('sidebarResource.folderPinnedZone')}
      onDragOver={(event) => {
        if (!canWrite) return
        if (!event.dataTransfer.types.includes(SERVER_DRAG_MIME)) return
        event.preventDefault()
        event.stopPropagation()
        event.dataTransfer.dropEffect = 'move'
        onDropActiveChange(true)
      }}
      onDragLeave={(event) => {
        if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
        onDropActiveChange(false)
      }}
      onDrop={(event) => {
        if (!event.dataTransfer.types.includes(SERVER_DRAG_MIME)) return
        event.preventDefault()
        event.stopPropagation()
        onDropActiveChange(false)
        if (!canWrite) return
        const sourceId = readServerDragId(event.dataTransfer)
        const scope = readPinDragScope(event.dataTransfer)
        if (sourceId > 0) onDropInstance(sourceId, scope)
      }}
      className={cn(
        'flex h-[10px] items-center rounded-[var(--radius)] transition-colors',
        dropActive && 'bg-primary/5',
      )}
      style={{ paddingLeft: `${4 + Math.min(2, Math.max(0, depth)) * 8}px`, paddingRight: '6px' }}
    >
      <span
        data-slot="folder-pin-divider"
        className={cn('block h-px w-full rounded', dropActive ? 'bg-primary' : 'bg-border')}
      />
    </div>
  )
}

/** 自由模式文件夹菜单（右键与「更多」下拉共用）：重命名 / 置顶切换 / 解散文件夹。 */
function FreeFolderMenuItems({
  menu,
  folder,
  onRename,
  onTogglePin,
  onDissolve,
}: {
  menu: MenuVariant
  folder: SidebarFreeFolderNode
  onRename: () => void
  onTogglePin: () => void
  onDissolve: () => void
}) {
  const { t } = useTranslation()
  const pinned = folder.folderPinned === true
  return (
    <>
      <SidebarMenuItem
        menu={menu}
        className="text-xs"
        onSelect={onRename}
        testId="sidebar-free-folder-menu-rename"
      >
        <Pencil className="size-3.5" />
        {t('sidebarResource.renameFolder')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        className="text-xs"
        onSelect={onTogglePin}
        testId="sidebar-free-folder-menu-pin"
      >
        <Pin className={cn('size-3.5', pinned && 'fill-current')} />
        {t(pinned ? 'sidebarResource.unpinFolder' : 'sidebarResource.pinFolder')}
      </SidebarMenuItem>
      <SidebarMenuItem
        menu={menu}
        className="text-xs"
        itemVariant="destructive"
        onSelect={onDissolve}
        testId="sidebar-free-folder-menu-dissolve"
      >
        <Trash2 className="size-3.5" />
        {t('sidebarResource.dissolveFolder')}
      </SidebarMenuItem>
    </>
  )
}

/** 自由模式文件夹头（高 28px）：折叠箭头 + 文件夹图标 + 名称 + 可见成员数 + 菜单（右键/更多同源）。 */
function FreeFolderRow({
  folder,
  count,
  collapsed,
  dropPosition,
  dragging,
  onToggle,
  onRename,
  onTogglePin,
  onDissolve,
  onDragStart,
  onDragEnd,
  onDragOver,
  onDragLeave,
  onDrop,
}: {
  folder: SidebarFreeFolderNode
  count: number
  collapsed: boolean
  dropPosition: FreeDropPosition | null
  dragging: boolean
  onToggle: () => void
  onRename: () => void
  onTogglePin: () => void
  onDissolve: () => void
  onDragStart: (event: ReactDragEvent<HTMLDivElement>) => void
  onDragEnd: () => void
  onDragOver: (event: ReactDragEvent<HTMLDivElement>) => void
  onDragLeave: (event: ReactDragEvent<HTMLDivElement>) => void
  onDrop: (event: ReactDragEvent<HTMLDivElement>) => void
}) {
  const { t } = useTranslation()
  const showBefore = dropPosition === 'before'
  const showAfter = dropPosition === 'after'
  const row = (
    <div
      role="treeitem"
      aria-expanded={!collapsed}
      aria-selected={false}
      tabIndex={0}
      data-slot="sidebar-free-folder-row"
      data-testid={`sidebar-free-folder-row-${folder.id}`}
      data-drop-pos={dropPosition ?? undefined}
      data-drop-target={dropPosition === 'inside' ? 'true' : undefined}
      draggable
      onDragStart={onDragStart}
      onDragEnd={onDragEnd}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          onToggle()
        }
      }}
      className={cn(
        'relative flex h-8 cursor-grab items-center gap-1 rounded-md pr-0.5 pl-1 text-xs font-medium transition-colors hover:bg-muted active:cursor-grabbing',
        dragging && 'opacity-50',
        dropPosition === 'inside' && 'bg-primary/10 ring-1 ring-primary/40 ring-inset',
      )}
    >
      {showBefore && (
        <span
          data-testid="free-drop-indicator-before"
          className="pointer-events-none absolute inset-x-0 top-0 z-10 h-[2px] rounded bg-primary"
        />
      )}
      {showAfter && (
        <span
          data-testid="free-drop-indicator-after"
          className="pointer-events-none absolute inset-x-0 bottom-0 z-10 h-[2px] rounded bg-primary"
        />
      )}
      <Button
        type="button"
        variant="invisible"
        size="auto"
        onClick={(event) => {
          event.stopPropagation()
          onToggle()
        }}
        aria-label={t('sidebarResource.folderToggle')}
        title={t('sidebarResource.folderToggle')}
        data-testid={`sidebar-free-folder-toggle-${folder.id}`}
        className="flex size-[16px] shrink-0 items-center justify-center rounded-[var(--radius-mini)] text-muted-foreground hover:bg-muted-foreground/10 hover:text-foreground"
      >
        <FolderChevron collapsed={collapsed} />
      </Button>
      <FolderGlyph collapsed={collapsed} />
      <span
        className="min-w-0 flex-1 truncate"
        onClick={() => onToggle()}
      >
        {folder.name}
      </span>
      <span
        data-testid={`sidebar-free-folder-count-${folder.id}`}
        className="shrink-0 font-mono text-[10px] tabular-nums text-muted-foreground/60"
      >
        {count}
      </span>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="invisible"
            size="auto"
            onClick={(event) => event.stopPropagation()}
            aria-label={t('sidebarResource.folderActions')}
            title={t('sidebarResource.folderActions')}
            data-testid={`sidebar-free-folder-more-${folder.id}`}
            className="flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground/70 transition-opacity hover:bg-muted-foreground/10 hover:text-foreground [@media(hover:none)]:size-8"
          >
            <Ellipsis className="size-3.5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-44" onClick={(event) => event.stopPropagation()}>
          <FreeFolderMenuItems
            menu="dropdown"
            folder={folder}
            onRename={onRename}
            onTogglePin={onTogglePin}
            onDissolve={onDissolve}
          />
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>{row}</ContextMenuTrigger>
      <ContextMenuContent className="w-44" onClick={(event) => event.stopPropagation()}>
        <FreeFolderMenuItems
          menu="context"
          folder={folder}
          onRename={onRename}
          onTogglePin={onTogglePin}
          onDissolve={onDissolve}
        />
      </ContextMenuContent>
    </ContextMenu>
  )
}

/** 自由模式文件夹内置顶分隔线（高 10px，无可见文字）：可作为实例置顶落点。 */
function FreeFolderPinHead({
  folder,
  canAccept,
  dropActive,
  onDropActiveChange,
  onDrop,
}: {
  folder: SidebarFreeFolderNode
  canAccept: boolean
  dropActive: boolean
  onDropActiveChange: (active: boolean) => void
  onDrop: (event: ReactDragEvent<HTMLDivElement>) => void
}) {
  const { t } = useTranslation()
  return (
    <div
      data-slot="sidebar-free-folder-pin-head"
      data-testid={`free-folder-pin-head-${folder.id}`}
      data-drop-target={dropActive || undefined}
      aria-label={t('sidebarResource.folderPinnedZone')}
      title={t('sidebarResource.folderPinnedZone')}
      onDragOver={(event) => {
        if (!canAccept) return
        const types = event.dataTransfer.types
        if (!types.includes(FREE_LAYOUT_MIME) && !types.includes(SERVER_DRAG_MIME)) return
        event.preventDefault()
        event.stopPropagation()
        event.dataTransfer.dropEffect = 'move'
        onDropActiveChange(true)
      }}
      onDragLeave={(event) => {
        if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
        onDropActiveChange(false)
      }}
      onDrop={(event) => {
        if (!canAccept) return
        event.preventDefault()
        event.stopPropagation()
        onDropActiveChange(false)
        onDrop(event)
      }}
      className={cn(
        'ml-[14px] flex h-[10px] items-center rounded-[var(--radius)] transition-colors',
        dropActive && 'bg-primary/5',
      )}
      style={{ paddingRight: '6px' }}
    >
      <span
        data-slot="folder-pin-divider"
        className={cn('block h-px w-full rounded', dropActive ? 'bg-primary' : 'bg-border')}
      />
    </div>
  )
}

/** 单层分段的折叠按钮，始终显示分段总数。 */
function SectionHeader({
  label,
  count,
  collapsed,
  onToggle,
}: {
  label: string
  count: number
  collapsed: boolean
  onToggle: () => void
}) {
  const { t } = useTranslation()
  return (
    <button
      type="button"
      data-slot="sidebar-resource-group-head"
      aria-expanded={!collapsed}
      aria-label={`${label} · ${t('instanceGroups.toggle')}`}
      onClick={onToggle}
      className="group/section flex h-8 w-full items-center gap-1 rounded-[var(--radius)] px-[4px] text-left text-[11px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
    >
      <FolderChevron collapsed={collapsed} />
      <span className="min-w-0 flex-1 truncate">{label}</span>
      <span className="shrink-0 font-mono text-[10px] text-muted-foreground/60">{count}</span>
    </button>
  )
}

/** 
 * 全局置顶区（用户要求：不再是一种「分组方式」，而是列表上方独立的一块）。
 *
 * 交互：
 * - **拖任意服务器行到这里即置顶**（`dragover` 高亮、`drop` 幂等收藏）；
 * - 区内每行有「取消置顶」按钮；点击行照常进入实例；
 * - 行本身可拖出（带 `PIN_SCOPE_DRAG_MIME=global`），拖到分组/文件夹置顶区/列表空白分别执行对应语义；
 * - 一行都没有时只在拖动实例期间渲染占位落点——空的置顶区会白占高度并画分隔线。
 *
 * 【为什么不虚拟化】收藏数量由人手攒（上限 `FAVORITES_LIMIT=32`），列表短；
 * 更关键的是它本身就是**拖放落点**，而护栏要求「依赖元素持续存在的交互不得进滚动回收集合」。
 */
function PinnedZone({
  rows,
  active,
  draggingId,
  nodeLabelOf,
  metrics,
  menu,
  onOpen,
  onUnpin,
  onDropRow,
  onDragStateChange,
  onDropActiveChange,
  mergeDropKey,
  onMergeDropEnter,
  onMergeDropLeave,
  onMergeDrop,
  activeInstanceId = null,
}: {
  rows: PanelRow[]
  /** 当前是否有一个可放置的拖拽经过（控制高亮）。 */
  active: boolean
  draggingId: number | null
  nodeLabelOf: Map<number, string>
  metrics: Map<string, InstanceMetricSnapshot>
  menu: RowMenuProps
  onOpen: (inst: StorableInstance) => void
  onUnpin: (id: number) => void
  onDropRow: (id: number, scope: PinDragScope | null) => void
  onDragStateChange: (id: number | null) => void
  onDropActiveChange: (active: boolean) => void
  /** 置顶行合并落点高亮键。 */
  mergeDropKey: string | null
  onMergeDropEnter: (key: string) => void
  onMergeDropLeave: (key: string) => void
  onMergeDrop: (sourceId: number, targetId: number) => void
  /** 当前路由选中的实例 id。 */
  activeInstanceId?: number | null
}) {
  /* 
    【为什么拖拽在途时也要渲染】没有收藏时本区整块不存在，于是没有任何元素能接收 `dragover`
    ——用户第一次想把服务器拖上来时**根本拖不进去**（实测：行已可拖，落点却不存在）。
    拖动进行中（`draggingId !== null`）先占位成虚线落点，拖完若仍未收藏就自动消失。
  */
  if (rows.length === 0 && draggingId === null) return null
  const placeholder = rows.length === 0

  return (
    <>
      <div
        data-slot="sidebar-pinned-zone"
        data-testid="sidebar-pinned-zone"
        data-active={active || undefined}
        onDragOver={(event) => {
          // 只有本应用的行可以放（外部文件/文本一律忽略）。
          if (!event.dataTransfer.types.includes(SERVER_DRAG_MIME)) return
          if (!menu.actions.canWrite) return
          // 必须 preventDefault 才会触发 drop，且要标记为 copy 而非 move。
          event.preventDefault()
          event.dataTransfer.dropEffect = 'copy'
          onDropActiveChange(true)
        }}
        onDragLeave={(event) => {
          // 子元素间移动也会触发 dragleave：只有真正离开整个区才取消高亮。
          if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
          onDropActiveChange(false)
        }}
        onDrop={(event) => {
          if (!event.dataTransfer.types.includes(SERVER_DRAG_MIME)) return
          event.preventDefault()
          onDropActiveChange(false)
          if (!menu.actions.canWrite) return
          const id = readServerDragId(event.dataTransfer)
          const scope = readPinDragScope(event.dataTransfer)
          if (id > 0) {
            onDropRow(id, scope)
            // 拖进置顶区即已收藏：行本身还在下方列表里（置顶区是镜像），所以不清空拖拽态。
            onDragStateChange(null)
          }
        }}
        className={cn(
          'mx-[9px] mb-[4px] shrink-0 rounded-md transition-colors',
          active ? 'bg-primary/10 ring-1 ring-primary/40 ring-inset' : 'bg-muted/30',
          // 空置顶区覆盖工具栏。开始拖动时插入占位行会把指针下的首行推走，误触置顶。
          placeholder
            ? 'absolute inset-x-0 top-1.5 z-20 flex h-9 items-center justify-center border border-dashed border-primary/60 bg-card shadow-sm'
            : 'max-h-[36%] overflow-y-auto overscroll-contain',
        )}
      >
        {placeholder ? (
          <Pin className="size-3.5 text-primary/50" aria-hidden="true" />
        ) : (
          rows.map((row) => {
            const id = rowId(row)
            const rowMergeKey = `pin:${id}`
            const rowMergeActive = mergeDropKey === rowMergeKey
            return (
              <ServerRow
                key={`pin:${id}`}
                row={row}
                nodeLabel={nodeLabelOf.get(rowNodeId(row)) ?? `#${rowNodeId(row)}`}
                pinned
                pinScope="global"
                metrics={metrics}
                menu={menu}
                onOpen={() => onOpen(toStorable(row))}
                onTogglePin={() => onUnpin(id)}
                draggable
                draggingId={draggingId}
                onDragStateChange={onDragStateChange}
                selected={activeInstanceId != null && id === activeInstanceId}
                mergeDropActive={rowMergeActive}
                onMergeDropEnter={() => onMergeDropEnter(rowMergeKey)}
                onMergeDropLeave={() => onMergeDropLeave(rowMergeKey)}
                onMergeDrop={(sourceId) => onMergeDrop(sourceId, id)}
              />
            )
          })
    )}
      </div>
      <div data-testid="sidebar-pinned-divider" className={cn('mx-[9px] my-[6px] h-px bg-border', placeholder && 'hidden')} />
    </>
  )
}

/** 自由模式下由面板接管的实例行拖放/高亮能力（缺省走其它模式的既有拖拽逻辑）。 */
interface ServerRowFreeProps {
  dataSlot?: string
  testId?: string
  /** 当前落点位置（before/after 显示 2px 插入线，center 显示高亮环）。 */
  dropPosition?: FreeDropPosition | null
  dragging?: boolean
  onDragStart?: (event: ReactDragEvent<HTMLDivElement>) => void
  onDragEnd?: () => void
  onDragOver?: (event: ReactDragEvent<HTMLDivElement>) => void
  onDragLeave?: (event: ReactDragEvent<HTMLDivElement>) => void
  onDrop?: (event: ReactDragEvent<HTMLDivElement>) => void
}

/** 服务器行：名称和人数、状态和标签、运行指标或状态原因；悬停出置顶按钮与缩略信息卡。 */
function ServerRowImpl({
  row,
  nodeLabel,
  pinned,
  folderPinned = false,
  pinScope,
  metrics,
  indent = 0,
  showPort = false,
  currentGroupId,
  freeFolderId,
  menu,
  onOpen,
  onTogglePin,
  onToggleFolderPin,
  draggable = false,
  draggingId,
  onDragStateChange,
  mergeDropActive = false,
  onMergeDropEnter,
  onMergeDropLeave,
  onMergeDrop,
  selected = false,
  freeMode,
}: {
  row: PanelRow
  nodeLabel: string
  pinned: boolean
  /** 是否已置顶在其所在文件夹（仅文件树内的实例行有意义）。 */
  folderPinned?: boolean
  /** 该行位于置顶区（视觉区分 + 拖拽来源标记）：folder=文件夹内置顶，global=顶部全局置顶。 */
  pinScope?: 'folder' | 'global'
  /** 行内三行信息用的指标快照（uuid → 快照）。 */
  metrics: Map<string, InstanceMetricSnapshot>
  /** 文件树层级缩进（单位：层）。非树维度为 0。 */
  indent?: number
  showPort?: boolean
  /** 当前所在分组 id（仅「按分组」树内的实例行有；用于「从当前分组移除」与文件夹置顶）。 */
  currentGroupId?: number
  /** 自由模式下所属文件夹 id（用于文件夹置顶菜单）。 */
  freeFolderId?: string
  /** 右键菜单/更多菜单的共享动作上下文。 */
  menu: RowMenuProps
  onOpen: () => void
  onTogglePin: () => void
  /** 文件树内的文件夹置顶切换（不在树内时缺省）。 */
  onToggleFolderPin?: () => void
  /** 允许把这一行拖到置顶区/分组（原生 HTML5 拖拽，`dataTransfer` 带实例 id）。 */
  draggable?: boolean
  /** 当前正在拖拽的实例 id（视觉弱化）。 */
  draggingId?: number | null
  /** 拖拽开始/结束上报（供置顶区高亮，也供外部判断当前拖的是哪台）。 */
  onDragStateChange?: (id: number | null) => void
  /** 非自由模式：实例拖到本行聚合建自由文件夹的落点高亮。 */
  mergeDropActive?: boolean
  onMergeDropEnter?: () => void
  onMergeDropLeave?: () => void
  onMergeDrop?: (sourceId: number) => void
  /** 当前路由选中的实例（高亮显示）。 */
  selected?: boolean
  /** 自由模式下的自定义拖放与落点视觉（由面板接管）。 */
  freeMode?: ServerRowFreeProps
}) {
  const { t } = useTranslation()
  const name = rowName(row)
  const status = sidebarInstanceStatus(row)
  const inst = row.kind === 'instance' ? row.inst : undefined
  const claimsUserId = useAuthStore((state) => state.claimsUserId)
  const lastTab = inst ? readLastTabForInstance(claimsUserId, inst.id) : null
  const snapshot = inst && status.live ? metrics.get(inst.uuid) : undefined
  const cpuText = formatCpuPct(snapshot?.cpuPct ?? null) || '--'
  const memText = formatMemGb(snapshot?.memUsedBytes ?? null) || '--'
  const tpsText = formatTps(snapshot?.tps ?? null) || '--'
  const hasMetricData = Boolean(
    snapshot && (snapshot.cpuPct != null || snapshot.memUsedBytes != null || snapshot.tps != null),
  )
  const { environment, environmentLabel, tags: freeTags } = displayTagsOf(inst, t)
  const briefTags = freeTags.slice(0, environmentLabel ? 1 : 2).join(' · ')
  const reason = status.detail
  const hasReason = status.live && Boolean(reason)
  const lastKnown = status.previousKey && t('sidebarResource.savedStatus', { status: t(status.previousKey) })
  const drift = inst && runtimeDriftOf(inst)
  const endpoint = inst && inst.serverPort > 0 ? nodeLabel + ':' + inst.serverPort : nodeLabel
  const detail = [lastKnown, drift && 'PID ' + drift.pid, reason].filter(Boolean).join(' · ') || endpoint
  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          data-slot={
            freeMode?.dataSlot ??
            (pinScope === 'folder'
              ? 'sidebar-folder-pin-row'
              : pinScope === 'global'
                ? 'sidebar-pinned-row'
                : 'sidebar-resource-row')
          }
          data-testid={
            freeMode?.testId ??
            (pinScope === 'folder'
              ? 'sidebar-folder-pin-row'
              : pinScope === 'global'
                ? 'sidebar-pinned-row'
                : 'sidebar-resource-row')
          }
          data-pin-scope={pinScope}
          data-selected={selected ? 'true' : undefined}
          data-drop-pos={freeMode?.dropPosition ?? undefined}
          data-drop-target={
            freeMode?.dropPosition === 'center' ||
            freeMode?.dropPosition === 'inside' ||
            mergeDropActive
              ? 'true'
              : undefined
          }
          /*
            `draggable` 落在外层行盒而不是按钮上：按钮内部已 `onClick` 打开实例，
            再让按钮自身可拖会在「按下即拖」时吞掉点击。行盒可拖、按钮照常可点。
          */
          draggable={freeMode ? true : draggable || undefined}
          onDragStart={
            freeMode?.onDragStart
              ? freeMode.onDragStart
              : draggable
                ? (event) => {
                    const id = rowId(row)
                    // 只带 id：跨区域拖拽不需要序列化整台实例，且避免把敏感字段写进 dataTransfer。
                    event.dataTransfer.setData(SERVER_DRAG_MIME, String(id))
                    if (pinScope === 'folder' && currentGroupId != null) {
                      event.dataTransfer.setData(PIN_SCOPE_DRAG_MIME, `folder:${currentGroupId}`)
                    } else if (pinScope === 'global') {
                      event.dataTransfer.setData(PIN_SCOPE_DRAG_MIME, 'global')
                    }
                    // 入组、置顶和排序分别使用 copy 或 move，源必须允许这两种落点。
                    event.dataTransfer.effectAllowed = 'copyMove'
                    onDragStateChange?.(id)
                  }
                : undefined
          }
          onDragEnd={
            freeMode?.onDragEnd
              ? freeMode.onDragEnd
              : draggable
                ? () => onDragStateChange?.(null)
                : undefined
          }
          onDragOver={(event) => {
            if (freeMode) {
              freeMode.onDragOver?.(event)
              return
            }
            if (!draggable) return
            if (!event.dataTransfer.types.includes(SERVER_DRAG_MIME)) return
            const id = rowId(row)
            if (draggingId != null && draggingId === id) {
              event.stopPropagation()
              return
            }
            event.preventDefault()
            event.stopPropagation()
            event.dataTransfer.dropEffect = 'move'
            onMergeDropEnter?.()
          }}
          onDragLeave={
            freeMode?.onDragLeave
              ? freeMode.onDragLeave
              : (event) => {
                  if (!draggable) return
                  if (event.currentTarget.contains(event.relatedTarget as Node | null)) return
                  onMergeDropLeave?.()
                }
          }
          onDrop={(event) => {
            if (freeMode) {
              freeMode.onDrop?.(event)
              return
            }
            if (!draggable) return
            if (!event.dataTransfer.types.includes(SERVER_DRAG_MIME)) return
            event.preventDefault()
            event.stopPropagation()
            onMergeDropLeave?.()
            const sourceId = readServerDragId(event.dataTransfer)
            const id = rowId(row)
            if (sourceId > 0 && sourceId !== id) onMergeDrop?.(sourceId)
          }}
          className={cn(
            'group/row relative flex h-[56px] items-center gap-1 rounded-[var(--radius)] pr-[3px] transition-colors',
            indent > 0 && 'before:absolute before:inset-y-0 before:left-[11px] before:border-l before:border-border/80 @max-[225px]/resources:before:left-[6px]',
            pinScope === 'folder' && 'bg-primary/5',
            selected
              ? 'bg-primary/10 ring-1 ring-primary/40 ring-inset hover:bg-primary/15'
              : 'hover:bg-muted',
            freeMode?.dropPosition === 'center' && 'bg-primary/10 ring-1 ring-primary/40 ring-inset',
            mergeDropActive && 'bg-primary/10 ring-1 ring-primary/40 ring-inset',
            (freeMode?.dragging || (draggingId != null && draggingId === rowId(row))) && 'opacity-50',
          )}
        >
          {selected && (
            <span
              data-slot="sidebar-row-selected-bar"
              aria-hidden="true"
              className="pointer-events-none absolute inset-y-[6px] left-0 w-[2px] rounded-r bg-primary"
            />
          )}
          {freeMode?.dropPosition === 'before' && (
            <span
              data-testid="free-drop-indicator-before"
              className="pointer-events-none absolute inset-x-0 top-0 z-10 h-[2px] rounded bg-primary"
            />
          )}
          {freeMode?.dropPosition === 'after' && (
            <span
              data-testid="free-drop-indicator-after"
              className="pointer-events-none absolute inset-x-0 bottom-0 z-10 h-[2px] rounded bg-primary"
            />
          )}
          <HoverCard openDelay={300} closeDelay={80}>
            <HoverCardTrigger asChild>
              {/* 整行可点（三行信息），视觉全由 className 决定；悬停预览卡的触发器也复用本按钮 */}
              <Button
                type="button"
                variant="invisible"
                size="auto"
                onClick={onOpen}
                title={[name, status.historical && t('sidebarResource.lastRecord'), t(status.labelKey), lastKnown, reason, endpoint].filter(Boolean).join(' · ')}
                className={cn(
                  'flex h-full min-w-0 flex-1 items-center gap-[6px] rounded-[var(--radius)] px-[6px] py-[2px] text-left',
                  indent > 0 && 'pl-5 @max-[225px]/resources:pl-3.5',
                )}
              >
                {/* 状态独占第二行开头，服务器名称和状态都不与工具按钮争抢同一段宽度。 */}
                <span className="flex min-w-0 flex-1 flex-col justify-center gap-[1px]">
                  <span className="flex min-w-0 items-center gap-1">
                    {pinScope === 'folder' && (
                      <Pin
                        data-testid="sidebar-folder-pin-mark"
                        className="size-2.5 shrink-0 fill-current text-primary"
                      />
                    )}
                    <span
                      data-slot="sidebar-row-name"
                      className="min-w-0 flex-1 truncate text-[12px] font-[570] leading-[14px] text-foreground/90"
                    >
                      {name}
                    </span>
                    {lastTab && (
                      <span
                        data-testid="sidebar-last-tab"
                        title={`上次打开：${t(TAB_LABEL_KEY[lastTab])}`}
                        className="max-w-[48px] shrink-0 truncate rounded border @max-[245px]/resources:hidden border-border/60 bg-muted/40 px-1 text-[9px] leading-[14px] text-muted-foreground/80"
                      >
                        {t(TAB_LABEL_KEY[lastTab])}
                      </span>
                    )}
                    <span
                      data-slot="sidebar-row-players"
                      className="shrink-0 font-mono text-[10px] tabular-nums leading-[14px] text-muted-foreground/60"
                    >
                      {status.live ? rowPlayerText(snapshot) : ''}
                    </span>
                  </span>
                  <span
                    data-slot="sidebar-row-info"
                    className="flex h-4 min-w-0 items-center gap-1 overflow-hidden @max-[225px]/resources:gap-0.5"
                  >
                    <SidebarInstanceStatus status={status} />
                    {showPort && inst && inst.serverPort > 0 && (
                      <span className="shrink-0 font-mono text-[10px] text-primary">:{inst.serverPort}</span>
                    )}
                    {!inst && <span className="truncate text-[10px] text-muted-foreground">{t('sidebarResource.lastRecord')}</span>}
                    {inst && (
                      <span className="shrink-0 rounded-[var(--radius-tiny)] border border-border/70 bg-muted/60 px-[3px] text-[9px] leading-[11px] text-muted-foreground @max-[225px]/resources:hidden">
                        {t(INSTANCE_KIND_LABEL_KEY[instanceKindOf(inst)])}
                      </span>
                    )}
                    {hasReason && inst && (
                      <>
                        <span className="shrink-0 text-[10px] leading-[12px] text-muted-foreground/40">·</span>
                        <span className="min-w-0 truncate text-[10px] leading-[12px] text-muted-foreground/60">
                          {reason}
                        </span>
                      </>
                    )}
                    {(environmentLabel || briefTags) && (
                      <>
                        {hasReason && (
                          <span className="shrink-0 text-[10px] leading-[12px] text-muted-foreground/40">·</span>
                        )}
                        <span
                          className="flex min-w-0 items-center gap-1 truncate text-[10px] leading-[12px] text-muted-foreground/50"
                          title={environment ? `${t('sidebarResource.environment')}: ${environment}` : undefined}
                        >
                          {environmentLabel && (
                            <span
                              data-testid="sidebar-row-environment"
                              title={environment ? `${t('sidebarResource.environment')}: ${environment}` : undefined}
                              className="shrink-0 rounded-[var(--radius-tiny)] border border-primary/20 bg-primary/5 px-[3px] text-[9px] leading-[11px] text-primary/80"
                            >
                              {environmentLabel}
                            </span>
                          )}
                          {environmentLabel && briefTags && (
                            <span className="shrink-0 text-[10px] leading-[12px] text-muted-foreground/40">·</span>
                          )}
                          {briefTags && (
                            <span
                              data-testid="sidebar-row-tags"
                              className="min-w-0 truncate"
                            >
                              {briefTags}
                            </span>
                          )}
                        </span>
                      </>
                    )}
                  </span>
                  <span
                    data-slot="sidebar-row-metrics"
                    data-testid="sidebar-row-metrics"
                    title={status.live ? (hasMetricData ? undefined : t('sidebarResource.peekNoMetrics')) : detail}
                    className={cn(
                      'block h-[13px] truncate text-[10px] leading-[13px] tabular-nums text-muted-foreground',
                      !status.live && reason && status.tone === 'danger' && 'text-danger-ink',
                    )}
                  >
                    {status.live
                      ? hasMetricData
                        ? `CPU ${cpuText} · ${t('sidebarResource.peekMem')} ${memText} · TPS ${tpsText}`
                        : <span title={t('sidebarResource.peekNoMetrics')}>{t('sidebarResource.noRealtimeMetrics')}</span>
                      : detail}
                  </span>
                </span>
              </Button>
            </HoverCardTrigger>
            {draggingId == null && <HoverCardContent className="hidden sm:block">
              <ServerPeekCard row={row} nodeLabel={nodeLabel} metrics={metrics} />
            </HoverCardContent>}
          </HoverCard>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="invisible"
                size="auto"
                aria-label={`${t('sidebarResource.moreActions')}：${name}`}
                title={t('sidebarResource.moreActions')}
                data-testid={pinScope === 'global' ? 'sidebar-pinned-more' : 'sidebar-resource-more'}
                className="flex size-[20px] shrink-0 items-center justify-center rounded-[var(--radius-mini)] text-muted-foreground/60 opacity-0 transition-opacity hover:bg-muted-foreground/10 hover:text-foreground group-hover/row:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
              >
                <Ellipsis className="size-3.5" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-48">
              <InstanceRowMenuItems
                menu="dropdown"
                row={row}
                pinned={pinned}
                folderPinned={folderPinned}
                currentGroupId={currentGroupId}
                freeFolderId={freeFolderId}
                rowMenu={menu}
                onOpen={onOpen}
                onTogglePin={onTogglePin}
                onToggleFolderPin={onToggleFolderPin}
              />
            </DropdownMenuContent>
          </DropdownMenu>
          <Button
            type="button"
            variant="invisible"
            size="auto"
            onClick={onTogglePin}
            aria-label={`${t(pinned ? 'sidebarResource.unpin' : 'sidebarResource.pin')}：${name}`}
            title={t(pinned ? 'sidebarResource.unpin' : 'sidebarResource.pin')}
            data-testid="sidebar-resource-pin"
            className={cn(
              'flex size-[20px] shrink-0 items-center justify-center rounded-[var(--radius-mini)] text-muted-foreground/50 opacity-0 transition-opacity hover:bg-muted-foreground/10 hover:text-foreground group-hover/row:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100',
              pinned ? 'opacity-100 text-primary' : '@max-[225px]/resources:hidden',
            )}
          >
            <Pin className={cn('size-3.5', pinned && 'fill-current')} />
          </Button>
        </div>
      </ContextMenuTrigger>
      <ContextMenuContent className="w-48">
        <InstanceRowMenuItems
          menu="context"
          row={row}
          pinned={pinned}
          folderPinned={folderPinned}
          currentGroupId={currentGroupId}
          freeFolderId={freeFolderId}
          rowMenu={menu}
          onOpen={onOpen}
          onTogglePin={onTogglePin}
          onToggleFolderPin={onToggleFolderPin}
        />
      </ContextMenuContent>
    </ContextMenu>
  )
}

/** 
 * 侧边栏行记忆化。
 *
 * 【为什么】排序点击走 `navigate()` 改 URL，路由上下文变化会让整棵树（含侧边栏）重渲染；
 * 此前每次重渲染都重建全部行：实测一次排序里 `ServerRow` 渲染 189 次（27 行 × 7 次），
 * 叠加每行一个 Radix `HoverCard`（Popper 上下文）后单次交互出现 1~2s 的主线程阻塞。
 * 比较策略同 `InstanceRowView`：数据参与比较，每帧新建的闭包与 Map 按内容判断。
 */
const ServerRow = memo(ServerRowImpl, (a, b) => {
  if (a.row !== b.row || a.showPort !== b.showPort) return false
  if (a.nodeLabel !== b.nodeLabel) return false
  if (a.pinned !== b.pinned) return false
  if (a.folderPinned !== b.folderPinned) return false
  if (a.pinScope !== b.pinScope) return false
  if (a.indent !== b.indent) return false
  if (a.draggable !== b.draggable) return false
  if (a.draggingId !== b.draggingId) return false
  if (a.currentGroupId !== b.currentGroupId) return false
  if (a.freeFolderId !== b.freeFolderId) return false
  if (a.freeMode !== b.freeMode) return false
  if (a.mergeDropActive !== b.mergeDropActive) return false
  if (a.selected !== b.selected) return false
  if (a.menu !== b.menu) return false
  // metrics 是整表共享的 Map，引用每次轮询都会变；行只关心自己那条快照。
  if (a.metrics !== b.metrics) {
    // Map 的键是实例 uuid（不是数值 id），行只关心自己那条快照。
    const uuid = a.row.kind === 'instance' ? a.row.inst.uuid : a.row.snap.uuid
    if (a.metrics.get(uuid) !== b.metrics.get(uuid)) return false
  }
  return true
})

/** 
 * 悬停预览卡：**侧栏行上不再显示的细节全在这里**——实时指标（CPU / 内存 / 玩家 / TPS / 心跳）
 * + 归属信息（节点:端口 / 类型·角色 / 标签 / 创建时间）+ 进入提示。
 *
 * 【为什么把指标挪到这里】用户要求行尾只保留名称 + 备注 + 在线玩家：侧栏一行约 230px，
 * 四段数字并排会把名称挤成省略号。移到悬停卡后信息不丢、扫描密度也回来，且悬停是**主动**行为，
 * 不会干扰扫读。
 *
 * 缺测一律显示 `--`：这里是宽卡片而非超窄行尾，占位符反而提供列对齐价值。
 */
function ServerPeekCard({
  row,
  nodeLabel,
  metrics,
}: {
  row: PanelRow
  nodeLabel: string
  metrics: Map<string, InstanceMetricSnapshot>
}) {
  const { t } = useTranslation()
  const name = rowName(row)
  const status = sidebarInstanceStatus(row)
  const inst = row.kind === 'instance' ? row.inst : undefined
  const snapshot = inst && status.live ? metrics.get(inst.uuid) : undefined
  const { environment, environmentLabel, tags: freeTags } = displayTagsOf(inst, t)
  const tags = (environmentLabel ? [environmentLabel, ...freeTags] : freeTags).slice(0, 4)

  const beats = snapshot?.heartbeat ?? []
  const beatActive = beats.filter((b) => b === true).length
  const beatDown = beats.filter((b) => b === false).length
  const beatLabel = t('instances.metrics.heartbeatLabel', {
    active: beatActive,
    down: beatDown,
    unknown: beats.length - beatActive - beatDown,
  })

  const dash = <span className="text-muted-foreground/60">--</span>

  return (
    <div data-testid="sidebar-resource-peek" className="space-y-1.5">
      <div className="flex items-center gap-2">
        <span className="min-w-0 flex-1 truncate text-sm font-medium">{name}</span>
        <SidebarInstanceStatus status={status} />
      </div>

      {(status.historical || status.previousKey) && (
        <p className="text-xs text-muted-foreground">
          {t('sidebarResource.savedStatus', { status: t(status.previousKey ?? status.labelKey) })}
        </p>
      )}
      {status.detail && (
        <p className="max-h-20 overflow-auto text-xs wrap-anywhere text-muted-foreground">
          {status.detail}
        </p>
      )}
      {/* 运行指标：2×2 网格，`tabular-nums` 防数值跳动。 */}
      {snapshot ? (
        <div data-slot="sidebar-peek-metrics" className="grid grid-cols-2 gap-x-3 gap-y-1 text-[11px]">
          <span className="flex items-baseline justify-between gap-2">
            <span className="text-muted-foreground/70">{t('sidebarResource.peekCpu')}</span>
            <span className="font-mono tabular-nums">
              {snapshot.cpuPct === null ? dash : formatCpuPct(snapshot.cpuPct)}
            </span>
          </span>
          <span className="flex items-baseline justify-between gap-2">
            <span className="text-muted-foreground/70">{t('sidebarResource.peekMem')}</span>
            <span className="font-mono tabular-nums">
              {snapshot.memUsedBytes === null ? dash : formatMemGb(snapshot.memUsedBytes)}
            </span>
          </span>
          <span className="flex items-baseline justify-between gap-2">
            <span className="text-muted-foreground/70">{t('sidebarResource.peekPlayers')}</span>
            {/*
              【必须取整】`players` 是序列末点的 avg（时序库里的浮点均值），直接输出会打印出
              `18.208000000000002` 这种双精度尾巴——「在线人数」在语义上只能是整数。
              与行尾 `rowPlayerText` 的口径保持一致（同一份数据，两处显示不该不同）。
            */}
            <span className="font-mono tabular-nums">
              {snapshot.players === null ? dash : formatPlayers(snapshot.players)}
            </span>
          </span>
          <span className="flex items-baseline justify-between gap-2">
            <span className="text-muted-foreground/70">{t('sidebarResource.peekTps')}</span>
            {/*
              TPS 保留一位小数，但 `toFixed(1)` 在部分取值上仍会露出浮点尾巴
              （例如 19.850000000000001 → "19.9" 是对的，但 18.208 → "18.2" 依赖舍入）。
              这里先按 1 位量化再输出字符串，避免出现 `18.200000000000003` 这类结果。
            */}
            <span className="font-mono tabular-nums">
              {snapshot.tps === null ? dash : formatTps(snapshot.tps)}
            </span>
          </span>
        </div>
      ) : status.live && (
        <div className="text-[11px] text-muted-foreground/70">{t('sidebarResource.peekNoMetrics')}</div>
      )}

      {/* 活动心跳：末段采样逐格（绿=活跃 / 红=停摆 / 灰=缺测），聚合文案供读屏与悬停。 */}
      {beats.length > 0 && (
        <div className="flex items-center gap-2 text-[11px]">
          <span className="shrink-0 text-muted-foreground/70">{t('sidebarResource.peekHeartbeat')}</span>
          <span
            role="img"
            aria-label={beatLabel}
            title={beatLabel}
            data-testid="sidebar-peek-heartbeat"
            className="flex h-3 flex-1 items-stretch gap-px"
          >
            {beats.map((b, i) => (
              <span
                key={i}
                className={cn(
                  'flex-1 rounded-[var(--radius-micro)]',
                  b === true ? 'bg-status-success' : b === false ? 'bg-status-danger' : 'bg-muted-foreground/25',
                )}
              />
            ))}
          </span>
        </div>
      )}

      <div className="text-[11px] text-muted-foreground">
        {t('instances.nodePort')}：{nodeLabel}
        {inst && inst.serverPort > 0 && <span className="font-mono">:{inst.serverPort}</span>}
      </div>
      {inst && (
        <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
          <span>{t('instances.type')}：{inst.type}</span>
          <RoleBadge role={inst.role} compact />
        </div>
      )}
      {tags.length > 0 && (
        <div className="flex flex-wrap items-center gap-1">
          {tags.map((tag, index) => (
            <Badge
              key={tag}
              variant="secondary"
              className="font-normal"
              title={index === 0 && environment ? `${t('sidebarResource.environment')}: ${environment}` : undefined}
            >
              {tag}
            </Badge>
          ))}
        </div>
      )}
      {inst && (
        <div className="text-[11px] text-muted-foreground">
          {t('sidebarResource.peekCreated')}：{new Date(inst.createdAt).toLocaleDateString()}
        </div>
      )}
      <div className="pt-0.5 text-[11px] text-primary">{t('sidebarResource.peekOpen')}</div>
    </div>
  )
}
