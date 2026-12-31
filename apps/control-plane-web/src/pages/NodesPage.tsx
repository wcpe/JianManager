import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { usePageContext } from '@/lib/assistant/page-context'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Server } from 'lucide-react'
import { usePermissionsStore } from '@/stores/permissions'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import NodeListToolbar from '@/components/views/nodes/NodeListToolbar'
import { ListActionBar } from '@/components/views/common/ListActionBar'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { NodeBatchBar, type NodeBatchAction } from '@/components/views/nodes/NodeBatchBar'
import { useNodes, useSetNodeMaintenance, useDrainNode, useDeleteNode, useArchivedNodes, usePurgeArchivedNode, useNodeStartupProgress, type NodeInfo, type ArchivedNode } from '@/api/nodes'
import type { NodeDeleteBlockedInstance } from '@/api/nodes'
import { useInstanceAggregate, useInstanceSearch } from '@/api/instances'
import { useNodeProxy, useUpdateNodeProxy } from '@/api/nodes'
import { useArtifactCache, useSetArtifactCacheCap } from '@/api/nodeRuntime'
import { describeCap } from '@/lib/artifacts/artifact-cache'
import { useNodeProbeVersion, useServerProbeCatalog, useSetNodeProbeVersion } from '@/api/artifactVersions'
import { useAuditLogs } from '@/api/audit'
import { parseTags } from '@/lib/instances/instance-grouping'
import { hasRuntimeDrift } from '@/lib/runtime-assets/runtime-drift'
import {
  useMetricSeries,
  useMetricSeriesBatch,
  useProcessTop,
  useManagedProcessDetail,
  useManagedProcessAction,
  type ProcessTopItem,
} from '@/api/metrics'
import type { ManagedProcessAction } from '@/lib/console/managed-process'
import { Panel } from '@jianmanager/ui/components/panel'
import { CardsGrid, DataPanelSkeleton, PageShell } from '@jianmanager/ui/components/layout'
import { type ChartSeries } from '@jianmanager/ui'
import { summarizeNodes } from '@/lib/nodes/node-summary'
import {
  filterNodes,
  resolveSelectedNode,
  type NodeStatusFilter,
} from '@/lib/nodes/node-list'
import { cn } from '@jianmanager/ui'

import NodePortsTab from '@/components/nodes/NodePortsTab'
import NodeRuntimeWorkspace from '@/components/nodes/NodeRuntimeWorkspace'
import { readRuntimeSub, type RuntimeSub } from '@/lib/nodes/runtime-sub'
import {
  NodeProcessPanel,
  NodeProcessDetailDialog,
  type ProcessSort,
  type ProcessInstanceRef,
} from '@/components/views/nodes/NodeProcessPanel'
import NodeArtifactCacheTab from '@/components/nodes/NodeArtifactCacheTab'
import NodeProxyTab from '@/components/nodes/NodeProxyTab'
import NodeProbeVersionTab from '@/components/nodes/NodeProbeVersionTab'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import AddNodeDialogContainer from '@/components/nodes/AddNodeDialogContainer'
import DiagnosticsLogDialog from '@/components/logs/DiagnosticsLogDialog'
import { Button } from '@jianmanager/ui/components/button'
import { BlockedByInstancesDialog } from '@/components/views/nodes/BlockedByInstancesDialog'
import { ArchivedNodeList, NodeActionsMenu, NodeCard } from '@/components/views/nodes/NodeListParts'
import { NodePaginationBar } from '@/components/views/nodes/NodeTable'
import { NodeOverviewSection } from '@/components/views/nodes/NodeOverviewSection'
import { NodeInstanceList, type NodeInstanceUsage } from '@/components/views/nodes/NodeInstanceList'
import { NodeTable, type NodeSortKey, type NodeSortOrder } from '@/components/views/nodes/NodeTable'
import { NodeSelector } from '@/components/views/nodes/NodeSelector'
import { NodeConfigSection } from '@/components/views/nodes/NodeConfigSection'
import { useListSearch } from '@/lib/hooks/use-list-search'
import { useDynamicPageSize } from '@/lib/hooks/use-dynamic-page-size'
import {
  NODE_TABLE_ROW_HEIGHT,
  applyNodeColumnMove,
  clampNodeColumnWidth,
  readStoredNodeColumnWidths,
  readStoredNodeOrder,
  writeStoredNodeColumnWidths,
  writeStoredNodeOrder,
  type NodeColumnKey,
  type NodeColumnWidths,
} from '@/lib/nodes/node-columns'
import { ArchivedNodeDetailPane } from '@/components/views/nodes/ArchivedNodeDetailPane'
import { NodeStartupProgressPanel } from '@/components/views/nodes/NodeStartupProgressPanel'
import { COMPARE_TARGET_CAP, NodeInstanceCompare, NodeMonitorCharts, useNodeMetricRange } from '@/components/views/nodes/NodeCharts'
import { DETAIL_TABS, NodeDetailPane } from '@/components/views/nodes/NodeDetailPane'
import type { DetailTab } from '@/components/views/nodes/NodeDetailPane'


/** 待二次确认的危险节点操作。 */
type PendingAction = { kind: 'drain' | 'delete'; node: NodeInfo }

/** 节点下线被实例守卫 409 拒绝的上下文：节点 + 名下实例清单。 */
type DeleteConflict = { node: NodeInfo; instances: NodeDeleteBlockedInstance[] }

/** 归档清理被实例守卫 409 拒绝的上下文。 */
type PurgeConflict = { node: ArchivedNode; instances: NodeDeleteBlockedInstance[] }

/** 页面级视图：活跃 | 归档（URL `?view=` 可寻址，默认 active）。 */
type NodesView = 'active' | 'archive'

function readNodesView(searchParams: URLSearchParams): NodesView {
  return searchParams.get('view') === 'archive' ? 'archive' : 'active'
}

/** 
 * 列表 / 卡片两种呈现方式（用户可切换，选择持久化）。
 *
 * 【为什么参数叫 layout 而不是 view】`?view=` 已被「活跃 / 归档」占用。
 * 两个语义挤在一个参数里，将来加第三种（如「按机房」）就会互相覆盖。
 */
type NodesLayout = 'list' | 'card'

const NODES_LAYOUT_KEY = 'jm.nodes.layout'

function readNodesLayout(searchParams: URLSearchParams): NodesLayout {
  const fromUrl = searchParams.get('layout')
  if (fromUrl === 'card' || fromUrl === 'list') return fromUrl
  try {
    const stored = localStorage.getItem(NODES_LAYOUT_KEY)
    if (stored === 'card' || stored === 'list') return stored
  } catch {
    /* 无存储能力时用默认值 */
  }
  // 默认使用卡片；列表通过 URL 显式选择，便于深链和保留用户选择。
  return 'card'
}


/** 从 URL `?tab=` 解析激活分段（可寻址；非法值回退默认 overview）。 */
function readDetailTab(searchParams: URLSearchParams): DetailTab {
  const tab = searchParams.get('tab')
  if (tab === 'jdk') return 'runtime' // 旧链接兼容：tab=jdk → 运行时
  return DETAIL_TABS.includes(tab as DetailTab) ? (tab as DetailTab) : 'overview'
}

