// 列表行展示层已回迁应用侧（迁包已撤销）：平铺表与分组树表共用的行渲染件在包内；
// 本层保留取数（分页搜索 / 聚合 / 节点 / 群组 / 分组树）、URL 状态、批量选择与各弹窗目标的装配。
import { lazy, startTransition, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { usePageContext } from '@/lib/assistant/page-context'
import { useTranslation } from 'react-i18next'
import { Activity, ListOrdered, RefreshCw, Zap, Globe, Plus, FolderTree, HardDriveDownload, Search, SlidersHorizontal, Settings2, Bookmark, Trash2, ServerCog, CircleCheck, CircleSlash, TriangleAlert, ChevronDown, ArrowDownWideNarrow, ArrowUpNarrowWide, X } from 'lucide-react'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import { useSearchInstances, useInstanceAggregate, useInstanceFilterOptions, useStartInstance, useStopInstance, useRestartInstance, useInstanceLifecyclePendingMap, useDeleteInstance, useKillInstance, useAdoptInstanceRuntime, useRebuildInstance, isRebuildingInstance, isProvisioningInstance, type InstanceInfo } from '@/api/instances'
import type { InstanceListParams, InstanceSearchParams } from '@/api/instances'
import { useNodes } from '@/api/nodes'
import { useNetworks } from '@/api/networks'
import { useTopology } from '@/api/topology'
import { useInstanceGroups } from '@/api/instanceGroups'
import { useRegistrations } from '@/api/registrations'
import { useConsoleStore } from '@/stores/console'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { ListActionBar } from '@/components/views/common/ListActionBar'
import InstanceBatchBar from '@/components/instances/InstanceBatchBar'
import { useListSearch } from '@/lib/hooks/use-list-search'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { useDebounced } from '@/lib/hooks/use-debounced'
import { resolveCapabilities } from '@/lib/instances/capabilities'
import { InstanceWorktableCard } from '@/components/console/InstanceWorktableCard'
import { InstanceGroupTree, INSTANCE_DND_MIME } from '@/components/console/InstanceGroupTree'
import { useInstancePageWindow } from '@/lib/instances/use-instance-page-window'
import { useInstanceSelection } from '@/lib/instances/use-instance-selection'
import { useNarrowWorkspace } from '@/lib/hooks/use-narrow-workspace'
import { useShallow } from 'zustand/react/shallow'
import { instanceActionAccess } from '@/lib/instances/instance-action-access'
import { usePermissionsStore } from '@/stores/permissions'
import { cn } from '@jianmanager/ui'
import { buildGroupTreeSource, buildKeyMap, collectInstanceFilterOptions, groupInstances, groupInstancesByGroupTree, parseTags, GROUP_DIMENSIONS } from '@/lib/instances/instance-grouping'
import type { GroupDimension } from '@/lib/instances/instance-grouping'
import { runtimeDriftOf } from '@/lib/runtime-assets/runtime-drift'
import { summarizeInstances, summaryFilterStatus } from '@/lib/instances/instance-summary'
import type { SummaryFilterKey } from '@/lib/instances/instance-summary'
import {
  INSTANCE_OPTIONAL_COLUMNS,
  readStoredColumns,
  readStoredViews,
  writeStoredColumns,
  writeStoredViews,
  type InstanceOptionalColumn,
  type SavedInstanceView,
} from '@/lib/instances/instance-view-prefs'
import { DataPanelSkeleton, PageHeader, PageHelp, PageShell } from '@jianmanager/ui/components/layout'
import { Skeleton } from '@jianmanager/ui/components/skeleton'
import { ViewToggle } from '@jianmanager/ui/components/view-toggle'
import type { ViewMode } from '@jianmanager/ui/components/view-toggle'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Button } from '@jianmanager/ui/components/button'
import { TableCell, TableRow } from '@jianmanager/ui/components/table'
import { Input } from '@jianmanager/ui/components/input'
import { SCROLL_KEY_PREFIX, buildInstanceTreeRows } from '@/components/views/instances/VirtualizedInstanceTables'
import { FilterSelect, InstanceRowMenu, InstanceTableHeader } from '@/components/views/instances/InstanceTableParts'
import { useInstanceWindowMetrics } from '@/components/views/instances/useInstanceWindowMetrics'
import { useBusinessStatusBatch, type BusinessStatus } from '@/api/businessStatus'
import type { InstanceSortKey, InstanceSortOrder } from '@/components/views/instances/InstanceTableParts'
import { InstanceRowView } from '@/components/views/instances/InstanceRowView'
import { ProxyRowConfiguration } from '@/components/console/ProxyRowConfiguration'
import { BackendsInline, VirtualizedGroupedCardView } from '@/components/views/instances/InstanceCardViews'
import { PaginatedInstanceTable } from '@/components/views/instances/PaginatedInstanceTable'
import { InstancePaginationBar } from '@/components/views/instances/InstancePaginationBar'
import { InstanceHealthHoverLayer } from '@/components/views/instances/InstanceRowSpark'
import { InstanceRuntimeOverview } from '@/components/views/instances/InstanceRuntimeOverview'
import { InstanceOperationConfirm, type InstanceOperation } from '@/components/views/instances/InstanceOperationConfirm'
import { InstanceContextMenu } from '@/components/views/instances/InstanceContextMenu'
import { buildContextMenuActions } from '@/components/views/instances/instanceContextMenuActions'
import {
  computeVisibleColumns,
  DEFAULT_COLUMN_ORDER,
  clampColumnWidth,
  moveColumn,
  readStoredColumnOrder,
  readStoredColumnWidths,
  writeStoredColumnOrder,
  writeStoredColumnWidths,
  type InstanceColumnKey,
  type InstanceColumnWidths,
} from '@/lib/instances/instance-view-prefs'
import { InstanceGroupHeaderContent } from '@/components/views/instances/VirtualizedInstanceTables'

// 列表首屏不加载尚未打开的安装、导入和编辑表单。
const InstanceGroupManager = lazy(() => import('@/components/console/InstanceGroupManager').then(m => ({ default: m.InstanceGroupManager })))
const ProvisionServerDialog = lazy(() => import('@/components/provision/ProvisionServerDialog'))
const ProvisionProxyDialog = lazy(() => import('@/components/provision/ProvisionProxyDialog'))
const ImportServerWizard = lazy(() => import('@/components/provision/ImportServerWizard'))
const ProxyRegistrationsDialog = lazy(() => import('@/components/instances/ProxyRegistrationsDialog'))
const CloneInstanceDialog = lazy(() => import('@/components/instances/CloneInstanceDialog'))
const InstanceTagsDialog = lazy(() => import('@/components/instances/InstanceTagsDialog'))
const EditInstanceLimitsDialog = lazy(() => import('@/components/instances/EditInstanceLimitsDialog'))
const EditInstanceConfigDialog = lazy(() => import('@/components/instances/EditInstanceConfigDialog'))

// 供针对性测试（rowMenu 门控）沿用既有导入路径。
export { InstanceRowMenu }

/** Radix Select 不允许空字符串 value，用哨兵值表示「全部 / 不过滤」。 */
/** 代理行内联后端摘要的取数接线层：视图已入包，此处只做取数与跳转注入。 */
function BackendsInlineContainer({ proxyId }: { proxyId: number }) {
  const { data, isLoading } = useRegistrations(proxyId)
  const navigate = useNavigate()
  return (
    <BackendsInline
      registrations={data}
      isLoading={isLoading}
      onOpenInstance={(id) => navigate(`/instances/${id}`)}
    />
  )
}

const ALL = '__all__'

type InstanceUrlState = Partial<{
  q: string
  status: string
  page: string
  view: ViewMode
  groupBy: GroupDimension
  sort: InstanceSortKey
  order: InstanceSortOrder
  pageSize: string
  /** 折叠的分组键，逗号分隔、逐键 encodeURIComponent。 */
  collapsed: string
  networkId: string
  env: string
  tag: string
  nodeId: string
  processType: string
  role: string
  instanceGroupId: string
}>

const INSTANCE_SORT_KEYS: InstanceSortKey[] = ['createdAt', 'name', 'status', 'nodeId', 'serverPort', 'role']
const DEFAULT_INSTANCE_PAGE_SIZE = 50
const INSTANCE_PAGE_SIZES = [DEFAULT_INSTANCE_PAGE_SIZE, 100, 200] as const

/**
 * 实例搜索防抖（毫秒）：停止输入后才把 `q` 下发 `/instances/search`。
 *
 * 搜索词直接进 queryKey，不防抖就是「每个键击一次服务端搜索」——1000+ 实例下这既是
 * 无谓的请求风暴，也会让列表在输入过程中反复闪回加载态。取值与 `InstancePicker` /
 * `InstanceLibrary` / `GroupMembersDialog` 同一量级（250~300ms）。
 */
const SEARCH_DEBOUNCE_MS = 300

/** 卡片为默认入口；显式列表深链与保存视图仍按 URL 恢复。 */
function readViewMode(searchParams: URLSearchParams): ViewMode {
  return searchParams.get('view') === 'list' ? 'list' : 'card'
}

/** 列设置项的文案键（复用既有列名键，不另造同义键）。 */
const COLUMN_LABEL_KEY: Record<InstanceOptionalColumn, string> = {
  type: 'instances.type',
  role: 'instances.role',
  tags: 'grouping.tagsColumn',
  metrics: 'instances.metrics.column',
  active: 'instances.metrics.activeColumn',
  heartbeat: 'instances.metrics.heartbeatColumn',
  business: 'instances.business.column',
}

/** 默认按服务端顺序平铺，避免本地地域分组打乱跨页排序。 */
const DEFAULT_GROUP_DIMENSION: GroupDimension = 'none'

function readGroupDimension(searchParams: URLSearchParams): GroupDimension {
  const value = searchParams.get('groupBy')
  if (value && (GROUP_DIMENSIONS as string[]).includes(value)) return value as GroupDimension
  return DEFAULT_GROUP_DIMENSION
}

/**
 * 无折叠项时复用的常量空集合（**共享只读实例，任何调用方都不得就地修改**；
 * 本页所有变更折叠态的路径都先 `new Set(...)` 再改副本）。
 *
 * 为什么必须是常量：同步 effect 会在每次 URL 变化时用 `readCollapsed` 的结果 setState。
 * 若空值也新建 `Set`，则「URL 变了但折叠态没变」的场景（改排序、改分页、改视图…）
 * 每次都会拿到一个新身份 → 一次额外重渲染，且依赖它的 `treeRows` /
 * `allCollapsibleGroupKeys` 两个 useMemo 全部失效重算。
 */
const EMPTY_COLLAPSED: Set<string> = new Set()

/** 读取折叠分组键集合：URL `?collapsed=` 逗号分隔、逐键 decode。 */
function readCollapsed(searchParams: URLSearchParams): Set<string> {
  const raw = searchParams.get('collapsed')
  if (!raw) return EMPTY_COLLAPSED
  return new Set(
    raw
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
      .map((s) => {
        try {
          return decodeURIComponent(s)
        } catch {
          return s
        }
      }),
  )
}

/** 序列化折叠键集合（稳定序，便于断言与缓存）。 */
function writeCollapsed(collapsed: Set<string>): string {
  return [...collapsed].sort().map((k) => encodeURIComponent(k)).join(',')
}

function readSortKey(searchParams: URLSearchParams): InstanceSortKey {
  const value = searchParams.get('sort')
  return INSTANCE_SORT_KEYS.includes(value as InstanceSortKey) ? (value as InstanceSortKey) : 'createdAt'
}

function readSortOrder(searchParams: URLSearchParams): InstanceSortOrder {
  return searchParams.get('order') === 'desc' ? 'desc' : 'asc'
}

function readPageSize(searchParams: URLSearchParams): number {
  const value = Number(searchParams.get('pageSize'))
  return INSTANCE_PAGE_SIZES.find((size) => size === value) ?? DEFAULT_INSTANCE_PAGE_SIZE
}

function readPage(searchParams: URLSearchParams): number {
  const value = Number(searchParams.get('page'))
  return Number.isInteger(value) && value > 0 ? value : 1
}

// 旧视图中的组合可能已无结果。保留选中项，用户仍能单独清除这个条件。
function withSelectedOption(options: string[], selected: string): string[] {
  return selected && selected !== ALL && !options.includes(selected) ? [selected, ...options] : options
}

function readParamOrAll(searchParams: URLSearchParams, key: string): string {
  return searchParams.get(key) ?? ALL
}

function writeParam(searchParams: URLSearchParams, key: string, value: string, defaultValue = ALL) {
  const next = value.trim()
  if (next === '' || next === defaultValue) searchParams.delete(key)
  else searchParams.set(key, next)
}

function writeInstanceUrlState(searchParams: URLSearchParams, updates: InstanceUrlState) {
  if (updates.q !== undefined) writeParam(searchParams, 'q', updates.q, '')
  if (updates.status !== undefined) writeParam(searchParams, 'status', updates.status)
  if (updates.page !== undefined) writeParam(searchParams, 'page', updates.page, '1')
  if (updates.view !== undefined) writeParam(searchParams, 'view', updates.view, 'card')
  if (updates.groupBy !== undefined) writeParam(searchParams, 'groupBy', updates.groupBy, DEFAULT_GROUP_DIMENSION)
  if (updates.sort !== undefined) writeParam(searchParams, 'sort', updates.sort, 'createdAt')
  if (updates.order !== undefined) writeParam(searchParams, 'order', updates.order, 'asc')
  if (updates.pageSize !== undefined) writeParam(searchParams, 'pageSize', updates.pageSize, String(DEFAULT_INSTANCE_PAGE_SIZE))
  if (updates.collapsed !== undefined) writeParam(searchParams, 'collapsed', updates.collapsed, '')
  if (updates.networkId !== undefined) writeParam(searchParams, 'networkId', updates.networkId)
  if (updates.env !== undefined) writeParam(searchParams, 'env', updates.env)
  if (updates.tag !== undefined) writeParam(searchParams, 'tag', updates.tag)
  if (updates.nodeId !== undefined) writeParam(searchParams, 'nodeId', updates.nodeId)
  if (updates.processType !== undefined) writeParam(searchParams, 'processType', updates.processType)
  if (updates.role !== undefined) writeParam(searchParams, 'role', updates.role)
  if (updates.instanceGroupId !== undefined) writeParam(searchParams, 'instanceGroupId', updates.instanceGroupId)
}

/**
 * proxy 行判定（能力画像 `bcTopology`）。
 *
 * 抽成模块级函数是为了让**行渲染与虚拟高度模型共用同一判据**：展开行会在同一虚拟「项」下
 * 多渲染一个 `<tr>`，模型必须按展开行高计入，两处判据一旦分叉就会重新引入行位漂移。
 */
function isProxyInstance(inst: InstanceInfo): boolean {
  return resolveCapabilities(inst).capabilities.includes('bcTopology')
}