export default function NodesPage() {
  const { t } = useTranslation()
  // 选中节点与激活分段均入 URL（可寻址）：`?node=<id>` 深链（命令面板跳转携带）、
  // `?tab=<DetailTab>` 激活分段（默认 overview 省略）；`?view=active|archive` 页面视图。
  const [searchParams, setSearchParams] = useSearchParams()
  const latestSearch = useListSearch()
  const navigate = useNavigate()
  const canManage = usePermissionsStore(state => state.hasPerm('node.manage'))
  const canCreate = usePermissionsStore(state => state.hasPerm('instance.create'))
  const [compact, setCompact] = useState(() => window.matchMedia?.('(max-width: 959px)').matches ?? false)
  useEffect(() => {
    const media = window.matchMedia?.('(max-width: 959px)')
    if (!media) return
    const changed = () => setCompact(media.matches)
    media.addEventListener?.('change', changed)
    return () => media.removeEventListener?.('change', changed)
  }, [])
  const view = readNodesView(searchParams)
  const isArchive = view === 'archive'
  /** 切换活跃 / 归档；同时清掉页码与选中，避免带着活跃节点的 page/id 进归档视图。 */
  const setView = (next: NodesView) => {
    const params = latestSearch()
    if (next === 'archive') params.set('view', 'archive')
    else params.delete('view')
    params.delete('page')
    params.delete('node')
    params.delete('tab')
    params.delete('sub')
    params.delete('q')
    params.delete('status')
    setQuery('')
    setSearchParams(params, { replace: true })
  }

  // 页面上报（§5.1）：`?node=<id>` 深链即「正在看哪个节点」，可直接派生。
  // 只发类型化引用，不发节点名/凭证（名称由后端按权限回填）。
  const contextNodeId = searchParams.get('node')
  usePageContext(
    useMemo(
      () => ({
        pageKey: 'nodes',
        ...(view ? { tab: view } : {}),
        ...(contextNodeId ? { entities: [{ type: 'node' as const, id: contextNodeId }] } : {}),
      }),
      [contextNodeId, view],
    ),
  )
  const { data: nodes, isLoading, isFetching: fetchingNodes, isError: nodesError, refetch: refetchNodes } = useNodes({
    refetchInterval: 30_000,
    enabled: !isArchive,
  })
  const { data: archivedNodes, isLoading: archivedLoading, isFetching: fetchingArchive, isError: archivedError, refetch: refetchArchived } = useArchivedNodes({
    enabled: isArchive,
  })
  // 正在启动的 Worker 进度。单独取数——它们尚未注册，不在 nodes 列表里。
  // 归档视图不取（归档页与「谁正在启动」无关，多一个轮询没意义）。
  const { data: startupProgress, isLoading: startupLoading } = useNodeStartupProgress({ enabled: !isArchive })
  // 各节点实例数走服务端聚合：byNode 每节点计数已在服务端算好，
  // 本页不再全量拉取实例再前端归并。
  //
  // 归档视图用不到实例数（归档列表只显示名称/主机/下线时间），故按视图门控取数：
  // 原先无条件请求，切到「归档」仍照发一次 /instances/aggregate。
  const { data: aggregate, refetch: refreshAggregate } = useInstanceAggregate(undefined, !isArchive)

  const selectedId = (() => {
    const n = Number(searchParams.get('node'))
    return Number.isSafeInteger(n) && n > 0 ? n : null
  })()
  const tab = readDetailTab(searchParams)
  const detailRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (selectedId === null) return
    // 从列表底部进入节点时，不能沿用列表滚动位置把详情标题滚出屏幕。
    const viewport = detailRef.current?.closest<HTMLElement>('[data-workspace-scroll]')
    if (viewport) viewport.scrollTop = 0
  }, [selectedId, tab])
  const [query, setQuery] = useState(() => searchParams.get('q') ?? '')
  useEffect(() => {
    let cancelled = false
    queueMicrotask(() => { if (!cancelled) setQuery(latestSearch().get('q') ?? '') })
    return () => { cancelled = true }
  }, [latestSearch])
  const setSearch = (next: string) => {
    setQuery(next)
    const params = latestSearch()
    if (next) params.set('q', next)
    else params.delete('q')
    params.delete('page')
    setSearchParams(params, { replace: true })
  }
  const returnToList = () => {
    const params = latestSearch()
    for (const key of ['node', 'tab', 'sub']) params.delete(key)
    setSearchParams(params, { replace: true })
  }
  const [problems, setProblems] = useState<string[]>([])
  const [pending, setPending] = useState<PendingAction | null>(null)
  // 进程日志诊断抽屉的目标节点：null = 未打开。
  // 与「日志中心」严格分开：这里只看该 Worker 进程自身最近几行，不做检索。
  const [diagnosticsNode, setDiagnosticsNode] = useState<NodeInfo | null>(null)
  // 下线被实例守卫 409 拒绝 → 清单模态；离线节点走强制下线需再过一道输入名称确认。
  const [conflict, setConflict] = useState<DeleteConflict | null>(null)
  const [forcePending, setForcePending] = useState<DeleteConflict | null>(null)
  // 归档清理确认 / 实例守卫 / force 确认。
  const [purgeTarget, setPurgeTarget] = useState<ArchivedNode | null>(null)
  const [purgeConflict, setPurgeConflict] = useState<PurgeConflict | null>(null)
  const [forcePurgePending, setForcePurgePending] = useState<PurgeConflict | null>(null)
  const [addOpen, setAddOpen] = useState(false)

  // 选中节点写入 URL（保留当前 tab/view 等其它参数）。
  const setSelectedId = (id: number) => {
    const next = latestSearch()
    next.set('node', String(id))
    setSearchParams(next)
  }
  // 切换激活分段写入 URL（默认 overview 省略，保持链接简洁）。
  const setTab = (next: DetailTab) => {
    const params = latestSearch()
    if (next === 'overview') params.delete('tab')
    else params.set('tab', next)
    // 切走 runtime 时清掉 sub：否则下次回来会带着上一次的二级位置，
    // 用户以为「怎么一进来就在日志页」。同页签内切 sub 才保留。
    if (next !== 'runtime') params.delete('sub')
    setSearchParams(params)
  }
  /*
    运行时的二级位置（`?sub=`）。它是**页签内的第三层**，所以只在 tab=runtime 时有意义；
    入 URL 是为了可深链——日志页的「发起回灌」、站内信的跳转都要能落到具体某一段。
  */
  const runtimeSub = readRuntimeSub(searchParams.get('sub'))
  const setRuntimeSub = (next: RuntimeSub) => {
    const params = latestSearch()
    // 缺省子段（inventory）不写进 URL，保持链接简洁（与 tab 的处理一致）。
    if (next === 'inventory') params.delete('sub')
    else params.set('sub', next)
    setSearchParams(params)
  }
  const setMaintenance = useSetNodeMaintenance()
  const drain = useDrainNode()
  const del = useDeleteNode()
  const purge = usePurgeArchivedNode()

  // 集群汇总：在线/离线/维护计数 + 在线节点资源水位均值。
  const summary = useMemo(() => summarizeNodes(nodes ?? []), [nodes])
  // 各节点实例数（服务端聚合 byNode，列表/详情共用）。
  const instanceCountByNode = useMemo(() => {
    const map = new Map<number, number>()
    for (const { nodeId, count } of aggregate?.byNode ?? []) map.set(nodeId, count)
    return map
  }, [aggregate])

  const layout = readNodesLayout(searchParams)

  /** 
   * 列顺序（表头拖拽换位，用户要求「表头参考服务器列表可以拖拽」）。
   * 与实例页同一套实现（lib/shared/column-order），但列定义独立（jm.nodes.columnOrder）。
   */
  const [columnOrder, setColumnOrder] = useState<NodeColumnKey[]>(readStoredNodeOrder)
  const [columnWidths, setColumnWidths] = useState<NodeColumnWidths>(readStoredNodeColumnWidths)
  const columnWidthsRef = useRef(columnWidths)
  const reorderColumn = (from: NodeColumnKey, to: NodeColumnKey) => {
    setColumnOrder((prev) => {
      const next = applyNodeColumnMove(prev, from, to)
      writeStoredNodeOrder(next)
      return next
    })
  }

  const resizeColumn = (key: NodeColumnKey, width: number) => {
    setColumnWidths((prev) => {
      const next = { ...prev, [key]: clampNodeColumnWidth(key, width) }
      columnWidthsRef.current = next
      return next
    })
  }
  const commitColumnWidths = () => writeStoredNodeColumnWidths(columnWidthsRef.current)
  const resetColumnWidth = (key: NodeColumnKey) => {
    setColumnWidths((prev) => {
      const next = { ...prev }
      delete next[key]
      columnWidthsRef.current = next
      writeStoredNodeColumnWidths(next)
      return next
    })
  }

  /** 
   * 分页（用户要求「底部分页」）。走 URL，与服务器页同款语义：可分享、刷新保持。
   * 节点数量通常很少，但「分页」保证了节点规模上来后不会一次性铺满整页。
   */
  /** 
   * 状态筛选（用户提出）。走 URL 与其他筛选保持一致：可分享、刷新保持。
   * 与搜索词是 AND 关系（见 filterNodes）。
   */
  const rawStatus = searchParams.get('status')
  const statusFilter: NodeStatusFilter = rawStatus === 'online' || rawStatus === 'offline' || rawStatus === 'maintenance' ? rawStatus : 'all'
  const setStatusFilter = (next: NodeStatusFilter) => {
    const params = latestSearch()
    if (next === 'all') params.delete('status')
    else params.set('status', next)
    // 换筛选后回到第 1 页：否则可能停在一个已不存在于新结果集的页码上。
    params.delete('page')
    setSearchParams(params, { replace: true })
  }

  // 自动条数取工作区视口，而非会随行数增大的表格。两种视图保持同一个选择范围。
  const [viewport, setViewport] = useState<HTMLElement | null>(null)
  const connectList = useCallback((el: HTMLDivElement | null) => {
    setViewport(el?.closest<HTMLElement>('[data-workspace-scroll]') ?? null)
  }, [])
  const dynamicPageSize = useDynamicPageSize({
    container: viewport,
    rowHeight: compact ? 60 : NODE_TABLE_ROW_HEIGHT,
    headerHeight: 36,
    footerHeight: 0,
    min: 12,
  })
  const rawSize = Number(searchParams.get('size'))
  const sizeParam = Number.isSafeInteger(rawSize) && rawSize > 0 && rawSize <= 100 ? rawSize : 0
  /*
    每页条数：URL 的 `size` 优先，缺省走「按可视行数自动」。
    手动选大小后写进 URL（可分享），选回「自动」即清掉参数——两条路径共用同一份派生逻辑。
  */
  const pageSize = sizeParam || dynamicPageSize
  const changePageSize = (size: number | null) => {
    const params = latestSearch()
    if (size === null) params.delete('size')
    else params.set('size', String(size))
    params.delete('page')
    setSearchParams(params, { replace: true })
  }
  const rawPage = Number(searchParams.get('page'))
  const page = Number.isSafeInteger(rawPage) && rawPage > 0 ? rawPage : 1
  const setPage = (next: number) => {
    const params = latestSearch()
    params.set('page', String(next))
    setSearchParams(params, { replace: true })
  }

  /** 
   * 排序状态（用户可点表头切换）。
   *
   * 走 URL（`?sort=&order=`）而不是组件 state：与服务器页一致，链接可分享、刷新不丢。
   * 只对列表视图有意义——卡片视图是「概览」而非「比较」，不做排序。
   */
  const rawSort = searchParams.get('sort')
  const sortKey = rawSort && ['name', 'status', 'cpu', 'memory', 'disk', 'instances', 'attention'].includes(rawSort)
    ? rawSort as NodeSortKey : null
  const sortOrder: NodeSortOrder = searchParams.get('order') === 'desc' ? 'desc' : 'asc'
  const setSort = (key: NodeSortKey) => {
    const next = latestSearch()
    // 再点同一列切换方向；换列时从升序开始（与表格惯例一致）。
    if (next.get('sort') === key && next.get('order') !== 'desc') next.set('order', 'desc')
    else {
      next.set('sort', key)
      next.set('order', 'asc')
    }
    next.delete('page')
    setSearchParams(next, { replace: true })
  }
  const setLayout = (next: NodesLayout) => {
    const params = latestSearch()
    params.set('layout', next)
    setSearchParams(params, { replace: true })
    try {
      localStorage.setItem(NODES_LAYOUT_KEY, next)
    } catch {
      /* 忽略：无存储能力时仅本次会话有效 */
    }
  }

  const filtered = useMemo(() => filterNodes(nodes ?? [], query, statusFilter), [nodes, query, statusFilter])
  /** 
   * 排序后的节点列表（列表视图用）。
   *
   * 排序键与方向都来自 URL；未指定时保持接口返回顺序（后端已按在线/名称排过），
   * 不做「默认排序」——那会覆盖掉后端的合理默认。
   */
  const sortedNodes = useMemo(() => {
    if (!sortKey) return filtered
    const dir = sortOrder === 'desc' ? -1 : 1
    /* 
      「异常优先」的权重：数值越小越靠前（升序即「问题最多的先出现」）。
      离线（最需要处理）→ 维护中 → CPU 高 → 其余。
      用 cpuUsage 作为第三层，是为了让「都正常的机器里最吃紧的」也排在前面。
    */
    const attentionWeight = (n: (typeof filtered)[number]): number => {
      if (n.status === 0) return 0 // 离线
      if (n.maintenance) return 1 // 维护中
      if ((n.cpuUsage ?? 0) >= 0.8) return 2 // 高负载
      return 3
    }
    const valueOf = (n: (typeof filtered)[number]): number | string => {
      switch (sortKey) {
        case 'attention':
          return attentionWeight(n)
        case 'name':
          return n.name
        case 'status':
          return n.status
        case 'cpu':
          return n.cpuUsage ?? 0
        case 'memory':
          return n.memoryUsage ?? 0
        case 'disk':
          return n.diskUsage ?? 0
        case 'instances':
          return instanceCountByNode.get(n.id) ?? 0
      }
    }
    return [...filtered].sort((a, b) => {
      const va = valueOf(a)
      const vb = valueOf(b)
      if (typeof va === 'string' || typeof vb === 'string') {
        return String(va).localeCompare(String(vb), 'zh-CN') * dir
      }
      return (va - vb) * dir
    })
  }, [filtered, sortKey, sortOrder, instanceCountByNode])

  /*
    【越界页收敛】`?page=99` 是可能的：删节点、改筛选、改页大小、或分享了一个旧链接，
    都可能让 URL 里的页码超出实际页数。不处理的话表格会是一片空白，
    而分页条同时显示「第 99 / 3 页」——看起来像页面坏了。

    只把**渲染**收敛到最后一页（不写 URL）：写 URL 会在 render 期间触发导航，
    那是一次副作用；页码仍可分享，用户手动改回小页码仍生效。
    页码超出时在分页条上给一条提示（见 NodePaginationBar 的 pageOutOfRange）。
  */
  const totalPages = Math.max(1, Math.ceil(sortedNodes.length / Math.max(1, pageSize)))
  const effectivePage = Math.min(page, totalPages)
  const pageOutOfRange = page > totalPages
  /** 当前页的节点（分页切片）。分页只影响渲染，不影响排序与统计。 */
  const pagedNodes = useMemo(
    () => sortedNodes.slice((effectivePage - 1) * pageSize, effectivePage * pageSize),
    [sortedNodes, effectivePage, pageSize],
  )

  const filteredArchived = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = archivedNodes ?? []
    if (!q) return list
    return list.filter((n) => n.name.toLowerCase().includes(q) || n.host.toLowerCase().includes(q))
  }, [archivedNodes, query])
  // 有效选中（进入默认选第一个幽灵选中回退）：基于搜索后的 filtered 派生——
  // 未显式选中/选中项不在筛选结果内 → 回退筛选结果第一个；搜索无匹配 → null（右栏落空态，不留旧详情）。
  // 派生而非用 effect 同步 state（避免 set-state-in-effect 级联；selectedId 仍保留用户最后点选）。
  // 路由指定的节点是唯一操作目标。它可能因维护或掉线离开之前的筛选，绝不能改为第一台。
  const selected = isArchive ? null : resolveSelectedNode(nodes ?? [], selectedId)
  const selectedArchived = isArchive ? archivedNodes?.find(node => node.id === selectedId) : null
  const [maintenanceTarget, setMaintenanceTarget] = useState<NodeInfo | null>(null)
  const scope = JSON.stringify([view, selectedId, effectivePage, sizeParam, query, statusFilter, sortKey, sortOrder])
  const [selection, setSelection] = useState<{ scope: string; ids: ReadonlySet<number> }>({ scope, ids: new Set() })
  const selectedNodes = scope === selection.scope && canManage ? pagedNodes.filter(node => selection.ids.has(node.id)) : []
  const selectedNodeIds = new Set(selectedNodes.map(node => node.id))
  if (scope !== selection.scope || selection.ids.size !== selectedNodes.length) {
    setSelection({ scope, ids: selectedNodeIds })
  }
  const [batchRunning, setBatchRunning] = useState(false)
  const busy = batchRunning || drain.isPending || del.isPending || purge.isPending || setMaintenance.isPending
  const allOnPage = pagedNodes.length > 0 && selectedNodes.length === pagedNodes.length
  const clearSelection = () => setSelection({ scope, ids: new Set() })
  const invertSelection = () => setSelection({ scope, ids: new Set(pagedNodes.filter(node => !selectedNodeIds.has(node.id)).map(node => node.id)) })
  const toggleRowSelect = (id: number) => {
    if (busy) return
    const ids = new Set(selectedNodeIds)
    if (ids.has(id)) ids.delete(id)
    else ids.add(id)
    setSelection({ scope, ids })
  }
  const runMaintenance = (node: NodeInfo, enabled: boolean) => {
    setMaintenance.mutate(
      { id: node.id, enabled },
      {
        onSuccess: () =>
          toast.success(enabled ? t('nodes.maintenanceEnabled') : t('nodes.maintenanceDisabled')),
        onError: (e: Error & { response?: { data?: { message?: string } } }) =>
          toast.error(e?.response?.data?.message || t('common.error')),
      },
    )
  }

  /**
   * 批量执行：逐台串行调用既有单节点接口。
   *
   * 【为什么串行】排空会停掉节点上的全部实例，并发下发会让多台机器同时断服；
   * 串行还有一个好处：任意一台失败不影响其余，最后统一汇报成功/失败台数。
   * 后端没有节点级批量端点，这里也不新造——单节点接口的权限/审计照旧生效。
   */
  const runBatch = async (action: NodeBatchAction, targets: NodeInfo[]) => {
    if (busy || !targets.length) return
    setBatchRunning(true)
    const failures: string[] = []
    const failedIds = new Set<number>()
    let stopped = 0
    try {
      for (const node of targets) {
        try {
          if (action === 'drain') {
            const { data } = await drain.mutateAsync(node.id)
            stopped += data.stoppedCount
            if (data.failed.length) {
              failedIds.add(node.id)
              failures.push(node.name + ' · ' + t('nodes.drainPartial', { stopped: data.stoppedCount, failed: data.failed.length }), ...(data.errors ?? []))
            }
          } else {
            await setMaintenance.mutateAsync({ id: node.id, enabled: action === 'maintenanceOn' })
          }
        } catch (err) {
          const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
          failures.push(node.name + ' · ' + (msg || t('common.error')))
          failedIds.add(node.id)
        }
      }
      setSelection(current => current.scope === scope ? { scope, ids: failedIds } : current)
      if (failures.length) setProblems(failures)
      else toast.success(action === 'drain' ? t('nodes.drainDone', { count: stopped }) : t('nodes.batchDone', { count: targets.length }))
    } finally {
      setBatchRunning(false)
    }
  }

  // 进入维护会中断新实例调度（不影响运行实例、可退出回退），故进入方向加二次确认；退出无害直接执行。
  const toggleMaintenance = (node: NodeInfo) => {
    if (!node.maintenance) {
      setMaintenanceTarget(node)
      return
    }
    runMaintenance(node, false)
  }

  const confirmMaintenance = () => {
    if (!maintenanceTarget) return
    runMaintenance(maintenanceTarget, true)
    setMaintenanceTarget(null)
  }

  const confirmPending = () => {
    if (!pending) return
    const { kind, node } = pending
    setPending(null)
    if (kind === 'drain') {
      drain.mutate(node.id, {
        onSuccess: ({ data }) => {
          if (data.failed.length) {
            setProblems([node.name + ' · ' + t('nodes.drainPartial', { stopped: data.stoppedCount, failed: data.failed.length }), ...(data.errors ?? [])])
          } else toast.success(t('nodes.drainDone', { count: data.stoppedCount }))
        },
        onError: (e: Error & { response?: { data?: { message?: string } } }) =>
          toast.error(e?.response?.data?.message || t('common.error')),
      })
    } else {
      del.mutate({ id: node.id }, {
        onSuccess: () => { toast.success(t('nodes.deleted')); if (selectedId === node.id) returnToList() },
        onError: (e: Error & { response?: { status?: number; data?: { error?: string; message?: string; instances?: NodeDeleteBlockedInstance[] } } }) => {
          // 名下有实例被守卫拒绝 → 弹实例清单模态（离线节点内含强制下线入口）。
          if (e?.response?.status === 409 && e.response.data?.error === 'NODE_HAS_INSTANCES') {
            setConflict({ node, instances: e.response.data.instances ?? [] })
            return
          }
          toast.error(e?.response?.data?.message || t('common.error'))
        },
      })
    }
  }

  // 强制下线（仅离线节点）：级联删除名下实例的平台记录，明示不清理远端文件。
  const confirmForceDelete = () => {
    if (!forcePending) return
    const { node } = forcePending
    setForcePending(null)
    del.mutate({ id: node.id, force: true }, {
      onSuccess: (res) => {
          toast.success(t('nodes.forceDeleted', { count: res.data.instancesPurged }))
          if (selectedId === node.id) returnToList()
        },
      onError: (e: Error & { response?: { data?: { message?: string } } }) =>
        toast.error(e?.response?.data?.message || t('common.error')),
    })
  }

  // 归档清理（无 force）；409 → 实例清单 → force DangerConfirm。
  const confirmPurge = () => {
    if (!purgeTarget) return
    const node = purgeTarget
    setPurgeTarget(null)
    purge.mutate(
      { id: node.id },
      {
        onSuccess: () => { toast.success(t('nodes.purged')); if (selectedId === node.id) returnToList() },
        onError: (e: Error & { response?: { status?: number; data?: { error?: string; message?: string; instances?: NodeDeleteBlockedInstance[] } } }) => {
          if (e?.response?.status === 409 && e.response.data?.error === 'NODE_HAS_INSTANCES') {
            setPurgeConflict({ node, instances: e.response.data.instances ?? [] })
            return
          }
          toast.error(e?.response?.data?.message || t('common.error'))
        },
      },
    )
  }

  const confirmForcePurge = () => {
    if (!forcePurgePending) return
    const { node } = forcePurgePending
    setForcePurgePending(null)
    purge.mutate(
      { id: node.id, force: true },
      {
        onSuccess: (res) => {
          toast.success(t('nodes.forcePurged', { count: res.data.instancesPurged }))
          if (selectedId === node.id) returnToList()
        },
        onError: (e: Error & { response?: { data?: { message?: string } } }) =>
          toast.error(e?.response?.data?.message || t('common.error')),
      },
    )
  }

  const listLoading = isArchive ? archivedLoading : isLoading
  /** 
   * 列表取数失败（同款纪律）：不判 `isError` 时失败会渲染成「暂无节点」空态，
   * 运营看到的是「节点都没了」而不是「这次没拉到」，据此误判集群已空。
   * 错误态与空态必须分开，且给出重试入口（查询自带 30s 轮询，但显式重试更快）。
   */
  const listError = isArchive ? archivedError : nodesError
  const retryList = () => {
    if (isArchive) void refetchArchived()
    else { void refetchNodes(); void refreshAggregate() }
  }

  // 阶段 6 页面重做（照原型 `nodesPage()`）：本页拆成**列表态**与**详情态**。
  //
  // 判据用 `selectedId` —— 它就是「URL 里有没有 node 参数」（null 即没有）。
  // 不能用 `effectiveSelectedId`：后者在无参数时会回退到第一个节点，
  // 那样列表态会错误地自动选中一个，用户以为进了详情。
  const dialogs = (
    <>
      {canManage && <AddNodeDialogContainer open={addOpen} onClose={() => setAddOpen(false)} />}
      <DiagnosticsLogDialog
        open={diagnosticsNode !== null}
        onOpenChange={(o) => {
          if (!o) setDiagnosticsNode(null)
        }}
        nodeId={diagnosticsNode?.id ?? null}
        title={t('diagnostics.nodeTitle', { name: diagnosticsNode?.name ?? '' })}
      />
      <DangerConfirm
        open={pending !== null}
        title={pending?.kind === 'drain' ? t('nodes.drainConfirmTitle') : t('nodes.deleteConfirmTitle')}
        description={
          pending?.kind === 'drain'
            ? t('nodes.drainConfirmDesc', { name: pending?.node.name })
            : t('nodes.deleteConfirmDesc', { name: pending?.node.name })
        }
        confirmLabel={pending?.kind === 'drain' ? t('nodes.drain') : t('nodes.delete')}
        confirmText={pending?.kind === 'delete' ? pending?.node.name : undefined}
        scope="platform"
        onConfirm={confirmPending}
        onCancel={() => setPending(null)}
      />
      {/*下线被实例守卫拒绝的清单模态 + 离线节点强制下线确认（输入名称）。 */}
      <BlockedByInstancesDialog
        conflict={conflict}
        title={t('nodes.deleteBlockedTitle')}
        description={t('nodes.deleteBlockedDesc', { name: conflict?.node.name, count: conflict?.instances.length })}
        force={
          conflict && conflict.node.status === 0 && !conflict.node.tunnelConnected
            ? { label: t('nodes.forceDelete'), hint: t('nodes.deleteBlockedForceHint') }
            : null
        }
        onClose={() => setConflict(null)}
        onForce={() => {
          setForcePending(conflict)
          setConflict(null)
        }}
      />
      <DangerConfirm
        open={forcePending !== null}
        title={t('nodes.forceDeleteConfirmTitle')}
        description={t('nodes.forceDeleteConfirmDesc', {
          name: forcePending?.node.name,
          count: forcePending?.instances.length,
        })}
        confirmLabel={t('nodes.forceDelete')}
        confirmText={forcePending?.node.name}
        scope="platform"
        onConfirm={confirmForceDelete}
        onCancel={() => setForcePending(null)}
      />
      <DangerConfirm
        open={maintenanceTarget !== null}
        title={t('nodes.maintenanceConfirmTitle')}
        description={t('nodes.maintenanceConfirmDesc', { name: maintenanceTarget?.name ?? '' })}
        confirmLabel={t('nodes.enterMaintenance')}
        pending={setMaintenance.isPending}
        onConfirm={confirmMaintenance}
        onCancel={() => setMaintenanceTarget(null)}
      />
      {/*归档清理确认 + 实例守卫 + force 确认（文案明示不清理远端文件）。 */}
      <DangerConfirm
        open={purgeTarget !== null}
        title={t('nodes.purgeConfirmTitle')}
        description={t('nodes.purgeConfirmDesc', { name: purgeTarget?.name })}
        confirmLabel={t('nodes.purge')}
        confirmText={purgeTarget?.name}
        scope="platform"
        pending={purge.isPending}
        onConfirm={confirmPurge}
        onCancel={() => setPurgeTarget(null)}
      />
      <BlockedByInstancesDialog
        conflict={purgeConflict}
        title={t('nodes.purgeBlockedTitle')}
        description={t('nodes.purgeBlockedDesc', { name: purgeConflict?.node.name, count: purgeConflict?.instances.length })}
        force={{ label: t('nodes.forcePurge'), hint: t('nodes.purgeBlockedForceHint') }}
        onClose={() => setPurgeConflict(null)}
        onForce={() => {
          setForcePurgePending(purgeConflict)
          setPurgeConflict(null)
        }}
      />
      <DangerConfirm
        open={forcePurgePending !== null}
        title={t('nodes.forcePurgeConfirmTitle')}
        description={t('nodes.forcePurgeConfirmDesc', {
          name: forcePurgePending?.node.name,
          count: forcePurgePending?.instances.length,
        })}
        confirmLabel={t('nodes.forcePurge')}
        confirmText={forcePurgePending?.node.name}
        scope="platform"
        pending={purge.isPending}
        onConfirm={confirmForcePurge}
        onCancel={() => setForcePurgePending(null)}
      />
      {problems.length > 0 && (
        <Dialog open onOpenChange={open => { if (!open) setProblems([]) }}>
          <DialogContent className={scrollableDialogContentClass}>
            <DialogHeader><DialogTitle>{t('nodes.batchFailedTitle')}</DialogTitle></DialogHeader>
            <ScrollableDialogBody>
              <ul className="space-y-2 text-sm [overflow-wrap:anywhere]">
                {problems.map((message, index) => <li key={index}>{message}</li>)}
              </ul>
            </ScrollableDialogBody>
            <Button onClick={() => setProblems([])}>{t('common.close')}</Button>
          </DialogContent>
        </Dialog>
      )}
    </>
  )

  if (selectedId === null) {
    return (
      <PageShell ref={connectList} data-page="nodes" className="jm-flow-page">
        <NodeListToolbar
          nodes={nodes ?? []} summary={summary} archive={isArchive} layout={layout} status={statusFilter}
          query={query} attention={sortKey === 'attention'} fetching={isArchive ? fetchingArchive : fetchingNodes}
          unavailable={listLoading || listError} onRefresh={retryList} onAdd={canManage ? () => setAddOpen(true) : undefined}
          onStatus={setStatusFilter} onView={setView} onLayout={setLayout} onQuery={setSearch}
          onAttention={() => {
            const params = latestSearch()
            if (sortKey === 'attention') params.delete('sort')
            else params.set('sort', 'attention')
            params.delete('order')
            params.delete('page')
            setSearchParams(params, { replace: true })
          }}
        />
        {!isArchive && (
          <NodeStartupProgressPanel items={startupProgress ?? []} loading={startupLoading} />
        )}
        {listLoading ? (
          <DataPanelSkeleton />
        ) : listError ? (
          <NodeListErrorState onRetry={retryList} />
        ) : isArchive ? (
          /* 归档视图：只用归档列表（归档节点没有实时水位，卡片视图对它没有意义）。 */
          <div className="min-w-0 overflow-x-auto">
            <ArchivedNodeList
              nodes={filteredArchived}
              onOpen={(id) => setSelectedId(id)}
              onPurge={(n) => setPurgeTarget(n)}
              purging={purge.isPending}
              canManage={canManage}
            />
          </div>
        ) : (
          <div className="jm-result-body">
            <ListActionBar
              page={effectivePage}
              pageSize={pageSize}
              total={sortedNodes.length}
              storageKey={'jm.nodes.scroll:' + searchParams.toString()}
              onPage={setPage}
              disabled={busy}
              selectPage={canManage && (
                <label className="jm-select-page">
                  <Checkbox
                    aria-label={t('nodes.batchSelectPage')}
                    disabled={busy || !pagedNodes.length}
                    checked={allOnPage || (selectedNodes.length ? 'indeterminate' : false)}
                    onCheckedChange={() => allOnPage ? clearSelection() : setSelection({ scope, ids: new Set(pagedNodes.map(node => node.id)) })}
                  />
                  {!selectedNodes.length && <span>{t('nodes.batchSelectPage')}</span>}
                </label>
              )}
            >
              {selectedNodes.length > 0 && (
                <NodeBatchBar
                  selected={selectedNodes}
                  busy={busy}
                  compact={compact}
                  onRun={runBatch}
                  invert={invertSelection}
                  clear={clearSelection}
                />
              )}
            </ListActionBar>
            {layout === 'card' ? (
              <div className="flex min-w-0 flex-col gap-3">
                {!pagedNodes.length && <p role="status" className="py-10 text-center text-sm text-muted-foreground">
                  {t(query.trim() || statusFilter !== 'all' ? 'nodes.searchEmpty' : 'nodes.noNodes')}
                </p>}
                <CardsGrid
                  className="jm-node-grid flex-none items-stretch content-start overflow-visible"
                  style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 360px), 1fr))' }}
                  data-testid="nodes-cards-grid"
                >
                  {pagedNodes.map((node) => (
                    <NodeCard
                      key={node.id}
                      node={node}
                      instanceCount={instanceCountByNode.get(node.id) ?? 0}
                      onOpen={() => setSelectedId(node.id)}
                      selectable={canManage}
                      onInstances={() => navigate('/instances?nodeId=' + node.id)}
                      onCreate={canCreate ? () => navigate('/instances/new?node=' + node.id) : undefined}
                      menu={<NodeActionsMenu
                        node={node}
                        canManage={canManage}
                        busy={busy}
                        onToggleMaintenance={() => toggleMaintenance(node)}
                        onDrain={() => setPending({ kind: 'drain', node })}
                        onDelete={() => setPending({ kind: 'delete', node })}
                        onShowDiagnostics={() => setDiagnosticsNode(node)}
                      />}
                      selected={selectedNodeIds.has(node.id)}
                      onToggleSelect={toggleRowSelect}
                    />
                  ))}
                </CardsGrid>
                {/* 卡片视图同样分页：此前直接 map 全量，超过一页的节点被静默隐藏。 */}
                <NodePaginationBar
                  page={effectivePage}
                  pageSize={pageSize}
                  total={sortedNodes.length}
                  loaded={pagedNodes.length}
                  onPageChange={setPage}
                  onPageSizeChange={changePageSize}
                  autoSize={!sizeParam}
                  pageOutOfRange={pageOutOfRange}
                />
              </div>
            ) : (
              <NodeTable
                nodes={pagedNodes}
                instanceCountByNode={instanceCountByNode}
                sortKey={sortKey}
                sortOrder={sortOrder}
                onSort={setSort}
                onOpen={(id) => setSelectedId(id)}
                columnOrder={columnOrder}
                columnWidths={columnWidths}
                onReorderColumn={compact ? undefined : reorderColumn}
                onColumnResize={compact ? undefined : resizeColumn}
                onColumnResizeEnd={commitColumnWidths}
                onResetColumnWidth={resetColumnWidth}
                selectedIds={selectedNodeIds}
                onToggleRow={canManage ? toggleRowSelect : undefined}
                compact={compact}
                emptyKind={filtered.length === 0 && (query.trim() !== '' || statusFilter !== 'all') ? 'noMatch' : 'noNodes'}
                pagination={{
                  page: effectivePage,
                  pageSize,
                  total: sortedNodes.length,
                  onPageChange: setPage,
                  onPageSizeChange: changePageSize,
                  autoSize: !sizeParam,
                  pageOutOfRange,
                }}
              />
            )}
          </div>
        )}
        {dialogs}
      </PageShell>
    )
  }

  if (listLoading || listError || !(isArchive ? selectedArchived : selected)) {
    return (
      <PageShell ref={detailRef} data-page="nodes" className="jm-flow-page">
        <Button className="self-start" variant="outline" onClick={returnToList}>{t('nodes.backToList')}</Button>
        {listLoading ? <DataPanelSkeleton /> : listError ? <NodeListErrorState onRetry={retryList} /> : (
          <p role="alert" className="p-8 text-center text-sm text-muted-foreground">{t('nodes.missingTarget')}</p>
        )}
      </PageShell>
    )
  }

  return (
    <PageShell ref={detailRef} data-page="nodes" className="jm-flow-page">
      {isArchive ? (
        selectedArchived ? (
          <ArchivedNodeDetailPane
            key={selectedArchived.id}
            node={selectedArchived}
            onPurge={() => setPurgeTarget(selectedArchived)}
            purging={purge.isPending || !canManage}
            onNavigate={returnToList}
            /* 归档节点之间也要能直接切换：下拉数据用归档列表，不能用活跃节点。 */
            nodeSelector={
              <NodeSelector
                nodes={archivedNodes ?? []}
                selectedId={selectedArchived.id}
                onSelect={(id) => setSelectedId(id)}
              />
            }
          />
        ) : (
          <div className="grid place-items-center py-12 rounded-lg border border-dashed bg-card/50 shadow-soft">
            <div className="flex flex-col items-center gap-2 text-center text-muted-foreground">
              <Server className="size-8 opacity-40" />
              <p className="text-sm">{t('nodes.archiveSelectHint')}</p>
            </div>
          </div>
        )
      ) : selected ? (
        <NodeDetailPane
          key={selected.id}
          compact={compact}
          node={selected}
          instanceCount={instanceCountByNode.get(selected.id) ?? 0}
          tab={tab}
          onTab={setTab}
          onToggleMaintenance={() => toggleMaintenance(selected)}
          onDrain={() => setPending({ kind: 'drain', node: selected })}
          onDelete={() => setPending({ kind: 'delete', node: selected })}
          onShowDiagnostics={() => setDiagnosticsNode(selected)}
          onNavigate={returnToList}
          canManage={canManage}
          busy={busy}
          /* 顶部下拉选择器替代原左栏列表：切换节点不必退回列表页。 */
          nodeSelector={
            <NodeSelector
              nodes={nodes ?? []}
              selectedId={selected.id}
              onSelect={(id) => setSelectedId(id)}
            />
          }
          renderTab={(tabKey, paneNode) => (
            <>
              {tabKey === 'overview' && <NodeOverviewContainer node={paneNode} />}
              {/* 配置总览：汇总散落在各分区的可写配置 + 只读项，并给直达入口。 */}
              {tabKey === 'config' && <NodeConfigContainer node={paneNode} onTab={setTab} />}
              {/*
                每个页签都由外层 Panel 提供标题与边框（ports/proxy/probe 早就这么做了），
                否则切页签时有的分区有标题栏、有的像裸内容，用户会丢失「我在哪一区」的锚点。
                面板内部不再重复渲染同名标题。
              */}
              {/*
                运行时页签 = 三块独立面板，而不是「一个 JDK 面板里塞四件事」：
                JDK 资产、日志平台与采集规则。
                间距统一 space-y-3，与其它页签一致。
              */}
              {/* 运行时 = 一个工作台（就绪带 + 二级 sub：资产/日志/采集规则），
                  不再是三块面板竖排。sub 由 URL `?sub=` 承载，可深链、可分享。 */}
              {tabKey === 'runtime' && (
                <NodeRuntimeWorkspace node={paneNode} sub={runtimeSub} onSub={setRuntimeSub} />
              )}
              {tabKey === 'cache' && (
                <Panel title={t('artifactCache.title')}>
                  <NodeArtifactCacheTab nodeId={paneNode.id} />
                </Panel>
              )}
              {tabKey === 'process' && <NodeProcessTab node={paneNode} />}
              {tabKey === 'proxy' && (
                <Panel title={t('nodeProxy.title')}>
                  <NodeProxyTab nodeId={paneNode.id} />
                </Panel>
              )}
              {tabKey === 'probe' && (
                <Panel title={t('probe.nodeVersionTitle')}>
                  <NodeProbeVersionTab nodeId={paneNode.id} />
                </Panel>
              )}
              {tabKey === 'monitor' && <NodeMonitorChartsContainer node={paneNode} />}
            </>
          )}
        />
      ) : (
        <div className="grid place-items-center py-12 rounded-lg border border-dashed bg-card/50 shadow-soft">
          <div className="flex flex-col items-center gap-2 text-center text-muted-foreground">
            <Server className="size-8 opacity-40" />
            <p className="text-sm">{t('nodes.selectHint')}</p>
          </div>
        </div>
      )}
      {dialogs}
    </PageShell>
  )
}



/** 右栏详情主体：身份块 + 资源仪表 + 分段 Tabs（切段稳定工具条，布局不重组）。 */

/** 
 * 节点列表取数失败态。
 *
 * 与「暂无节点」空态严格区分：`/nodes` 失败时若仍渲染空态，运营看到的是
 * 「节点都没了」——这是会直接导致误判集群规模的假信号。文案复用既有键
 * （`common.error` + `common.refresh`），不新增 i18n 键。
 */
function NodeListErrorState({ onRetry, compact = false }: { onRetry: () => void; compact?: boolean }) {
  const { t } = useTranslation()
  return (
    <div
      role="alert"
      data-testid="nodes-list-error"
      className={cn(
        'flex items-center gap-2 px-2 py-4 text-sm text-destructive',
        !compact && 'rounded-lg border border-destructive/30 bg-destructive/5',
      )}
    >
      <span>{t('common.error')}</span>
      <Button size="sm" variant="outline" onClick={onRetry}>
        {t('common.refresh')}
      </Button>
    </div>
  )
}

/** 从 mutation 错误里取后端消息，缺省回落到兜底文案。 */
function errMessage(err: unknown, fallback: string): string {
  const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
  return msg || fallback
}

/** 
 * 「配置」页签：把四个可配置项的**当前生效值**取回来注入视图。
 *
 * 【为什么要单独取】这些值分散在三个专用端点（代理 / 制品缓存 / 探针版本），
 * 而「配置总览」的用途正是「一眼看到现在是什么值、去哪儿改」。不取的话这一页只能写
 * 「见「XX」分区」，等于让用户再点四次。四个 hook 都是既有实现，命中缓存时几乎零成本。
 */