export default function InstancesPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  // 实例入口直接写入 URL，避免列表页点击依赖临时 store 再由 Workspace 二次同步。
  const openInstance = useCallback((id: number) => navigate(`/instances/${id}`), [navigate])
  const location = useLocation()
  const [searchParams, setSearchParams] = useSearchParams()
  const latestSearch = useListSearch()
  // 没有节点参数的首次访问继承页眉。显式选择或清除后，节点与页码随同一次导航生效。
  const [inheritNode, setInheritNode] = useState(!searchParams.has('nodeId'))
  /**
   * 写回 URL 状态。`replace: true` 用 `history.replaceState` 原地改写当前条目，
   * 不往历史栈追加——高频来源（如搜索框逐键）必须走这条路，否则每敲一个字符
   * 就多一条历史记录，用户输 10 个字符后要按 11 次「返回」才离开本页。
   */
  const updateUrl = useCallback((updates: InstanceUrlState, options?: { replace?: boolean }) => {
    const next = latestSearch()
    writeInstanceUrlState(next, updates)
    startTransition(() => {
      // 清除继承的节点时，URL 原本就没有 nodeId，不能先清页眉、再切回第一页。
      if (updates.nodeId === ALL) setInheritNode(false)
      setSearchParams(next, { replace: options?.replace })
    })
  }, [latestSearch, setSearchParams])
  const [showProvision, setShowProvision] = useState(false)
  const [showProvisionProxy, setShowProvisionProxy] = useState(false)
  const [showImport, setShowImport] = useState(false)
  const [manageProxy, setManageProxy] = useState<{ id: number; name: string } | null>(null)
  const [cloneTarget, setCloneTarget] = useState<{ id: number; name: string } | null>(null)
  const [editConfigTarget, setEditConfigTarget] = useState<InstanceInfo | null>(null)
  const [tagsTarget, setTagsTarget] = useState<{ id: number; name: string; tags: string[]; labels?: InstanceInfo['labels'] } | null>(null)
  // 资源限额编辑目标：携带启动方式与当前限额回填。
  const [limitsTarget, setLimitsTarget] = useState<{
    id: number
    name: string
    processType: string
    cpuLimit: number
    memLimitMb: number
    diskLimitMb: number
  } | null>(null)
  const [operation, setOperation] = useState<InstanceOperation | null>(null)
  const [contextMenu, setContextMenu] = useState<{ inst: InstanceInfo; x: number; y: number } | null>(null)
  // 接管运行态漂移：先把目标置入待确认，DangerConfirm 确认后才发请求（与强杀同款纪律）。
  const [adoptTarget, setAdoptTarget] = useState<(Pick<InstanceInfo, 'id' | 'uuid' | 'nodeId' | 'name' | 'status'> & { pid: number }) | null>(null)
  const view = readViewMode(searchParams)
  const collapsedGroups = useMemo(() => readCollapsed(searchParams), [searchParams])
  const narrow = useNarrowWorkspace()
  const access = usePermissionsStore(useShallow((s) => instanceActionAccess(s.hasPerm)))
  const canGroup = access.write
  const [groupManagerOpen, setGroupManagerOpen] = useState(false)
  const [membershipOpen, setMembershipOpen] = useState(false)
  // 按实际数据区宽度排版，工作台侧栏、分组面板与系统缩放都会改变可用宽度。
  const [listWidth, setListWidth] = useState(0)
  const [listRoot, setListRoot] = useState<HTMLDivElement | null>(null)
  const measureList = useCallback((node: HTMLDivElement | null) => {
    setListRoot(node)
    if (!node) return
    const measure = () => setListWidth(node.clientWidth)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(node)
    return () => {
      observer.disconnect()
      setListRoot(null)
    }
  }, [])
  const compact = listWidth > 0 && listWidth < 760
  // proxy 行 inline 展开已注册 backend 的代理 id 集合。
  const [expandedProxies, setExpandedProxies] = useState<Set<number>>(new Set())

  // 同一份 URL 同时决定页码、条数、排序和筛选，避免先用新条件请求旧页。
  const page = readPage(searchParams)
  const pageSize = readPageSize(searchParams)
  const urlQuery = searchParams.get('q') ?? ''
  const [searchQuery, setSearchQuery] = useState(urlQuery)
  // 防抖后的搜索词才是「查询真源」：输入框保持即时回显，服务端搜索等落定。
  const debouncedSearchQuery = useDebounced(searchQuery, SEARCH_DEBOUNCE_MS)
  // 修改关键词会立即把 URL 页码归一，等关键词落定后再一起查询。
  const searchSettled = debouncedSearchQuery.trim() === urlQuery.trim()
  const networkId = readParamOrAll(searchParams, 'networkId')
  const env = readParamOrAll(searchParams, 'env')
  const tag = readParamOrAll(searchParams, 'tag')
  const role = readParamOrAll(searchParams, 'role')
  const processType = readParamOrAll(searchParams, 'processType')
  const instanceGroupId = readParamOrAll(searchParams, 'instanceGroupId')
  const selectedGroupId = instanceGroupId === ALL ? null : Number(instanceGroupId)
  const selectGroup = (id: number | null) => {
    updateUrl({ instanceGroupId: id == null ? ALL : String(id), groupBy: 'none', collapsed: '', page: '1' })
    if (narrow) setGroupManagerOpen(false)
  }
  const headerNodeId = useConsoleStore((s) => s.selectedNodeId)
  const setSelectedNodeId = useConsoleStore((s) => s.setSelectedNodeId)
  const nodeParam = searchParams.get('nodeId')
  const selectedNodeId = nodeParam !== null ? Number(nodeParam) : inheritNode ? headerNodeId : null
  const nodeId = selectedNodeId == null ? ALL : String(selectedNodeId)
  const statusFilter = readParamOrAll(searchParams, 'status')

  // 分组视图维度。
  const groupBy = readGroupDimension(searchParams)
  const sortKey = readSortKey(searchParams)
  const sortOrder = readSortOrder(searchParams)

  // 页面上报「对外可说什么」（§5.1）：只发结构，不发正文。
  // 上报值全部来自 URL 派生状态（筛选/分组/排序），不读内部 state 对象、不遍历 DOM。
  // 敏感键由 serializePageContext 统一丢弃，这里不重复判定。
  // 空值不塞进 filters：一个 `status=all` 对模型没有信息量，反而占长度。
  const pageContextFilters = useMemo(() => {
    const f: Record<string, string> = {}
    if (statusFilter && statusFilter !== ALL) f.status = statusFilter
    if (groupBy) f.groupBy = groupBy
    return f
  }, [statusFilter, groupBy])
  usePageContext(
    useMemo(
      () => ({
        pageKey: 'instances',
        ...(Object.keys(pageContextFilters).length ? { filters: pageContextFilters } : {}),
      }),
      [pageContextFilters],
    ),
  )
  const [filtersCollapsed, setFiltersCollapsed] = useState(false)
  const [mobile, setMobile] = useState(() => window.matchMedia?.('(max-width: 959px)').matches ?? false)
  const [filterDialog, setFilterDialog] = useState(false)
  useEffect(() => {
    const media = window.matchMedia?.('(max-width: 959px)')
    if (!media) return
    const change = () => { setMobile(media.matches); setFilterDialog(false) }
    media.addEventListener?.('change', change)
    return () => media.removeEventListener?.('change', change)
  }, [])
  const filtersOpen = mobile ? filterDialog : !filtersCollapsed
  // 列设置（页面重构件）：可见可选列持久化于 jm.instances.columns；缺省全开（旧行为不变）。
  const [visibleColumns, setVisibleColumns] = useState<Set<InstanceOptionalColumn>>(readStoredColumns)
  /*
    列顺序（用户提出的表头拖拽换位）。与可见列分开存储：
    一个管「显示哪些列」、一个管「按什么顺序排」，两者正交——隐藏再显示某列时，
    它在顺序里的位置仍然保留，用户不用重排一遍。
  */
  const [columnOrder, setColumnOrder] = useState<InstanceColumnKey[]>(readStoredColumnOrder)
  /*
    列宽（用户拖拽表头右缘）。同样独立存储：顺序、可见性、宽度三者正交，
    任意一项变化都不应该把另外两项重置。拖动过程只改内存状态，松手才落盘。
  */
  const [columnWidths, setColumnWidths] = useState<InstanceColumnWidths>(readStoredColumnWidths)
  const columnWidthsRef = useRef(columnWidths)
  // 保存视图：整串 search 快照 + 列集合（jm.instances.views）。恢复=导航回快照，
  // 查询条件直接从 URL 读取，搜索框、视图和折叠项随后同步。
  const [savedViews, setSavedViews] = useState<SavedInstanceView[]>(readStoredViews)
  const [saveViewOpen, setSaveViewOpen] = useState(false)
  const [viewNameDraft, setViewNameDraft] = useState('')
  const scrollStorageKey = useMemo(
    () => `${SCROLL_KEY_PREFIX}${location.pathname}${location.search}`,
    [location.pathname, location.search],
  )

  useEffect(() => {
    let cancelled = false
    queueMicrotask(() => { if (!cancelled && (latestSearch().get('q') ?? '') === urlQuery) setSearchQuery(urlQuery) })
    return () => { cancelled = true }
  }, [urlQuery, latestSearch])

  useEffect(() => {
    if (nodeParam === null && inheritNode) return
    let cancelled = false
    queueMicrotask(() => {
      if (cancelled) return
      // 一次导航只写回一次页眉。历史记录移除节点参数时，先清掉上个节点再恢复继承。
      const next = nodeParam === null ? null : Number(nodeParam)
      if (!Object.is(useConsoleStore.getState().selectedNodeId, next)) setSelectedNodeId(next)
      setInheritNode(nodeParam === null)
    })
    return () => { cancelled = true }
  }, [nodeParam, inheritNode, setSelectedNodeId])

  const params: InstanceListParams = useMemo(() => {
    const p: InstanceListParams = {}
    if (networkId !== ALL) p.networkId = Number(networkId)
    if (env !== ALL) p.env = env
    if (tag !== ALL) p.tag = tag
    if (nodeId !== ALL) p.nodeId = Number(nodeId)
    if (selectedGroupId !== null) p.instanceGroupId = selectedGroupId
    if (role !== ALL) p.role = role
    if (processType !== ALL) p.processType = processType
    if (statusFilter !== ALL) p.status = statusFilter
    return p
  }, [networkId, env, tag, nodeId, statusFilter, role, processType, selectedGroupId])

  const instanceSearchParams: Omit<InstanceSearchParams, 'page'> = useMemo(() => ({
    ...params,
    ...(debouncedSearchQuery.trim() ? { q: debouncedSearchQuery.trim() } : {}),
    pageSize,
    sort: sortKey,
    order: sortOrder,
  }), [debouncedSearchQuery, pageSize, params, sortKey, sortOrder])
  /*
    列表改为**服务端分页**（之后的服务器页重构）：
    原先是无限滚动 + 虚拟窗口，一次滞千条；改成标准分页表格后，每页 pageSize 条，
    页码进 URL（已有 `page` 状态），刷新与深链都能回到同一页。
  */
  const {
    data: searchData,
    isPlaceholderData,
    isLoading,
    isFetching,
    isError,
    refetch,
  } = useSearchInstances({ ...instanceSearchParams, page }, searchSettled)
  const instances = useMemo(() => searchData?.items ?? [], [searchData])
  const totalCount = searchData?.total ?? instances.length
  const lastPage = Math.max(1, Math.ceil(totalCount / pageSize))
  const updating = !searchSettled || isPlaceholderData
  // 删除或停服可能使最后一页消失，不能拿上一页占位数据校正新查询的页码。
  useEffect(() => {
    if (updating || isFetching || isError || !searchData || page <= lastPage || !totalCount) return
    updateUrl({ page: String(lastPage) }, { replace: true })
  }, [updating, isFetching, isError, searchData, page, lastPage, totalCount, updateUrl])
  const aggregateParams = useMemo(() => {
    const next = { ...params, q: debouncedSearchQuery.trim() || undefined }
    delete next.status
    return next
  }, [params, debouncedSearchQuery])
  const { data: aggregate, refetch: refreshAggregate } = useInstanceAggregate(aggregateParams, searchSettled)
  const { data: filterOptions } = useInstanceFilterOptions(
    { ...params, q: debouncedSearchQuery.trim() || undefined },
    filtersOpen && searchSettled,
  )
  const { data: nodes } = useNodes()
  const { data: networks } = useNetworks()
  // `network` / `groupTree` 维度取数：均为一次请求、无 N+1；按维度分别按需预取——
  // network 维度只需 `/topology`（群组成员映射），groupTree 维度只需 `/instance-groups`（分组树）；
  // 其余维度两者皆不请求（避免「任一为真即同时预取」造成多余请求）。
  const { data: topology } = useTopology({ enabled: groupBy === 'network' })
  const { data: groupTree } = useInstanceGroups({ enabled: groupBy === 'groupTree' || selectedGroupId !== null })
  const selectedGroup = groupTree?.find((group) => group.id === selectedGroupId)

  const start = useStartInstance()
  const stop = useStopInstance()
  const restart = useRestartInstance()
  const lifecyclePending = useInstanceLifecyclePendingMap()
  const rebuild = useRebuildInstance()
  const kill = useKillInstance()
  const adopt = useAdoptInstanceRuntime()
  const del = useDeleteInstance()
  const operationRequest = operation && { start, stop, restart, kill, rebuild, delete: del }[operation.op]
  const contextInstance = contextMenu && !updating && instances.find((inst) => inst.id === contextMenu.inst.id)

  const scopedAllInstances = useMemo(
    () => (selectedNodeId == null ? instances : instances.filter((i) => i.nodeId === selectedNodeId)),
    [instances, selectedNodeId],
  )
  // 候选独立于当前页。旧版控制面缺少该字段时才使用本页数据，不能借用上一节点的占位行。
  const { envOptions, tagOptions } = useMemo(() => {
    if (!filtersOpen) return { envOptions: [], tagOptions: [] }
    const options = filterOptions === null && !isPlaceholderData
      ? collectInstanceFilterOptions(scopedAllInstances)
      : filterOptions
    return {
      envOptions: withSelectedOption(options?.envOptions ?? [], env),
      tagOptions: withSelectedOption(options?.tagOptions ?? [], tag),
    }
  }, [env, tag, filterOptions, filtersOpen, isPlaceholderData, scopedAllInstances])
  // 节点 id → 名称：行渲染逐行调用 `nodeName`，若每次线性 `find` 节点表，
  // 「可见行 × 节点数」会随两侧规模一起放大，故先建索引再查。
  const nodeNameById = useMemo(() => {
    const map = new Map<number, string>()
    for (const n of nodes ?? []) map.set(n.id, n.name)
    return map
  }, [nodes])
  const nodeHostById = useMemo(() => new Map((nodes ?? []).map((node) => [node.id, node.host])), [nodes])
  const nodeName = useCallback(
    (id: number) => nodeNameById.get(id) ?? t('console.unknownNode', { id }),
    [nodeNameById, t],
  )

  // 「实例→分组键」映射：仅 network 维度需要外部映射（键=群组名）；
  // groupTree 维度走独立的层级聚合（键=组 id + 按 parentId 重建的层级，见下）。
  // 维度数据源不可用（预取未启用/未加载）时返回空映射 → 该维度整体落「未分组」，绝不借错数据源。
  const networkKeyMap = useMemo(() => {
    if (groupBy !== 'network') return undefined
    return buildKeyMap((topology?.networks ?? []).map((n) => ({ key: n.name, instanceIds: n.memberInstanceIds })))
  }, [groupBy, topology])

  // groupTree 维度组键 → 展示元数据（组名 / 祖先路径），供组头命名；键为组 id（同名不同组不合并）。
  const groupTreeLabels = useMemo(
    () => (groupBy === 'groupTree' ? buildGroupTreeSource(groupTree ?? []).labels : undefined),
    [groupBy, groupTree],
  )

  // 分组聚合：groupTree 走多级层级聚合（父组头 → 子组头 → 成员）；其余维度单级/两级。
  const groups = useMemo(() => {
    if (groupBy === 'groupTree') return groupInstancesByGroupTree(instances, groupTree ?? [])
    return groupInstances(instances, groupBy, networkKeyMap)
  }, [instances, groupBy, networkKeyMap, groupTree])

  // 数量与点击后命中的状态严格一致，切换状态保留其余范围条件。
  const counts = useMemo(() => {
    if (!aggregate) return { ...summarizeInstances(scopedAllInstances), running: scopedAllInstances.filter((i) => i.status === 'RUNNING').length }
    const byStatus = aggregate.byStatus
    return {
      total: aggregate.total,
      running: byStatus.RUNNING ?? 0,
      stopped: byStatus.STOPPED ?? 0,
      crashed: byStatus.CRASHED ?? 0,
    }
  }, [aggregate, scopedAllInstances])


  /**
   * 搜索框：输入即时回显，但服务端 `q` 走防抖（见 `SEARCH_DEBOUNCE_MS`）。
   * URL 同步改为 replace——逐键 push 会把历史栈塞满（输 10 个字符要按 11 次返回）。
   */
  const setSearchQueryFilter = (value: string) => {
    setSearchQuery(value)
    updateUrl({ q: value, page: '1' }, { replace: true })
  }
  // 指标轮询、拖动表头和勾选行不改变筛选回调。URL 变化后再绑定最新条件。
  const filters = useMemo(() => ({
    network: (networkId: string) => updateUrl({ networkId, page: '1' }),
    env: (env: string) => updateUrl({ env, page: '1' }),
    tag: (tag: string) => updateUrl({ tag, page: '1' }),
    node: (nodeId: string) => updateUrl({ nodeId, page: '1' }),
    role: (role: string) => updateUrl({ role, page: '1' }),
    process: (processType: string) => updateUrl({ processType, page: '1' }),
    status: (status: string) => updateUrl({ status, page: '1' }),
  }), [updateUrl])
  const setStatusFilterParam = filters.status
  const setViewParam = (value: ViewMode) => {
    updateUrl({ view: value })
  }
  const setGroupByParam = (value: GroupDimension) => {
    updateUrl({ groupBy: value, page: '1', collapsed: '' })
  }
  const setSortKeyParam = (value: InstanceSortKey) => {
    updateUrl({ sort: value, page: '1' })
  }
  const setSortOrderParam = (value: InstanceSortOrder) => {
    updateUrl({ order: value, page: '1' })
  }
  const setTableSortParam = (value: InstanceSortKey) => {
    const nextOrder = sortKey === value && sortOrder === 'asc' ? 'desc' : 'asc'
    updateUrl({ sort: value, order: nextOrder, page: '1' })
  }
  const setPageSizeParam = (value: string) => {
    updateUrl({ pageSize: value, page: '1' })
  }
  /** 切换某分组折叠态并写回 URL（`?collapsed=`）。 */
  const toggleGroupCollapsed = (key: string) => {
    // 纯计算放在 updater 之外：setState updater 须为纯函数（URL 写入是副作用，不能在里面）。
    const next = new Set(collapsedGroups)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    updateUrl({ collapsed: writeCollapsed(next) })
  }
  const setAllCollapsed = (collapse: boolean, keys: string[]) => {
    const next = collapse ? new Set(keys) : new Set<string>()
    updateUrl({ collapsed: writeCollapsed(next) })
  }

  const activeFilterCount = [networkId, env, tag, nodeId, statusFilter, role, processType, instanceGroupId]
    .filter((value) => value !== ALL).length
  const hasActiveFilter = searchQuery.trim() !== '' || activeFilterCount > 0
  const resetFilters = () => {
    setSearchQuery('')
    updateUrl({
      q: '', networkId: ALL, env: ALL, tag: ALL, nodeId: ALL, status: ALL,
      instanceGroupId: ALL, role: ALL, processType: ALL, page: '1', collapsed: '',
    })
  }

  const applySummaryFilter = (key: SummaryFilterKey) => {
    const target = summaryFilterStatus(key)
    const next = statusFilter === (target ?? ALL) ? ALL : (target ?? ALL)
    setStatusFilterParam(next)
  }


  const summaryStatCards = [
    {
      key: 'all',
      label: t('grouping.all'),
      value: counts.total.toLocaleString('zh-CN'),
      icon: ServerCog,
      tone: 'neutral' as const,
      active: statusFilter === ALL,
      onClick: () => setStatusFilterParam(ALL),
    },
    {
      key: 'running',
      label: t('instances.running'),
      value: counts.running.toLocaleString('zh-CN'),
      icon: CircleCheck,
      tone: 'success' as const,
      active: statusFilter === 'RUNNING',
      onClick: () => applySummaryFilter('running'),
    },
    {
      key: 'stopped',
      label: t('instances.stopped'),
      value: counts.stopped.toLocaleString('zh-CN'),
      icon: CircleSlash,
      tone: 'neutral' as const,
      active: statusFilter === 'STOPPED',
      onClick: () => applySummaryFilter('stopped'),
    },
    {
      key: 'crashed',
      label: t('instances.crashed'),
      value: counts.crashed.toLocaleString('zh-CN'),
      icon: TriangleAlert,
      tone: 'danger' as const,
      active: statusFilter === 'CRASHED',
      onClick: () => applySummaryFilter('crashed'),
    },
  ]

  const statusConfig: Record<string, { text: string; variant: 'default' | 'secondary' | 'destructive' | 'outline' }> = {
    STOPPED: { text: t('instances.stopped'), variant: 'secondary' },
    STARTING: { text: t('instances.starting'), variant: 'outline' },
    RUNNING: { text: t('instances.running'), variant: 'default' },
    STOPPING: { text: t('instances.stopping'), variant: 'outline' },
    CRASHED: { text: t('instances.crashed'), variant: 'destructive' },
    DAMAGED: { text: t('instances.damaged'), variant: 'destructive' },
  }

  /**
   * 按分组维度给出分组标题（各维度统一落此处）；空 key 显示该维度的「未分…」文案。
   * 多级维度由 `level` 区分层级（region：外层大区 / 内层小区；groupTree：按 `groupTreeLabels` 的组名）。
   */
  const groupLabel = (key: string, level: number = 0): string => {
    switch (groupBy) {
      case 'node':
        return nodeName(Number(key))
      case 'env':
        return key === '' ? t('grouping.envNone') : t(`grouping.env_${key}`, { defaultValue: key })
      case 'status':
        return statusConfig[key]?.text ?? key
      case 'region':
        if (level === 1) return key === '' ? t('grouping.zoneNone') : key
        return key === '' ? t('grouping.regionNone') : key
      case 'zone':
        return key === '' ? t('grouping.zoneNone') : key
      case 'role':
        return key === '' ? t('grouping.ungrouped') : t(`networks.role_${key}`, { defaultValue: key })
      case 'type':
        // 类型列与列表行一致显示原始枚举值（minecraft_java / generic），不额外造 i18n 键。
        return key === '' ? t('grouping.ungrouped') : key
      case 'groupTree':
        // 键为组 id（`g:<id>`），组名从分组树元数据取（同 id 唯一，同名不同组各自成组）。
        return key === '' ? t('grouping.ungrouped') : (groupTreeLabels?.get(key)?.name ?? key)
      case 'network':
        return key === '' ? t('grouping.ungrouped') : key
      default:
        return ''
    }
  }

  // 树表行模型：分组头 + 成员行统一行模型，供单个虚拟表渲染。
  const treeRows = useMemo(
    () => buildInstanceTreeRows(groups, groupBy, groupLabel, collapsedGroups),
    // groupLabel 依赖 nodes/t/groupBy/groupTreeLabels，随其变化重算；折叠态变化即时反映。
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [groups, groupBy, collapsedGroups, nodes, t, groupTreeLabels],
  )
  /** 当前可折叠的全部分组键（「全部折叠」用），不含已折叠分支不可见的子键统计差异。 */
  const allCollapsibleGroupKeys = useMemo(
    () => treeRows.filter((r) => r.kind === 'group').map((r) => (r as { collapseKey: string }).collapseKey),
    [treeRows],
  )

  const {
    selectedIds, selectedIdSet, toggle, toggleAll, allSelected, clearSelection, setSelectedIds, invertAll, visibleCount,
  } = useInstanceSelection(treeRows, JSON.stringify([instanceSearchParams, searchQuery.trim(), page, groupBy]))
  const selectAllLabel = `${t('instanceBatch.selectAll')} · ${t('instances.loadedOfTotal', {
    loaded: visibleCount,
    total: totalCount,
  })}`
  const selectedInstances = useMemo(
    () => instances.filter((i) => selectedIdSet.has(i.id)),
    [instances, selectedIdSet],
  )

  const requestAdoption = (inst: InstanceInfo) => {
    const drift = runtimeDriftOf(inst)
    if (drift) setAdoptTarget({ id: inst.id, uuid: inst.uuid, nodeId: inst.nodeId, name: inst.name, status: inst.status, pid: drift.pid })
  }
  const menuProps = (inst: InstanceInfo) => {
    const target = { id: inst.id, name: inst.name }
    const drift = runtimeDriftOf(inst)
    return {
      inst, access,
      busy: lifecyclePending.get(inst.id)?.busy || (del.isPending && del.variables === inst.id) ||
        isRebuildingInstance(inst) || (rebuild.isPending && rebuild.variables === inst.id),
      onRebuild: access.rebuild ? () => setOperation({ inst, op: 'rebuild' }) : undefined,
      onTerminal: () => navigate('/instances/' + inst.id + '?tab=terminal'),
      onFiles: () => navigate('/instances/' + inst.id + '?tab=resource'),
      onStart: () => setOperation({ inst, op: 'start' }),
      onStop: () => setOperation({ inst, op: 'stop' }),
      onRestart: () => setOperation({ inst, op: 'restart' }),
      onKill: () => setOperation({ inst, op: 'kill' }),
      onTags: () => setTagsTarget({ ...target, labels: inst.labels, tags: parseTags(inst.tags) }),
      onEditConfig: () => setEditConfigTarget(inst),
      onLimits: () => setLimitsTarget({
        ...target, processType: inst.processType, cpuLimit: inst.cpuLimit ?? 0,
        memLimitMb: inst.memLimitMb ?? 0, diskLimitMb: inst.diskLimitMb ?? 0,
      }),
      onProxy: () => setManageProxy(target),
      onClone: () => setCloneTarget(target),
      onAdoptRuntime: drift ? () => requestAdoption(inst) : undefined,
      onDelete: () => setOperation({ inst, op: 'delete' }),
    }
  }
  const buildMenu = (inst: InstanceInfo) => <InstanceRowMenu {...menuProps(inst)} />

  const toggleProxy = (id: number) =>
    setExpandedProxies((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })

  const visibleInstances = useInstancePageWindow(listRoot, instances)
  const windowMetrics = useInstanceWindowMetrics(visibleInstances)
  const businessColumnOn = view === 'list' && !compact && visibleColumns.has('business') && !updating
  const businessTargets = useDebounced(visibleInstances, 250)
  const businessIds = useMemo(
    () => businessTargets.map((item) => item.id),
    [businessTargets],
  )
  const { data: businessRows } = useBusinessStatusBatch(businessIds, businessColumnOn && visibleInstances === businessTargets)
  const businessById = useMemo(() => {
    const map = new Map<number, BusinessStatus>()
    for (const row of businessRows ?? []) {
      if (row.status) map.set(row.instanceId, row.status)
    }
    return map
  }, [businessRows])

  /**
   * 当前表格实际渲染的列数：分组头行/空态占位的 colSpan 必须与之一致。
   *
   * 【为什么不再写死 11】列模型已从 11 列合并为 8 列（三列指标合并成健康度、身份列合并为一格），
   * 此前仍按 11 减，colSpan 比实际列数大 3——浏览器会截断，视觉无害但语义错。
   * 这里按「固定 6 列 + 两个可合并组是否可见」现算，与表头/行/colgroup 同一判据。
   */
  const columnCount = computeVisibleColumns(columnOrder, visibleColumns, compact).length

  /**
   * 表头拖拽换位：把 from 列移动到 to 列的位置，并持久化。
   * `moveColumn` 是纯函数（钉住的列不参与），这里只负责落状态与存储。
   */
  const reorderColumn = (from: InstanceColumnKey, to: InstanceColumnKey) => {
    setColumnOrder((prev) => {
      const next = moveColumn(prev, from, to)
      writeStoredColumnOrder(next)
      return next
    })
  }

  /** 列宽实时预览：只改内存状态，避免拖动时每帧写 localStorage。 */
  const resizeColumn = (key: InstanceColumnKey, width: number) => {
    setColumnWidths((prev) => {
      const next = { ...prev, [key]: clampColumnWidth(key, width) }
      columnWidthsRef.current = next
      return next
    })
  }

  /** 松手落盘：拖动期间已连续更新内存，这里只持久化最终值。 */
  const commitColumnWidths = () => writeStoredColumnWidths(columnWidthsRef.current)

  /** 恢复单列默认宽度（双击列宽手柄）。 */
  const resetColumnWidth = (key: InstanceColumnKey) => {
    setColumnWidths((prev) => {
      const next = { ...prev }
      delete next[key]
      columnWidthsRef.current = next
      writeStoredColumnWidths(next)
      return next
    })
  }

  /** 恢复全部列宽（「显示」菜单）。 */
  const resetAllColumnWidths = () => {
    const next: InstanceColumnWidths = {}
    columnWidthsRef.current = next
    setColumnWidths(next)
    writeStoredColumnWidths(next)
  }

  /** 列设置：切换可选列可见性并持久化。 */
  const toggleColumn = (column: InstanceOptionalColumn) => {
    setVisibleColumns((prev) => {
      const next = new Set(prev)
      if (next.has(column)) next.delete(column)
      else next.add(column)
      writeStoredColumns(next)
      return next
    })
  }


  /** 应用保存的视图：导航回快照 search（状态由同步 effect 落位），并恢复列集合。 */
  const applySavedView = (view: SavedInstanceView) => {
    // 清空后立刻恢复同一视图时，两次导航可能合并，URL 依赖没有变化。
    // 与清空操作一样立即同步输入框，防止查询因关键词不一致永久等待。
    setSearchQuery(new URLSearchParams(view.search).get('q') ?? '')
    startTransition(() => {
      setInheritNode(false)
      navigate(`/instances${view.search}`)
    })
    const next = new Set(view.columns)
    setVisibleColumns(next)
    writeStoredColumns(next)
  }

  /** 保存当前视图（同名覆盖）；快照 = 当前 location.search + 当前列集合。 */
  const saveCurrentView = () => {
    const name = viewNameDraft.trim()
    if (!name) return
    const snapshot = latestSearch()
    if (!snapshot.has('nodeId') && inheritNode && headerNodeId != null) snapshot.set('nodeId', String(headerNodeId))
    const search = snapshot.size ? '?' + snapshot.toString() : ''
    const next = [
      ...savedViews.filter((view) => view.name !== name),
      { name, search, columns: [...visibleColumns] },
    ]
    setSavedViews(next)
    writeStoredViews(next)
    setSaveViewOpen(false)
  }

  const deleteSavedView = (name: string) => {
    const next = savedViews.filter((view) => view.name !== name)
    setSavedViews(next)
    writeStoredViews(next)
  }

  /**
   * 行装配：行展示件已入包（平铺表与分组树表共用），此处只注入数据与回调。
   * 逐行判别留在应用侧：节点名（查节点表）、代理画像、搭建中、运行态漂移、
   * 三个动作的按 id 在途态（别的行在提交不该禁用本行）。
   * proxy 内联展开与批量勾选是跨行共享状态，故仍由本页持有——虚拟窗口滚动会卸载行，
   * 行内自持会丢失展开态；勾选还与表头全选、批量栏同源。
   */
  const renderRow = (inst: InstanceInfo) => (
    <InstanceRowView
      inst={inst}
      nodeName={nodeName(inst.nodeId)}
      selected={selectedIdSet.has(inst.id)}
      onToggleSelect={toggle}
      compact={compact}
      access={access}
      draggable={canGroup && groupManagerOpen && !narrow}
      isProxy={isProxyInstance(inst)}
      provisioning={isProvisioningInstance(inst)}
      drift={runtimeDriftOf(inst)}
      metrics={windowMetrics.get(inst.uuid)}
      configuration={inst.status === 'RUNNING' && isProxyInstance(inst) ? ProxyRowConfiguration : undefined}
      businessStatus={businessById.get(inst.id)}
      columns={visibleColumns}
      columnOrder={columnOrder}
      proxyExpanded={expandedProxies.has(inst.id)}
      onToggleProxy={() => toggleProxy(inst.id)}
      renderBackends={() => <BackendsInlineContainer proxyId={inst.id} />}
      starting={lifecyclePending.get(inst.id)?.starting}
      stopping={lifecyclePending.get(inst.id)?.stopping}
      restarting={lifecyclePending.get(inst.id)?.restarting}
      menu={buildMenu(inst)}
      onOpenInstance={openInstance}
      onStart={() => setOperation({ inst, op: 'start' })}
      onStop={() => setOperation({ inst, op: 'stop' })}
      onKill={() => setOperation({ inst, op: 'kill' })}
      onContextMenu={(row, x, y) => setContextMenu({ inst: row, x, y })}
    />
  )

  const advancedFilters = (
    <div id="instances-advanced-filters" className="jm-advanced grid min-w-0 grid-cols-1 items-center gap-2 sm:grid-cols-2 md:grid-cols-4 @5xl:grid-cols-8">
      <FilterSelect
        label={t('grouping.filterNetwork')}
        value={networkId}
        onChange={filters.network}
        options={(networks ?? []).map((n) => ({ value: String(n.id), label: n.name }))}
      />
      <FilterSelect
        label={t('grouping.filterEnv')}
        value={env}
        onChange={filters.env}
        options={envOptions.map((e) => ({ value: e, label: t(`grouping.env_${e}`, { defaultValue: e }) }))}
      />
      <FilterSelect
        label={t('grouping.filterTag')}
        value={tag}
        onChange={filters.tag}
        options={tagOptions.map((tg) => ({ value: tg, label: tg }))}
      />
      <FilterSelect
        label={t('grouping.filterNode')}
        value={nodeId}
        onChange={filters.node}
        options={(nodes ?? []).map((n) => ({ value: String(n.id), label: n.name }))}
      />
      <FilterSelect
        label={t('grouping.filterStatus')}
        value={statusFilter}
        onChange={setStatusFilterParam}
        options={Object.entries(statusConfig).map(([k, v]) => ({ value: k, label: v.text }))}
      />
      <FilterSelect
        label={t('grouping.filterRole')}
        value={role}
        onChange={filters.role}
        options={['backend', 'proxy', 'universal', 'beacon'].map((value) => ({ value, label: t(`networks.role_${value}`) }))}
      />
      <FilterSelect
        label={t('grouping.filterProcess')}
        value={processType}
        onChange={filters.process}
        options={['daemon', 'direct', 'docker', 'rcon'].map((value) => ({ value, label: value }))}
      />
      {!mobile && (
        <Button variant="ghost" size="sm" onClick={resetFilters} disabled={!hasActiveFilter} className="min-w-0 text-muted-foreground">
          {t('grouping.clearFilters')}
        </Button>
      )}
    </div>
  )

  const groupTreePanel = groupManagerOpen && (
    <InstanceGroupTree
      selectedGroupId={selectedGroupId}
      onSelect={selectGroup}
      selectedIds={updating ? [] : selectedIds}
      onClear={clearSelection}
    />
  )

  return (
    <PageShell data-page="instances" className="jm-flow-page">
      <PageHeader
        className="jm-list-header @max-[26rem]:[&>div]:gap-1 @max-[26rem]:[&_h1]:text-lg @max-[26rem]:[&>div>div:last-child]:gap-1"
        title={t('instances.title')}
        help={(
          <PageHelp
            testId="instances-help"
            title={t('instances.helpTitle')}
            intro={t('instances.helpIntro')}
            sections={[
              { title: t('instances.helpKpiTitle'), body: t('instances.helpKpiBody') },
              { title: t('instances.helpStateTitle'), body: t('instances.helpStateBody') },
              { title: t('instances.helpBulkTitle'), body: t('instances.helpBulkBody') },
              { title: t('instances.helpCreateTitle'), body: t('instances.helpCreateBody') },
            ]}
          />
        )}
        actions={
          <>
            <section aria-label={t('instances.overview.title')}>
              <Popover>
                <PopoverTrigger asChild>
                  <Button variant="outline" aria-label={t('instances.overview.title')} title={t('instances.overview.title')} className="h-9 gap-1.5 px-2.5 @max-[26rem]:size-9 @max-[26rem]:p-0">
                    <Activity className="size-4" />
                    <span className="jm-extra-label hidden md:inline">{t('instances.runtimeSummary')}</span>
                  </Button>
                </PopoverTrigger>
                <PopoverContent align="end" className="max-h-[var(--radix-popover-content-available-height)] w-[min(58rem,calc(100vw-1.5rem))] overflow-auto p-0">
                  <InstanceRuntimeOverview counts={counts} instances={instances} metrics={windowMetrics} />
                </PopoverContent>
              </Popover>
            </section>
            <Button
              variant="outline"
              aria-label={t('instances.refreshList')}
              title={t('instances.refreshList')}
              disabled={isFetching || updating}
              onClick={() => { void refetch(); void refreshAggregate() }}
              className="size-9 p-0"
            >
              <RefreshCw className={cn('size-4', isFetching && 'animate-spin motion-reduce:animate-none')} />
            </Button>
            <Button
              className="h-9 gap-1.5 px-2.5 @max-[26rem]:size-9 @max-[26rem]:p-0"
              variant={groupManagerOpen ? 'secondary' : 'outline'}
              aria-label={t('instanceGroups.manage')}
              title={t('instanceGroups.manage')}
              aria-expanded={groupManagerOpen}
              onClick={() => setGroupManagerOpen((open) => !open)}
            >
              <FolderTree className="size-4" />
              <span className="jm-extra-label hidden md:inline">{t('instanceGroups.manage')}</span>
            </Button>
            <div className="flex items-stretch">
              <Button
                disabled={!access.create}
                onClick={() => navigate('/instances/new', { state: { fromInstances: location.search } })}
                className="rounded-r-none max-sm:px-2.5 @max-[26rem]:size-9 @max-[26rem]:p-0"
                aria-label={t('instances.createInstance')}
                title={t('instances.createInstance')}
              >
                <Plus className="size-4" />
                <span className="jm-create-label @max-[26rem]:hidden">{t('instances.createInstance')}</span>
              </Button>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button
                    disabled={!access.create}
                    aria-label={t('instances.moreCreateWays')}
                    title={t('instances.moreCreateWays')}
                    className="gap-1 rounded-l-none border-l border-primary-foreground/25 px-2.5 @max-[26rem]:size-9 @max-[26rem]:p-0"
                  >
                    <span className="jm-extra-label hidden md:inline">{t('instances.moreWays')}</span>
                    <ChevronDown className="size-4" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-56 [&_[role=menuitem]]:min-h-10">
                  <DropdownMenuItem onSelect={() => setShowProvision(true)}>
                    <Zap className="size-4" /> {t('provision.entry')}
                  </DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => setShowProvisionProxy(true)}>
                    <Globe className="size-4" /> {t('proxy.entry')}
                  </DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => setShowImport(true)}>
                    <HardDriveDownload className="size-4" /> {t('importServer.entry')}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </>
        }
      />

      <div role="group" aria-label={t('instances.summaryLabel')} className="jm-status-strip grid grid-cols-4 gap-2">
        {summaryStatCards.map(({ key, icon: Icon, active, label, tone, value, onClick }) => (
          <button
            key={key}
            type="button"
            aria-label={label + ' ' + value}
            aria-pressed={active}
            onClick={onClick}
            className={cn(
              'flex min-w-0 flex-col items-center justify-center gap-0.5 rounded-lg border px-1 py-1.5 transition-colors md:flex-row md:justify-start md:gap-2.5 md:px-3 md:py-2.5',
              active ? 'border-primary/60 bg-primary/5 text-primary' : 'bg-card hover:bg-accent/50',
            )}
          >
            <Icon aria-hidden className={cn('hidden size-4 shrink-0 md:block', {
              'text-status-success': tone === 'success',
              'text-muted-foreground': tone === 'neutral' && key !== 'all',
              'text-status-danger': tone === 'danger',
            })} />
            <span className="max-w-full truncate text-xs font-medium md:text-[13px]">{label}</span>
            <span className="max-w-full truncate text-base font-semibold leading-5 tabular-nums md:ml-auto md:text-lg">{value}</span>
          </button>
        ))}
      </div>

      <div className="jm-filter-panel" role="search" aria-label={t('operations.instanceSearchTools')}>
        <div className="jm-filter-row jm-instance-tools flex flex-wrap items-center gap-2">
          <div className="relative min-w-0 flex-1 basis-28 lg:max-w-sm">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              type="search"
              aria-label={t('grouping.searchLabel')}
              value={searchQuery}
              onChange={(event) => setSearchQueryFilter(event.target.value)}
              placeholder={t('grouping.searchHint')}
              className="h-10 pl-8 pr-9 md:h-9 [&::-webkit-search-cancel-button]:hidden"
            />
            {searchQuery && (
              <Button size="icon" variant="ghost" className="absolute right-0 top-1/2 size-9 -translate-y-1/2" aria-label={t('operations.clearSearch')} onClick={() => setSearchQueryFilter('')}>
                <X className="size-4" />
              </Button>
            )}
          </div>
          <div className="jm-quick-sort flex min-w-0 shrink-0 items-center gap-1">
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button size="sm" variant="outline" className="h-9 min-w-0 gap-1 @max-[26rem]:size-9 @max-[26rem]:p-0"
                  aria-label={t('grouping.quickSort')} title={t('grouping.sortBy') + ' · ' + t(`grouping.sort_${sortKey}`)}>
                  <span className="truncate @max-[26rem]:sr-only">{t(`grouping.sort_${sortKey}`)}</span>
                  <ListOrdered className="size-4 @min-[26rem]:hidden" />
                  <ChevronDown className="size-3.5 @max-[26rem]:hidden" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start">
                <DropdownMenuLabel>{t('grouping.sortBy')}</DropdownMenuLabel>
                <DropdownMenuRadioGroup value={sortKey} onValueChange={(v) => setSortKeyParam(v as InstanceSortKey)}>
                  {INSTANCE_SORT_KEYS.map((key) => (
                    <DropdownMenuRadioItem key={key} value={key}>{t(`grouping.sort_${key}`)}</DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            <Button size="icon-sm" variant="outline" aria-label={t('grouping.reverse')} className="size-9"
              title={t(sortOrder === 'asc' ? 'grouping.orderAsc' : 'grouping.orderDesc')}
              onClick={() => setSortOrderParam(sortOrder === 'asc' ? 'desc' : 'asc')}>
              {sortOrder === 'asc' ? <ArrowUpNarrowWide /> : <ArrowDownWideNarrow />}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button size="sm" variant="outline" aria-label={t('grouping.quickDisplay')}
                  title={t('grouping.groupBy')} className="hidden h-9 @3xl:inline-flex">
                  <FolderTree className="size-4" />
                  {t(`grouping.dim_${groupBy}`)}
                  <ChevronDown className="size-3.5" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start">
                <DropdownMenuLabel>{t('grouping.groupBy')}</DropdownMenuLabel>
                <DropdownMenuRadioGroup value={groupBy} onValueChange={(v) => setGroupByParam(v as GroupDimension)}>
                  {GROUP_DIMENSIONS.map((dim) => (
                    <DropdownMenuRadioItem key={dim} value={dim}>{t(`grouping.dim_${dim}`)}</DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
          <ViewToggle
            value={view}
            className="jm-view-toggle ml-auto max-lg:[&_button]:size-9"
            onChange={setViewParam}
            cardLabel={t('grouping.viewCard')}
            listLabel={t('grouping.viewList')}
          />
          {/* 筛选：面板开合 + 生效条件数徽标——徽标让「我筛过东西」无需展开即可见。 */}
          <div className="jm-filter-actions flex min-w-0 items-center gap-1.5">
            <Button
              variant={filtersOpen ? 'secondary' : 'outline'}
              className={cn('relative h-9 gap-1 px-2.5', (activeFilterCount > 0 || filtersOpen) && 'border-primary/50 text-primary')}
              title={t('grouping.filter')}
              size="sm"
              onClick={() => mobile ? setFilterDialog(true) : setFiltersCollapsed((v) => !v)}
              aria-label={t('grouping.filter')}
              aria-expanded={filtersOpen}
              aria-controls={filtersOpen ? 'instances-advanced-filters' : undefined}
            >
              <SlidersHorizontal className="size-4" />
              <span>{t('grouping.filter')}</span>
              {activeFilterCount > 0 && (
                <span className="jm-filter-badge rounded-full bg-primary/10 px-1.5 text-[11px] tabular-nums">
                  {activeFilterCount}
                </span>
              )}
            </Button>
            {/* 显示：排序 / 排序方向 / 分组维度 / 每页 / 列 / 折叠——「这份数据怎么排布」。 */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" aria-label={t('grouping.display')} title={t('grouping.display')} className="h-9 gap-1 px-2.5">
                  <Settings2 className="size-4" /> <span className="max-[350px]:hidden">{t('grouping.display')}</span>
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-56">
                <DropdownMenuLabel>{t('grouping.sortBy')}</DropdownMenuLabel>
                <DropdownMenuRadioGroup value={sortKey} onValueChange={(v) => setSortKeyParam(v as InstanceSortKey)}>
                  {INSTANCE_SORT_KEYS.map((key) => (
                    <DropdownMenuRadioItem
                      key={key}
                      value={key}
                      // 就地单选：保持菜单打开，避免「改一项就要重开一次」。
                      onSelect={(event) => event.preventDefault()}
                    >
                      {t(`grouping.sort_${key}`)}
                    </DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
                <DropdownMenuSeparator />
                <DropdownMenuLabel>{t('grouping.sortOrder')}</DropdownMenuLabel>
                <DropdownMenuRadioGroup value={sortOrder} onValueChange={(v) => setSortOrderParam(v as InstanceSortOrder)}>
                  <DropdownMenuRadioItem value="asc" onSelect={(event) => event.preventDefault()}>
                    {t('grouping.orderAsc')}
                  </DropdownMenuRadioItem>
                  <DropdownMenuRadioItem value="desc" onSelect={(event) => event.preventDefault()}>
                    {t('grouping.orderDesc')}
                  </DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
                <DropdownMenuSeparator />
                <DropdownMenuLabel>{t('grouping.groupBy')}</DropdownMenuLabel>
                <DropdownMenuRadioGroup value={groupBy} onValueChange={(v) => setGroupByParam(v as GroupDimension)}>
                  {GROUP_DIMENSIONS.map((dim) => (
                    <DropdownMenuRadioItem key={dim} value={dim} onSelect={(event) => event.preventDefault()}>
                      {t(`grouping.dim_${dim}`)}
                    </DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
                <DropdownMenuSeparator />
                <DropdownMenuLabel>{t('grouping.pageSize')}</DropdownMenuLabel>
                <DropdownMenuRadioGroup value={String(pageSize)} onValueChange={setPageSizeParam}>
                  {INSTANCE_PAGE_SIZES.map((size) => (
                    <DropdownMenuRadioItem
                      key={size}
                      value={String(size)}
                      onSelect={(event) => event.preventDefault()}
                    >
                      {t('grouping.pageSizeValue', { count: size })}
                    </DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
                {/* 列设置只对列表视图有意义：卡片没有「列」这一维度，在卡片视图下显示
                    这个入口等于给一个点了没反应（或只影响切回列表后的样子）的控件。 */}
                {view === 'list' && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuLabel>{t('instances.columnsLabel')}</DropdownMenuLabel>
                    {INSTANCE_OPTIONAL_COLUMNS.map((column) => (
                      <DropdownMenuCheckboxItem
                        key={column}
                        checked={visibleColumns.has(column)}
                        onCheckedChange={() => toggleColumn(column)}
                        onSelect={(event) => event.preventDefault()}
                      >
                        {t(COLUMN_LABEL_KEY[column])}
                      </DropdownMenuCheckboxItem>
                    ))}
                    <DropdownMenuItem onSelect={() => {
                      setColumnOrder([...DEFAULT_COLUMN_ORDER])
                      writeStoredColumnOrder(DEFAULT_COLUMN_ORDER)
                    }}>
                      {t('grouping.resetOrder')}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={resetAllColumnWidths}>
                      {t('instances.resetColumnWidths', '重置列宽')}
                    </DropdownMenuItem>
                  </>
                )}
                {/* 折叠控制只在有分组头时才有意义（平铺视图无处可折叠）。 */}
                {groupBy !== 'none' && groupBy !== 'region' && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem onSelect={() => setAllCollapsed(true, allCollapsibleGroupKeys)}>
                      {t('grouping.collapseAll')}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      disabled={collapsedGroups.size === 0}
                      onSelect={() => setAllCollapsed(false, [])}
                    >
                      {t('grouping.expandAll')}
                    </DropdownMenuItem>
                    {groupBy === 'groupTree' && canGroup && (
                      <DropdownMenuItem onSelect={() => setMembershipOpen(true)}>
                        <FolderTree className="size-4" /> {t('instanceGroups.manage')}
                      </DropdownMenuItem>
                    )}
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
            {/* 视图：只放保存的快照（整串 search + 列集合），与「显示」菜单分工明确。 */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="sm" aria-label={t('instances.viewsLabel')} title={t('instances.viewsLabel')} className="h-9 gap-1 px-2.5">
                  <Bookmark className="size-4" /> <span className="max-[350px]:hidden">{t('instances.viewsLabel')}</span>
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-56">
                <DropdownMenuLabel>{t('instances.viewsSaved')}</DropdownMenuLabel>
                {savedViews.length === 0 ? (
                  <DropdownMenuItem disabled>{t('instances.viewsEmpty')}</DropdownMenuItem>
                ) : (
                  savedViews.map((view) => (
                    <DropdownMenuItem key={view.name} onSelect={() => applySavedView(view)}>
                      <span className="min-w-0 flex-1 truncate">{view.name}</span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t('instances.viewDelete', { name: view.name })}
                        title={t('instances.viewDelete', { name: view.name })}
                        // 菜单项内的次级动作：按下不得触发 Radix 的项选择，故阻止冒泡链。
                        onPointerDown={(event) => event.stopPropagation()}
                        onClick={(event) => {
                          event.stopPropagation()
                          deleteSavedView(view.name)
                        }}
                        className="text-muted-foreground/70 hover:text-destructive"
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </DropdownMenuItem>
                  ))
                )}
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  onSelect={() => {
                    setViewNameDraft('')
                    setSaveViewOpen(true)
                  }}
                >
                  <Plus className="size-4" /> {t('instances.saveView')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>
        {!mobile && filtersOpen && advancedFilters}
        {mobile && filterDialog && (
          <Dialog open onOpenChange={setFilterDialog}>
            <DialogContent className={scrollableDialogContentClass}>
              <DialogHeader><DialogTitle>{t('grouping.filter')}</DialogTitle></DialogHeader>
              <ScrollableDialogBody>{advancedFilters}</ScrollableDialogBody>
              <DialogFooter>
                <Button variant="outline" onClick={resetFilters}>{t('grouping.clearFilters')}</Button>
                <Button onClick={() => setFilterDialog(false)}>{t('instances.showResults')}</Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        )}
        {(selectedGroupId != null || (!filtersOpen && hasActiveFilter)) && (
          <div className={cn('flex min-w-0 items-center gap-2 text-xs', !activeFilterCount && 'jm-clear-only-search')}>
            {selectedGroupId != null && (
              <Button variant="secondary" size="sm" className="h-7 min-w-0 gap-1 text-xs text-primary"
                aria-label={t('grouping.clearGroup')} onClick={() => selectGroup(null)}>
                <FolderTree className="size-3.5" />
                <span className="truncate">{selectedGroup?.name ?? '#' + instanceGroupId}</span>
                <span className="text-muted-foreground">{t('grouping.subtree')}</span>
                <X className="size-3" />
              </Button>
            )}
            {!filtersOpen && hasActiveFilter && (
              <Button variant="ghost" size="sm" onClick={resetFilters} className="ml-auto h-7 text-xs text-muted-foreground">
                {t('grouping.clearFilters')}
              </Button>
            )}
          </div>
        )}
      </div>

      <Suspense fallback={<span role="status" className="sr-only">{t('common.loading')}</span>}>
        {membershipOpen && canGroup && (
          <Dialog open onOpenChange={setMembershipOpen}>
            <DialogContent className="flex h-[90dvh] max-h-[90dvh] min-w-0 flex-col gap-2 overflow-y-auto p-3 sm:max-w-6xl" onOpenAutoFocus={event => event.preventDefault()}>
              <DialogHeader className="shrink-0 px-1 py-1"><DialogTitle>{t('instanceGroups.manage')}</DialogTitle></DialogHeader>
              <InstanceGroupManager />
            </DialogContent>
          </Dialog>
        )}
        {showProvision && <ProvisionServerDialog open initialNodeId={selectedNodeId ?? undefined} onClose={() => setShowProvision(false)} />}
        {showProvisionProxy && <ProvisionProxyDialog open initialNodeId={selectedNodeId ?? undefined} onClose={() => setShowProvisionProxy(false)} />}
        {showImport && <ImportServerWizard open initialNodeId={selectedNodeId ?? undefined} onClose={() => setShowImport(false)} />}
        {manageProxy && (
          <ProxyRegistrationsDialog proxyId={manageProxy.id} proxyName={manageProxy.name} onClose={() => setManageProxy(null)} />
        )}
        {cloneTarget && (
          <CloneInstanceDialog sourceId={cloneTarget.id} sourceName={cloneTarget.name} onClose={() => setCloneTarget(null)} />
        )}
        {editConfigTarget && (
          <EditInstanceConfigDialog
            instanceId={editConfigTarget.id}
            instanceName={editConfigTarget.name}
            serverPort={editConfigTarget.type === 'minecraft_java' && editConfigTarget.role !== 'beacon' ? editConfigTarget.serverPort : undefined}
            portEditable={editConfigTarget.status === 'STOPPED' && !editConfigTarget.pid && !editConfigTarget.runtimeDriftPid && !isProvisioningInstance(editConfigTarget)}
            nodeId={editConfigTarget.nodeId}
            jdkId={editConfigTarget.jdkId ?? 0}
            startCommand={editConfigTarget.startCommand}
            autoRestart={editConfigTarget.autoRestart}
            consoleEncoding={editConfigTarget.consoleEncoding}
            onClose={() => setEditConfigTarget(null)}
          />
        )}
        {tagsTarget && (
          <InstanceTagsDialog
            instanceId={tagsTarget.id}
            instanceName={tagsTarget.name}
            tags={tagsTarget.tags}
            labels={tagsTarget.labels}
            onClose={() => setTagsTarget(null)}
          />
        )}
        {limitsTarget && (
          <EditInstanceLimitsDialog
            instanceId={limitsTarget.id}
            instanceName={limitsTarget.name}
            processType={limitsTarget.processType}
            cpuLimit={limitsTarget.cpuLimit}
            memLimitMb={limitsTarget.memLimitMb}
            diskLimitMb={limitsTarget.diskLimitMb}
            onClose={() => setLimitsTarget(null)}
          />
        )}
      </Suspense>

      {narrow && groupManagerOpen && (
        <Dialog open onOpenChange={setGroupManagerOpen}>
          <DialogContent className="flex h-[min(86dvh,38rem)] min-h-0 flex-col p-3 pt-10" onOpenAutoFocus={event => event.preventDefault()}>
            <DialogHeader className="sr-only"><DialogTitle>{t('instanceGroups.manage')}</DialogTitle></DialogHeader>
            {groupTreePanel}
          </DialogContent>
        </Dialog>
      )}
      <div className="flex min-h-60 min-w-0 flex-1 gap-2">
        {!narrow && groupManagerOpen && (
          <aside className="sticky top-0 h-[min(78dvh,50rem)] w-64 shrink-0 self-start rounded-lg border bg-card p-2">
            {groupTreePanel}
          </aside>
        )}
      {isError ? (
        <div role="alert" className="flex min-h-40 flex-1 flex-col items-center justify-center gap-3 text-sm">
          <p>{t('instances.loadFailed')}</p>
          <Button variant="outline" onClick={() => void refetch()}>{t('common.retry')}</Button>
        </div>
      ) : isLoading && instances.length === 0 ? (
        <div className="min-w-0 flex-1 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2 px-1">
            <Skeleton className="h-4 w-40" />
            <Skeleton className="h-8 w-24" />
          </div>
          <DataPanelSkeleton rows={12} />
        </div>
      ) : (
        <div
          className="jm-result-body flex-1 inert:opacity-60"
          ref={measureList}
          aria-busy={updating || isFetching} inert={updating}
          onDragStartCapture={(event) => {
            if (!groupManagerOpen || narrow || !canGroup || !(event.target instanceof Element)) return
            const id = Number(event.target.closest('[data-instance-id]')?.getAttribute('data-instance-id'))
            if (!id) return
            event.dataTransfer.effectAllowed = 'copy'
            event.dataTransfer.setData(INSTANCE_DND_MIME, JSON.stringify(selectedIdSet.has(id) ? selectedIds : [id]))
          }}
        >
          <ListActionBar
            storageKey={scrollStorageKey}
            page={page}
            pageSize={pageSize}
            total={totalCount}
            disabled={isFetching}
            onPage={next => updateUrl({ page: String(next) })}
            selectPage={view === 'card' && (
              <label className="jm-select-page">
                <Checkbox
                  checked={allSelected || (selectedIds.length > 0 ? 'indeterminate' : false)}
                  onCheckedChange={toggleAll}
                  disabled={!visibleCount || updating}
                  aria-label={selectAllLabel}
                />
                {!selectedIds.length && <span>{t('instances.selectPage')}</span>}
              </label>
            )}
          >
            {access.operate && selectedInstances.length > 0 && (
              <InstanceBatchBar
                compact={mobile || compact}
                selected={selectedInstances}
                onClear={clearSelection}
                onRetainFailed={setSelectedIds}
                onInvert={invertAll}
              />
            )}
          </ListActionBar>
          {view === 'card' ? (
            <div className="min-w-0">
              <VirtualizedGroupedCardView
                // 卡片视图与表格视图共用同一行模型（buildInstanceTreeRows）：折叠、大区/小区两级、
                // 多级分组树的展开/收起行为由构造一致，不再各写一套分段逻辑。
                rows={treeRows}
                // 分页后「总数」= 当前页行数：虚拟滚动的高度模型必须与实际行数一致，
                // 否则会按 1200 条算出行盒、而只有 50 条内容，表现为大片空白或整片骨架屏。
                totalCount={treeRows.length}
                loadedCount={instances.length}
                onNeedMore={() => {}}
                onToggleCollapse={toggleGroupCollapsed}
                nodeName={nodeName}
                buildMenu={buildMenu}
                onOpenInstance={openInstance}
                emptyLabel={hasActiveFilter ? t('grouping.noMatch') : t('instances.empty')}
                renderCard={(args) => (
                  <InstanceWorktableCard
                    {...args}
                    nodeHost={nodeHostById.get(args.inst.nodeId)}
                    /*
                      卡片视图的启停/右键：与列表视图走完全相同的页面级流程。
                      此前卡片自己 useStartInstance().mutate()，绕过了二次确认——
                      同一台实例在列表里会确认、在卡片里一点就停，安全语义不一致。
                    */
                    onAdoptRuntime={() => requestAdoption(args.inst)}
                    onRebuild={access.rebuild ? () => setOperation({ inst: args.inst, op: 'rebuild' }) : undefined}
                    onManageProxy={() => setManageProxy({ id: args.inst.id, name: args.inst.name })}
                    selecting={selectedIds.length > 0}
                    onStart={() => setOperation({ inst: args.inst, op: 'start' })}
                    onStop={() => setOperation({ inst: args.inst, op: 'stop' })}
                    onRestart={() => setOperation({ inst: args.inst, op: 'restart' })}
                    onContextMenu={(card, x, y) => setContextMenu({ inst: card, x, y })}
                    selected={selectedIdSet.has(args.inst.id)}
                    onToggleSelect={({ shiftKey }) => toggle(args.inst.id, shiftKey)}
                    access={access}
                    draggable={canGroup && groupManagerOpen && !narrow}
                    /* 身份徽章开关跟随列设置：卡片与表格展示同一组信息，用户关掉的列在卡片里也不显示。 */
                    showType={visibleColumns.has('type')}
                    showRole={visibleColumns.has('role')}
                    showTags={visibleColumns.has('tags')}
                  />
                )}
              />
              <InstancePaginationBar
                loaded={instances.length}
                total={totalCount}
                page={page}
                pageSize={pageSize}
                isFetching={isFetching}
                onPageChange={(next) => updateUrl({ page: String(next) })}
              />
            </div>
          ) : (
            <PaginatedInstanceTable
              availableWidth={listWidth}
              compact={compact}
              instances={instances}
              total={totalCount}
              page={page}
              pageSize={pageSize}
              isFetching={isFetching}
              onPageChange={(next) => updateUrl({ page: String(next) })}
              visibleColumns={visibleColumns}
              columnOrder={columnOrder}
              columnWidths={columnWidths}
              treeRows={groupBy === 'none' ? undefined : treeRows}
              renderGroupRow={(row) => (
                <TableRow
                  key={row.key}
                  data-testid="instances-group-row"
                  data-group-depth={row.depth}
                  data-collapsed={row.collapsed ? 'true' : 'false'}
                  className="border-b bg-muted/40"
                >
                  <TableCell colSpan={columnCount} className="px-4 py-1.5">
                    <InstanceGroupHeaderContent
                      label={row.label}
                      depth={row.depth}
                      count={row.count}
                      health={row.health}
                      collapsed={row.collapsed}
                      onToggle={() => toggleGroupCollapsed(row.collapseKey)}
                    />
                  </TableCell>
                </TableRow>
              )}
              header={
                <InstanceTableHeader
                  compact={compact}
                  t={t}
                  allSelected={allSelected || (selectedIds.length > 0 ? 'indeterminate' : false)}
                  onToggleAll={toggleAll}
                  sortKey={sortKey}
                  sortOrder={sortOrder}
                  onSort={setTableSortParam}
                  selectAllLabel={selectAllLabel}
                  visibleColumns={visibleColumns}
                  columnOrder={columnOrder}
                  onReorderColumn={reorderColumn}
                  onColumnResize={compact ? undefined : resizeColumn}
                  onColumnResizeEnd={commitColumnWidths}
                  onResetColumnWidth={resetColumnWidth}
                />
              }
              renderRow={renderRow}
              emptyLabel={hasActiveFilter ? t('grouping.noMatch') : t('instances.empty')}
            />
          )}
          {/* 健康度悬浮面板：**全表单例**（全表只渲染这一个，与行数无关）。 */}
          <InstanceHealthHoverLayer />
          {/*
            实例行右键菜单：同样**全表单例**。动作集合由 buildContextMenuActions 生成，
            与「⋯」下拉菜单共用同一批 mutation / 弹窗目标——两处入口不会各写一套判据。
          */}
          {contextMenu && contextInstance && (
            <InstanceContextMenu
              inst={contextInstance}
              position={{ x: contextMenu.x, y: contextMenu.y }}
              actions={buildContextMenuActions({
                ...menuProps(contextInstance),
                t: (key, fallback, opts) => t(key, { defaultValue: fallback, ...opts }),
              })}
              onClose={() => setContextMenu(null)}
            />
          )}
        </div>
      )}

      </div>
      {/* 保存视图：命名后落 jm.instances.views（同名覆盖）。 */}
      {saveViewOpen && (
        <Dialog open onOpenChange={setSaveViewOpen}>
          <DialogContent className="sm:max-w-sm">
            <DialogHeader>
              <DialogTitle>{t('instances.saveViewTitle')}</DialogTitle>
            </DialogHeader>
            <Input
              value={viewNameDraft}
              onChange={(event) => setViewNameDraft(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === 'Enter') saveCurrentView()
              }}
              placeholder={t('instances.viewNamePlaceholder')}
              aria-label={t('instances.viewNamePlaceholder')}
            />
            <DialogFooter>
              <Button variant="outline" onClick={() => setSaveViewOpen(false)}>
                {t('common.cancel', { defaultValue: '取消' })}
              </Button>
              <Button disabled={!viewNameDraft.trim()} onClick={saveCurrentView}>
                {t('common.save', { defaultValue: '保存' })}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}

      {operation && operationRequest && (
        <InstanceOperationConfirm
          target={operation}
          current={updating || isError ? undefined : instances.find((inst) => inst.id === operation.inst.id)}
          allowed={access[operation.op]}
          pending={operationRequest.isPending || !!lifecyclePending.get(operation.inst.id)?.busy}
          onConfirm={() => {
            const id = operation.inst.id
            if (operationRequest.isPending || !access[operation.op] || lifecyclePending.get(id)?.busy) return
            if (operation.op === 'delete' || operation.op === 'kill' || operation.op === 'rebuild') {
              operationRequest.mutate(id, { onSuccess: () => setOperation(null) })
            } else {
              operationRequest.mutate(id)
              setOperation(null)
            }
          }}
          onCancel={() => { if (!operationRequest.isPending) setOperation(null) }}
        />
      )}

      {/* 接管运行态二次确认：会给该服造成一次真实重启，故与强杀同款二次确认。 */}
      {adoptTarget && (
        <DangerConfirm
          open
          title={t('serverConsole.runtimeDriftAdoptTitle', { name: adoptTarget?.name ?? '' })}
          description={t('serverConsole.runtimeDriftAdoptDesc', { pid: adoptTarget?.pid ?? 0 })}
          confirmLabel={t('serverConsole.runtimeDriftAdopt')}
          scope="group"
          pending={adopt.isPending}
          onConfirm={() => {
            if (adopt.isPending || !access.operate) return
            const current = instances.find(item => item.id === adoptTarget.id)
            if (updating || isError || !current || current.name !== adoptTarget.name || current.importState || isProvisioningInstance(current)
              || current.nodeId !== adoptTarget.nodeId || current.uuid !== adoptTarget.uuid || current.status !== adoptTarget.status
              || !['STOPPED', 'CRASHED'].includes(current.status) || lifecyclePending.get(current.id)?.busy
              || runtimeDriftOf(current)?.pid !== adoptTarget.pid) {
              setAdoptTarget(null)
              void refetch()
              return
            }
            adopt.mutate(adoptTarget.id, { onSettled: () => setAdoptTarget(null) })
          }}
          onCancel={() => { if (!adopt.isPending) setAdoptTarget(null) }}
        />
      )}
    </PageShell>
  )
}