function NodeConfigContainer({ node, onTab }: { node: NodeInfo; onTab: (tab: DetailTab) => void }) {
  const { t } = useTranslation()
  /* 
    这四项都是 **CP 侧记录**，节点离线也照样能读——
    离线时正是最需要看「它当前配置是什么、有哪些改动还没下发」的时候。
    （先前用 `enabled: online` 把它们一起关掉，离线节点整页退化成「见「XX」分区」。）
  */
  const { data: proxy } = useNodeProxy(node.id)
  const { data: cache } = useArtifactCache(node.id, { enabled: true })
  const { data: probeSelection } = useNodeProbeVersion(node.id)
  const { data: probeCatalog } = useServerProbeCatalog()

  /* 
    最近一次配置类变更：审计日志按 node 目标查一条即可覆盖整页四行。
    只看这几类动作（改代理/缓存上限/探针版本），避免把「进入维护」也算进「配置变更」。
  */
  const { data: auditPage } = useAuditLogs({ targetType: 'node', targetId: String(node.id) })
  const CONFIG_ACTIONS = new Set([
    'node.proxy.set',
    'node.artifact_cache.set_cap',
    'node.probe_version.set',
  ])
  const recentEvent = auditPage?.pages
    .flatMap((p) => p.items)
    .find((e) => CONFIG_ACTIONS.has(e.action))

  // 内联快改的三个写入：复用各分区既有 mutation（不另写写入逻辑），成功后由 hook 自己失效缓存。
  const setCap = useSetArtifactCacheCap(node.id)
  const setProbe = useSetNodeProbeVersion(node.id)
  const setProxy = useUpdateNodeProxy(node.id)
  const savingInline = setCap.isPending || setProbe.isPending || setProxy.isPending

  const probeVersionId = probeSelection?.versionId ?? 0
  const pinned = probeCatalog?.versions.find((v) => v.id === probeVersionId)
  const globalDefault = probeCatalog?.versions.find((v) => v.id === probeCatalog?.package.defaultVersionId)

  return (
    <NodeConfigSection
      node={node}
      onTab={onTab}
      currentValues={{
        ...(proxy
          ? {
              proxy: {
                mode: proxy.mode,
                url: proxy.url,
                noProxy: proxy.noProxy,
                effectiveUrl: proxy.effectiveUrl,
                globalDefaultUrl: proxy.globalDefaultUrl,
                // 代理经心跳下发：节点离线即「待下发」。
                pending: !proxy.online,
              },
            }
          : {}),
        ...(cache ? { cacheCapBytes: cache.capBytes, cacheUsedBytes: cache.totalBytes } : {}),
        ...(probeCatalog && probeSelection
          ? {
              probe: {
                inherited: probeVersionId === 0,
                version: (probeVersionId === 0 ? globalDefault?.version : pinned?.version) ?? '',
              },
            }
          : {}),
      }}
      onSaveCacheCap={async (capBytes) => {
        try {
          await setCap.mutateAsync(capBytes)
          toast.success(t('artifactCache.capSaved', { cap: describeCap(capBytes) }))
          return true
        } catch (err) {
          toast.error(errMessage(err, t('artifactCache.capFailed')))
          return false
        }
      }}
      onSaveProbeVersion={async (versionId) => {
        try {
          await setProbe.mutateAsync(versionId)
          toast.success(t('probe.nodeVersionSaved'))
          return true
        } catch (err) {
          toast.error(errMessage(err, t('probe.nodeVersionSaveFailed')))
          return false
        }
      }}
      onSaveProxy={async (body) => {
        try {
          await setProxy.mutateAsync(body)
          toast.success(t('nodeProxy.saved'))
          return true
        } catch (err) {
          toast.error(errMessage(err, t('nodeProxy.saveFailed')))
          return false
        }
      }}
      {...(probeCatalog
        ? {
            probeOptions: probeCatalog.versions.filter((v) => v.assetId > 0).map((v) => ({ id: v.id, version: v.version })),
            probeDefaultVersion: probeCatalog.versions.find((v) => v.id === probeCatalog.package.defaultVersionId)?.version ?? '',
          }
        : {})}
      savingInline={savingInline}
      {...(recentEvent
        ? {
            recentChange: {
              action: recentEvent.action,
              actionLabel: t(`audit.actions.${recentEvent.action}`, { defaultValue: recentEvent.action }),
              username: recentEvent.user?.username ?? '',
              createdAt: recentEvent.createdAt,
            },
          }
        : {})}
    />
  )
}

/** 
 * 概览页签的取数接线层：节点规格清单 + 本节点实例汇总。
 *
 * 【为什么概览要取实例】清单只有规格与水位，1440×900 下剩余约 300px 是空白；
 * 实例汇总既填掉空白，也回答了「这台机器上跑着什么」。
 * 汇总走 `/instances/aggregate`（一次聚合，按 nodeId 过滤），列表取前 8 台按名称升序。
 */
function NodeOverviewContainer({ node }: { node: NodeInfo }) {
  const navigate = useNavigate()
  const list = useNodeInstanceListData(node.id)
  return (
    <NodeOverviewSection
      node={node}
      instances={list}
      // 「查看全部」去实例列表页（按该节点过滤）——不是切到本页的对比图页签。
      onOpenInstances={() => navigate(`/instances?nodeId=${node.id}`)}
      onOpenInstance={(id) => navigate(`/instances/${id}`)}
    />
  )
}

function useNodeInstanceListData(nodeId: number) {
  const { data: agg, isLoading: aggLoading, isError: aggError } = useInstanceAggregate({ nodeId })
  // 状态筛选走服务端：点「崩溃」时直接按 status 查询，不受条数上限影响。
  const [statusFilter, setStatusFilter] = useState<string | null>(null)
  const { data: page, isLoading: pageLoading, isError: pageError } = useInstanceSearch({
    nodeId,
    pageSize: 40,
    sort: 'name',
    order: 'asc',
    ...(statusFilter ? { status: statusFilter } : {}),
  })

  /* 
    行序按「该先看谁」排：漂移 → 崩溃 → 启动中/停止中 → 运行 → 停止，同档按名称。
    服务端按名称排序时，崩溃实例会散落在几十行中间，等于没看出来。
  */
  const STATUS_PRIORITY: Record<string, number> = { CRASHED: 0, STARTING: 1, STOPPING: 2, RUNNING: 3, STOPPED: 4 }
  const items = [...(page?.items ?? [])].sort((a, b) => {
    const driftA = hasRuntimeDrift(a) ? -1 : 0
    const driftB = hasRuntimeDrift(b) ? -1 : 0
    if (driftA !== driftB) return driftA - driftB
    const pa = STATUS_PRIORITY[a.status] ?? 9
    const pb = STATUS_PRIORITY[b.status] ?? 9
    if (pa !== pb) return pa - pb
    return a.name.localeCompare(b.name)
  })

  const targetIds = items.map((i) => i.uuid)
  const { data: batch } = useMetricSeriesBatch({
    scope: 'instance',
    targetIds,
    range: '1h',
    metrics: ['inst_cpu_pct', 'inst_heap_used'],
  })
  const lastValue = (uuid: string, metricKey: string): number | undefined => {
    const series = batch?.series[uuid]?.find((x) => x.metricKey === metricKey && x.world === '')
    if (!series) return undefined
    for (let i = series.points.length - 1; i >= 0; i -= 1) {
      const p = series.points[i]
      if (p && p.avg != null) return p.avg
    }
    return undefined
  }
  const usage: NodeInstanceUsage = {}
  for (const it of items) {
    const cpu = lastValue(it.uuid, 'inst_cpu_pct')
    const heap = lastValue(it.uuid, 'inst_heap_used')
    usage[it.id] = { ...(cpu != null ? { cpuPct: cpu } : {}), ...(heap != null ? { heapBytes: heap } : {}) }
  }

  return {
    total: agg?.total ?? 0,
    byStatus: agg?.byStatus ?? {},
    items: items.map((i) => ({
      id: i.id,
      name: i.name,
      status: i.status,
      role: i.role,
      serverPort: i.serverPort,
      // 一行里只保留环境标签：其余自由标签在实例页有完整展块。
      envTags: parseTags(i.tags).filter((tag) => tag.startsWith('env:')),
      drift: hasRuntimeDrift(i),
      ...(i.statusReason ? { statusReason: i.statusReason } : {}),
    })),
    usage,
    isLoading: aggLoading || pageLoading,
    isError: aggError || pageError,
    activeStatus: statusFilter,
    onSelectStatus: setStatusFilter,
    // 超过一屏的台数只取前 40：如实说明，避免让人以为这节点只有 40 台。
    cappedHint: {
      shown: items.length,
      total: statusFilter ? (agg?.byStatus?.[statusFilter] ?? items.length) : (agg?.total ?? items.length),
    },
  }
}

/** 
 * 「进程」页签：受管实例的进程清单 + 进程级处置 + 端口占用。
 *
 * 【为什么以进程为主语】实例级清单只回答「哪台挂了」；真正要处置的是「哪个 PID 在吃 CPU」。
 * 后端 `/metrics/processes/top` 只覆盖受管实例进程（游戏服本体及其包装器），
 * 因此处置前仍会按 instanceId + pid 二次校验归属（`/instances/:id/processes/:pid/detail`）。
 *
 * 【为什么把端口并进来】端口是「进程占用了什么」的一部分：同一台实例的 serverPort/queryPort
 * 与它的 PID 天然一一对应，分两个页签反而要来回切。
 */
function NodeProcessTab({ node }: { node: NodeInfo }) {
  const { t } = useTranslation()
  const canOperate = usePermissionsStore(state => state.hasPerm('instance.operate'))
  const [sort, setSort] = useState<ProcessSort>('cpu')
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<ProcessTopItem | null>(null)
  const [pending, setPending] = useState<{ row: ProcessTopItem; action: ManagedProcessAction } | null>(null)

  // 节点离线时进程快照必然陈旧，干脆不取（空态会说明没有采样）。
  const online = node.status === 1 && node.tunnelConnected !== false
  const { data: top, isLoading, isError } = useProcessTop({
    nodeId: node.uuid,
    sort,
    limit: 100,
    enabled: online,
  })
  /* 
    实例映射要尽量全：进程行按 instanceId 找名称/状态，取不满就会显示成 `#11` 这种
    本节点真实存在、但没进本页实例搜索窗口的 id。后端 pageSize 上限是 200，取满它。
  */
  const { data: search } = useInstanceSearch({ nodeId: node.id, pageSize: 200, sort: 'name', order: 'asc' })
  const instances = useMemo(() => {
    const map = new Map<number, ProcessInstanceRef>()
    for (const i of search?.items ?? []) map.set(i.id, { id: i.id, name: i.name, status: i.status, role: i.role })
    return map
  }, [search])

  const detail = useManagedProcessDetail(selected?.instanceId, selected?.pid, !!selected)
  const action = useManagedProcessAction()

  const runAction = () => {
    if (!pending || !canOperate || !online || action.isPending) return
    // 成功后的进程已经退出。关闭详情，避免继续轮询旧 PID。消息与缓存刷新由 mutation 统一处理。
    action.mutate(
      { instanceId: pending.row.instanceId, pid: pending.row.pid, action: pending.action },
      { onSuccess: () => setSelected(null), onSettled: () => setPending(null) },
    )
  }

  return (
    <div className="space-y-3">
      <NodeProcessPanel
        sort={sort}
        onSortChange={setSort}
        rows={online ? top ?? [] : []}
        canOperate={canOperate && online}
        instances={instances}
        isLoading={isLoading}
        isError={isError}
        query={query}
        onQueryChange={setQuery}
        onInspect={setSelected}
        onTerminate={(row) => setPending({ row, action: 'terminate' })}
        onKillTree={(row) => setPending({ row, action: 'kill_tree' })}
        {...(action.isPending && pending ? { pendingPid: pending.row.pid } : {})}
      />

      {/* 端口占用：原「端口」页签的内容，与进程同屏，减少来回切换。 */}
      <Panel title={t('ports.title')}>
        <NodePortsTab nodeId={node.id} />
      </Panel>

      <NodeProcessDetailDialog
        canOperate={canOperate && online}
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open) setSelected(null)
        }}
        {...(detail.data ? { detail: detail.data } : {})}
        isLoading={detail.isLoading}
        isError={detail.isError}
        pending={action.isPending}
        onAction={(a) => {
          if (selected) setPending({ row: selected, action: a })
        }}
        {...(selected ? { fallbackName: instances.get(selected.instanceId)?.name ?? '' } : {})}
      />

      {/*
        处置二次确认：进程处置不可撤销，且「强杀进程树」会连子进程一起带走。
        确认文案里带上 PID 与实例名，避免在长清单里点错行。
      */}
      <DangerConfirm
        open={pending !== null}
        title={pending?.action === 'kill_tree' ? t('monitor.processKillTreeConfirm') : t('monitor.processTerminateConfirm')}
        description={`${t('nodes.processConfirmDesc', {
          pid: pending?.row.pid ?? '',
          name: pending ? (instances.get(pending.row.instanceId)?.name ?? `#${pending.row.instanceId}`) : '',
          action: pending?.action === 'terminate' ? t('monitor.processTerminate') : t('monitor.processKillTree'),
        })} ${t('nodes.processConfirmRootCaveat')}`}
        confirmLabel={pending?.action === 'kill_tree' ? t('monitor.processKillTree') : t('monitor.processTerminate')}
        scope="platform"
        pending={action.isPending}
        onConfirm={runAction}
        onCancel={() => { if (!action.isPending) setPending(null) }}
      />
    </div>
  )
}

/** 实例对比图的取数接线层：视图已入包，此处注入服务端搜索与批量指标。 */
function NodeInstanceCompareContainer({ node }: { node: NodeInfo }) {
  const navigate = useNavigate()
  const { t } = useTranslation()
  // 清单与概览右栏同一份取数（聚合计数 + 分页清单 + CPU/堆），避免两处各写一遍。
  const list = useNodeInstanceListData(node.id)
  const [metric, setMetric] = useState('inst_tps')
  // 服务端按节点过滤分页取前 12（名称升序）；total 为该节点实例总数（提示中的 N）。
  const { data: search, isLoading, isError } = useInstanceSearch({
    nodeId: node.id,
    pageSize: COMPARE_TARGET_CAP,
    sort: 'name',
    order: 'asc',
  })
  const nodeInstances = search?.items ?? []
  const targetIds = nodeInstances.map((i) => i.uuid)
  // 单条批量查询替代逐实例 useQueries × N。
  const { data: batch } = useMetricSeriesBatch({ scope: 'instance', targetIds, range: '24h', metrics: [metric] })
  const series: ChartSeries[] = nodeInstances.map((inst) => {
    const s = batch?.series[inst.uuid]?.find((x) => x.metricKey === metric && x.world === '')
    return { key: inst.uuid, name: inst.name, points: (s?.points ?? []).map((p) => ({ ts: p.ts, value: p.avg })) }
  })
  return (
    <div className="space-y-3">
      {/*
        「实例」页签先给清单再给对比图：清单回答「这台机器上有哪些实例、谁出问题了」，
        对比图回答「谁快谁慢」。缺了清单时，看名字叫「实例」的页签却找不到实例。
      */}
      <Panel title={t('nodes.instanceList')}>
        <div className="flex max-h-[20rem] flex-col">
          <NodeInstanceList
            {...list}
            onOpenInstance={(id) => navigate(`/instances/${id}`)}
            testIdPrefix="node-instances"
          />
        </div>
      </Panel>
      <NodeInstanceCompare
        metric={metric}
        onMetricChange={setMetric}
        total={search?.total ?? 0}
        series={series}
        isLoading={isLoading}
        isError={isError}
      />
    </div>
  )
}

/** 
 * 节点监控曲线的取数接线层。
 *
 * 时间范围状态在这里：预设档位与自定义窗口互斥（见 `useNodeMetricRange`），
 * 任一变化都会改 queryKey 触发重新取数。
 */
function NodeMonitorChartsContainer({ node }: { node: NodeInfo }) {
  const rangeState = useNodeMetricRange()
  const { data, isFetching, isError, refetch } = useMetricSeries({
    scope: 'node',
    targetId: node.uuid,
    range: rangeState.range,
    ...(rangeState.from && rangeState.to ? { from: rangeState.from, to: rangeState.to } : {}),
  })
  return (
    <div className="space-y-3">
      <NodeMonitorCharts
        range={{ ...rangeState, isFetching }}
        series={data?.series ?? []}
        nodeUuid={node.uuid}
        resolution={data?.resolution}
        isError={isError}
        onRetry={() => void refetch()}
      />
      {/*
        实例指标对比并入监控页签：它回答的是「这些实例谁快谁慢」，
        与节点曲线同属「看趋势」；原先单开一个「实例」页签，页签名与内容也对不上。
      */}
      <NodeInstanceCompareContainer node={node} />
    </div>
  )
}

