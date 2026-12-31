import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { Maximize2, Minimize2, PanelLeftClose, PanelTop, Plus, RefreshCw, X, type LucideIcon } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { clampRatio, findPane, instanceIdsInTrees, paneCount, paneLeaves, removePane, replacePaneInstance, reidTree, setSplitRatio, splitPane } from '@/lib/console/console-immersive-layout'
import type { ImmersivePaneLeaf, ImmersivePaneSplit, ImmersivePaneTree, PaneSplitDirection } from '@/lib/console/console-immersive-layout'
import { readInstanceCpu, readTickMetrics } from '@/lib/instances/instance-metrics'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import { terminalThemeVars, type TerminalThemeId } from '@/lib/console/terminal-themes'

type PickerRequest =
  | { kind: 'split'; paneId: string; direction: PaneSplitDirection }
  | { kind: 'replace'; paneId: string }

/** 
 * 默认的 pane 数据查表器：恒空。
 * 外壳未注入时（如包内独立渲染、测试）仍**始终被调用**，保证 hook 调用顺序稳定。
 */
function emptyPaneData(): { instance?: ImmersiveInstanceBrief; metrics?: ImmersiveMetricsBrief } {
  return {}
}

export interface ImmersivePaneRenderProps {
  instanceId: number
  paneId: string
  focused: boolean
  onFocus: () => void
}

/** 实例概要（pane 标题栏与顶栏用；应用侧 `useInstance` 的投影）。 */
export interface ImmersiveInstanceBrief {
  id: number
  name: string
  status: string
}

/** 实例指标概要（顶栏指标段用；应用侧 `useInstanceMetrics` 的投影）。 */
export interface ImmersiveMetricsBrief {
  probeAvailable: boolean
  tps: number
  /** 在线数是否可得（探针 → SLP → Query 任一来源；不可得时显「不可用」而非 0）。 */
  playersAvailable: boolean
  onlinePlayers: number
  cpuAvailable?: boolean
  cpuPercent: number
}

/** 搜索结果行（实例选择器用）。 */
export interface ImmersiveInstanceOption {
  id: number
  name: string
  status: string
}

export interface ConsoleImmersiveModeProps {
  initialInstanceId: number
  /** 从普通面板进入时，宿主始终持有这个实例的会话，包括等待凭据的阶段。 */
  hostInstanceId?: number
  /** 当前终端主题，沉浸层与普通终端保持同一套 CSS 变量。 */
  terminalTheme: TerminalThemeId
  onExit: () => void
  renderPane: (props: ImmersivePaneRenderProps) => ReactNode
  /** 实例搜索结果（应用侧 `useInstanceSearch`，仅在选择器打开时取数）。 */
  instances?: ImmersiveInstanceOption[]
  /** 搜索进行中（选择器显示加载态）。 */
  isSearchingInstances?: boolean
  /** 选择器状态通知：`open=false` 即关闭（应用侧据此挂起查询）。 */
  onSearchInstances?: (params: { open: boolean; query: string }) => void
  /** 
   * 按实例取详情与指标（应用侧注入的 **hook 化** 查表器）。
   *
   * 为什么是 hook 而不是数据：pane 是运行期动态增删的，外壳无法预知要为哪些实例取数；
   * 由外壳提供一个模块级定义的稳定函数，包内在 pane 子组件里按需调用即可。
   */
  usePaneData?: (instanceId: number) => { instance?: ImmersiveInstanceBrief; metrics?: ImmersiveMetricsBrief }
  /** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
  onNotify?: (kind: 'success' | 'error' | 'info', message: string) => void
}

const MAX_PANES_DESKTOP = 4

/** 布局快照的 sessionStorage 键：进出沉浸/导航往返后工作台原样恢复。 */
const LAYOUT_STORAGE_KEY = 'console.immersive.layout'

/** 裸 ESC 双击退出的判定窗口（毫秒）。 */
const ESC_EXIT_WINDOW_MS = 1600

/** 
 * 按视口宽度分级 pane 上限（可用性增强）：
 * <768px 单 pane（再加只会得到读不了的 90px 小格）、<1280px 至多 2、宽屏 4。
 */
function readMaxPanes(): number {
  if (typeof window === 'undefined') return MAX_PANES_DESKTOP
  const width = window.innerWidth
  if (width >= 1280) return MAX_PANES_DESKTOP
  if (width >= 768) return 2
  return 1
}

interface StoredImmersiveLayout {
  tree: ImmersivePaneTree
  focusedPaneId: string
}

/** 读布局快照；做最小形状校验，脏数据/旧格式一律当不存在（宁重开不崩）。 */
function readStoredLayout(key: string, hostInstanceId?: number): StoredImmersiveLayout | null {
  try {
    const raw = sessionStorage.getItem(key)
    if (!raw) return null
    const parsed = JSON.parse(raw) as StoredImmersiveLayout | null
    if (!parsed || parsed.tree?.type == null || typeof parsed.focusedPaneId !== 'string') return null
    for (const leaf of paneLeaves(parsed.tree)) {
      if (typeof leaf.instanceId !== 'number') return null
      if (hostInstanceId != null && leaf.instanceId !== hostInstanceId) return null
    }
    return parsed
  } catch {
    return null
  }
}

/** 恢复旧布局时校正比例，避免脏快照让 pane 溢出或出现不可读的极端分屏。 */
function normalizePaneTree(tree: ImmersivePaneTree): ImmersivePaneTree {
  if (tree.type === 'leaf') return tree
  return {
    ...tree,
    ratio: clampRatio(tree.ratio ?? 0.5),
    first: normalizePaneTree(tree.first),
    second: normalizePaneTree(tree.second),
  }
}

/** 只投影当前视口能承载的前几个 pane；完整布局仍保留在 sessionStorage 里。 */
function limitPaneTree(tree: ImmersivePaneTree, maxPanes: number): ImmersivePaneTree {
  if (maxPanes >= paneCount(tree)) return tree
  let limited = tree
  for (const pane of paneLeaves(tree).slice(maxPanes)) {
    const next = removePane(limited, pane.id)
    if (next) limited = next
  }
  return limited
}

/** 按窗口长宽比挑默认分割方向：竖屏上下分（横切两半各自太窄没法看）。 */
function pickSplitDirection(): PaneSplitDirection {
  if (typeof window !== 'undefined' && window.innerWidth < window.innerHeight) return 'vertical'
  return 'horizontal'
}

/** 底栏只观察当前面板，不接管会话。尚未建连的面板不显示连接结论。 */
function FocusedConnection({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const subscribe = useCallback(
    (notify: () => void) => terminalSessionManager.onStateChange(instanceId, notify),
    [instanceId],
  )
  const state = useSyncExternalStore(subscribe, () => terminalSessionManager.getState(instanceId))
  if (!state) return null
  const label = state === 'connected'
    ? t('instanceDetail.terminalStatusConnected')
    : state === 'connecting'
      ? t('instanceDetail.consoleConnectionConnecting')
      : t('instanceDetail.consoleConnectionClosed')
  return (
    <span className="inline-flex items-center gap-1.5">
      <span aria-hidden className="size-1.5 rounded-full bg-current" />
      {label}
    </span>
  )
}

/** 
 * 沉浸控制台工作台。
 *
 * 它不是 tmux 仿真：F11/Esc 只负责进出，全局不抢 Ctrl+B 或复制键。多实例和分屏通过
 * 始终可见的顶部布局按钮与 pane 标题栏完成，日志/输入保持在原有 DOM 输出 + 原生输入架构上。
 */
export function ConsoleImmersiveMode({
  initialInstanceId,
  hostInstanceId,
  terminalTheme,
  onExit,
  renderPane,
  instances = [],
  isSearchingInstances = false,
  onSearchInstances,
  usePaneData,
  onNotify,
}: ConsoleImmersiveModeProps) {
  const { t } = useTranslation()
  /** 提示通道的局部别名，避免逐处重复 optional 链。 */
  const notify = useCallback((kind: 'success' | 'error' | 'info', message: string) => onNotify?.(kind, message), [onNotify])
  const ids = useRef(0)
  // 嵌入式专注面板只能复用自己的宿主数据。独立工作台仍保留多实例布局。
  const layoutKey = hostInstanceId == null ? LAYOUT_STORAGE_KEY : `${LAYOUT_STORAGE_KEY}.host.${hostInstanceId}`
  // 恢复上次工作台布局（可用性增强）：快照 leaf 全部重编 id，避免与新会话的
  // `pane-<instanceId>-<n>` 生成序列撞车（React key 冲突 + 焦点错乱）。
  // 实例已删除的 pane 照常渲染：标题栏落 #id，「更换实例」一键可救。
  // useState 初始化器只跑一次，且用局部计数器而非 ref（渲染期不碰 ref）。
  const [restored] = useState(() => {
    const snapshot = readStoredLayout(layoutKey, hostInstanceId)
    if (!snapshot) return null
    let seq = 0
    const idMap = new Map<string, string>()
    const tree = reidTree(normalizePaneTree(snapshot.tree), (oldId) => {
      const next = `pane-restored-${seq++}`
      idMap.set(oldId, next)
      return next
    })
    const focusedPaneId = idMap.get(snapshot.focusedPaneId) ?? paneLeaves(tree)[0]!.id
    return { tree, focusedPaneId }
  })
  const initialPane = useMemo<ImmersivePaneLeaf>(
    () => ({ type: 'leaf', id: `pane-${initialInstanceId}-0`, instanceId: initialInstanceId }),
    [initialInstanceId],
  )
  const [layout, setLayout] = useState<ImmersivePaneTree>(() => restored?.tree ?? initialPane)
  const [focusedPaneId, setFocusedPaneId] = useState<string>(restored?.focusedPaneId ?? initialPane.id)
  const [maximizedPaneId, setMaximizedPaneId] = useState<string | null>(null)
  const [picker, setPicker] = useState<PickerRequest | null>(null)
  const [pickerQuery, setPickerQuery] = useState('')
  const [pickerIndex, setPickerIndex] = useState(0)
  // 视口分级 pane 上限：窗口缩放实时跟随（拖出分屏后再缩窗也不会积压成小格子）。
  const [viewportLimit, setMaxPanes] = useState(readMaxPanes)
  const singleInstance = hostInstanceId != null
  const maxPanes = singleInstance ? 1 : viewportLimit
  useEffect(() => {
    const sync = () => setMaxPanes(readMaxPanes())
    window.addEventListener('resize', sync)
    return () => window.removeEventListener('resize', sync)
  }, [])

  // 完整布局用于持久化；窄屏只投影可读的 pane，回到宽屏后原布局仍可恢复。
  const visibleLayout = useMemo(
    () => singleInstance ? initialPane : limitPaneTree(layout, maxPanes),
    [singleInstance, initialPane, layout, maxPanes],
  )
  const maximizedPane = useMemo(
    () => (maximizedPaneId ? findPane(visibleLayout, maximizedPaneId) : null),
    [maximizedPaneId, visibleLayout],
  )
  const effectiveMaximizedPaneId = maximizedPane?.id ?? null

  // 布局持久化：写入幂等且量级极小（几 KB），随布局/焦点变化直接落。
  useEffect(() => {
    try {
      sessionStorage.setItem(layoutKey, JSON.stringify({ tree: layout, focusedPaneId }))
    } catch { /* 隐私模式等存不进就算了 */ }
  }, [layoutKey, layout, focusedPaneId])

  // 布局恒有至少一个叶子（split 只在叶子上分叉、removePane 不允许移除最后一个），
  // 故首叶必存在；窄屏若隐藏了原焦点，临时把动作焦点落到首个可见 pane。
  const focusedPane = findPane(visibleLayout, focusedPaneId) ?? paneLeaves(visibleLayout)[0] ?? initialPane
  // 进入时尚未建连的宿主也会在后台获取凭据。专注层只管理额外面板，
  // 不能用此刻是否已有 WebSocket 来判断退出时能否释放宿主会话。
  const sessionIds = useMemo(
    () => instanceIdsInTrees([visibleLayout]).filter((id) => id !== hostInstanceId),
    [hostInstanceId, visibleLayout],
  )
  const visiblePaneIds = useMemo(
    () => (effectiveMaximizedPaneId ? [effectiveMaximizedPaneId] : paneLeaves(visibleLayout).map((pane) => pane.id)),
    [effectiveMaximizedPaneId, visibleLayout],
  )
  // 实例搜索：取数在应用侧（仅选择器打开时查询），这里只把选择器状态通知出去。
  useEffect(() => {
    onSearchInstances?.({ open: picker !== null, query: pickerQuery })
  }, [picker, pickerQuery, onSearchInstances])

  const makePane = useCallback((instanceId: number): ImmersivePaneLeaf => {
    ids.current += 1
    return { type: 'leaf', id: `pane-${instanceId}-${ids.current}`, instanceId }
  }, [])

  const focusPane = useCallback((paneId: string) => setFocusedPaneId(paneId), [])

  const requestSplit = useCallback(
    (direction: PaneSplitDirection) => {
      if (paneCount(visibleLayout) >= maxPanes) {
        notify('error', t('instanceDetail.consoleImmersivePaneLimit', { count: maxPanes }))
        return
      }
      setPicker({ kind: 'split', paneId: focusedPane.id, direction })
      setPickerQuery('')
      setPickerIndex(0)
    },
    [focusedPane.id, maxPanes, notify, t, visibleLayout],
  )

  /** 拖拽分隔条：按引用定位树节点更新占比（见 setSplitRatio）。 */
  const changeRatio = useCallback((target: ImmersivePaneSplit, ratio: number) => {
    setLayout((current) => setSplitRatio(current, target, ratio))
  }, [])

  const chooseInstance = useCallback(
    (instanceId: number) => {
      if (!picker) return
      if (picker.kind === 'replace') {
        setLayout((current) => replacePaneInstance(current, picker.paneId, instanceId))
        setFocusedPaneId(picker.paneId)
      } else {
        const pane = makePane(instanceId)
        setLayout((current) => splitPane(current, picker.paneId, picker.direction, pane))
        setFocusedPaneId(pane.id)
      }
      setMaximizedPaneId(null)
      setPicker(null)
      setPickerQuery('')
    },
    [makePane, picker],
  )

  const closePane = useCallback(
    (paneId: string) => {
      const next = removePane(layout, paneId)
      if (!next) {
        notify('error', t('instanceDetail.consoleImmersiveLastPane'))
        return
      }
      const nextFocus = paneLeaves(next)[0]
      setLayout(next)
      // removePane 只在真移除了一个 pane 时返回树（最后一个 pane 不允许关闭），
      // 故移除后仍有叶子、首叶必存在；判空属不可达分支，仅为收窄类型。
      if (nextFocus !== undefined) setFocusedPaneId(nextFocus.id)
      setMaximizedPaneId(null)
    },
    [layout, notify, t],
  )

  const toggleMaximize = useCallback((paneId: string) => {
    setMaximizedPaneId((current) => (current === paneId ? null : paneId))
    setFocusedPaneId(paneId)
  }, [])

  // 维持会话保活：可见 pane 标前台，其他 pane 标后台；本层自行创建的会话在移除
  // pane 后释放，进入前已存在的实例会话仍交由外层热缓存负责。
  const managedSessionsRef = useRef(new Map<number, boolean>())
  const sessionIdsKey = sessionIds.join(',')
  useEffect(() => {
    const wanted = new Set(sessionIds)
    for (const id of sessionIds) {
      if (managedSessionsRef.current.has(id)) continue
      managedSessionsRef.current.set(id, terminalSessionManager.hasSession(id))
      terminalSessionManager.pin(id)
    }
    for (const [id, existedBefore] of managedSessionsRef.current) {
      if (wanted.has(id)) continue
      terminalSessionManager.markHidden(id)
      terminalSessionManager.unpin(id)
      if (!existedBefore) terminalSessionManager.dispose(id)
      managedSessionsRef.current.delete(id)
    }
  }, [sessionIds, sessionIdsKey])

  useEffect(
    () => () => {
      for (const [id, existedBefore] of managedSessionsRef.current) {
        terminalSessionManager.markHidden(id)
        terminalSessionManager.unpin(id)
        if (!existedBefore) terminalSessionManager.dispose(id)
      }
      managedSessionsRef.current.clear()
    },
    [],
  )

  useEffect(() => {
    const visibleInstances = new Set(
      paneLeaves(layout)
        .filter((pane) => visiblePaneIds.includes(pane.id))
        .map((pane) => pane.instanceId),
    )
    for (const id of sessionIds) {
      if (visibleInstances.has(id)) terminalSessionManager.markVisible(id)
      else terminalSessionManager.markHidden(id)
    }
  }, [layout, sessionIds, sessionIdsKey, visiblePaneIds])

  const immersiveRootRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const previousActiveElement = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const previousBodyOverflow = document.body.style.overflow
    const previousDocumentOverflow = document.documentElement.style.overflow
    document.body.style.overflow = 'hidden'
    document.documentElement.style.overflow = 'hidden'
    immersiveRootRef.current?.focus({ preventScroll: true })
    return () => {
      document.body.style.overflow = previousBodyOverflow
      document.documentElement.style.overflow = previousDocumentOverflow
      if (previousActiveElement?.isConnected) previousActiveElement.focus({ preventScroll: true })
    }
  }, [])

  // 有且仅有进出键：不注册 Ctrl+B、方向键或复制快捷键，命令栏始终保留浏览器原生语义。
  //
  // ESC 语义分层（修「按 ESC 关补全却退出整个工作台」）：捕获层只在这些情况接管——
  // ① 拾取器打开：关拾取器；② 焦点在 input/textarea/contenteditable 外的**裸 ESC**：
  // 第一次只弹提示（内层的清选区/关菜单等语义照常先跑），窗口期内再按一次才退出。
  // 输入类元素里的 ESC 完全放行，归命令栏补全 / Ctrl+R 反向搜索 / 日志搜索框自己消费。
  const lastEscapeAtRef = useRef(0)
  useEffect(() => {
    const handleKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'F11') {
        event.preventDefault()
        if (!event.repeat) onExit()
        return
      }
      if (event.key !== 'Escape') return
      if (picker) {
        event.preventDefault()
        setPicker(null)
        setPickerQuery('')
        setPickerIndex(0)
        return
      }
      const target = event.target as HTMLElement | null
      // window/document 上没有 closest（jsdom 里 fireEvent(window) 也走这里），统一按"非输入"处理。
      if (target && typeof target.closest === 'function' && target.closest('input, textarea, [contenteditable="true"]')) return
      const now = Date.now()
      if (now - lastEscapeAtRef.current <= ESC_EXIT_WINDOW_MS) {
        event.preventDefault()
        onExit()
        return
      }
      lastEscapeAtRef.current = now
      notify('info', t('instanceDetail.consoleImmersiveEscHint'))
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [notify, onExit, picker, t])

  // basis：被父 split 指定份额（拖拽后的 ratio）；未指定走 flex-1 均分。
  const renderTree = (tree: ImmersivePaneTree, basis?: string): ReactNode => {
    if (tree.type === 'leaf') {
      const focused = tree.id === focusedPane.id
      const content = renderPane({ instanceId: tree.instanceId, paneId: tree.id, focused, onFocus: () => focusPane(tree.id) })
      // 实例详情只有宿主会话。顶栏已显示实例，无需重复标题与切换、最大化入口。
      if (singleInstance) return content
      return (
        <ImmersivePane
          key={tree.id}
          pane={tree}
          focused={focused}
          maximized={maximizedPaneId === tree.id}
          canClose={paneCount(visibleLayout) > 1}
          basis={basis}
          usePaneData={usePaneData}
          onFocus={() => focusPane(tree.id)}
          onReplace={singleInstance ? undefined : () => {
            setPicker({ kind: 'replace', paneId: tree.id })
            setPickerQuery('')
            setPickerIndex(0)
          }}
          onToggleMaximize={() => toggleMaximize(tree.id)}
          onClose={() => closePane(tree.id)}
        >
          {content}
        </ImmersivePane>
      )
    }
    const ratio = tree.ratio ?? 0.5
    return (
      <div
        key={`${tree.direction}-${paneLeaves(tree).map((pane) => pane.id).join('-')}`}
        style={{
          ...(basis ? { flex: `0 0 ${basis}` } : {}),
          display: 'grid',
          gridTemplateColumns: tree.direction === 'horizontal' ? `minmax(0, ${ratio}fr) 0.5rem minmax(0, ${1 - ratio}fr)` : undefined,
          gridTemplateRows: tree.direction === 'vertical' ? `minmax(0, ${ratio}fr) 0.5rem minmax(0, ${1 - ratio}fr)` : undefined,
        }}
        className="min-h-0 min-w-0 flex-1"
      >
        {renderTree(tree.first)}
        <PaneResizer direction={tree.direction} ratio={ratio} onResize={(next) => changeRatio(tree, next)} />
        {renderTree(tree.second)}
      </div>
    )
  }

  const pickerItems = instances
  const activePickerIndex = Math.min(pickerIndex, Math.max(0, pickerItems.length - 1))
  // 键盘高亮跟随滚动：↑↓ 选中项保持在可视区（WAI-ARIA combobox 惯例）。
  // scrollIntoView 带存在性守卫：jsdom 未实现该 API，测试环境不应炸。
  useEffect(() => {
    if (!picker) return
    const active = document.querySelector<HTMLElement>('[data-picker-option="true"][data-picker-active="true"]')
    active?.scrollIntoView?.({ block: 'nearest' })
  }, [activePickerIndex, picker])

  if (typeof document === 'undefined') return null

  return createPortal(
    <div
      data-testid="console-immersive-mode"
      data-terminal-theme={terminalTheme}
      ref={immersiveRootRef}
      tabIndex={-1}
      aria-label={t('instanceDetail.consoleImmersiveLabel')}
      style={terminalThemeVars(terminalTheme)}
      className="fixed inset-x-0 top-0 z-[100] flex h-[100dvh] max-h-[100dvh] min-h-[100dvh] flex-col overflow-hidden overscroll-none bg-[var(--terminal-bg)] text-[var(--terminal-fg)]"
    >
      <ImmersiveHeader
        instanceId={focusedPane.instanceId}
        singleHost={singleInstance}
        paneCount={paneCount(visibleLayout)}
        maxPanes={maxPanes}
        maximized={effectiveMaximizedPaneId !== null}
        onAdd={singleInstance ? undefined : () => requestSplit(pickSplitDirection())}
        onSplitHorizontal={() => requestSplit('horizontal')}
        onSplitVertical={() => requestSplit('vertical')}
        onExit={onExit}
        usePaneData={usePaneData}
      />

      <main className="relative flex min-h-0 flex-1 overflow-hidden bg-[var(--terminal-bg)] p-2 sm:p-3">
        <div className="flex min-h-0 min-w-0 flex-1">
          {renderTree(maximizedPane ?? visibleLayout)}
        </div>
      </main>

      <footer
        data-testid="console-immersive-status-bar"
        className="flex h-7 shrink-0 items-center gap-3 bg-[var(--terminal-status)] px-3 text-[11px] font-medium text-[var(--terminal-status-fg)]"
      >
        <FocusedConnection instanceId={(maximizedPane ?? focusedPane).instanceId} />
        {!singleInstance && (
          <span className="opacity-80">{t('instanceDetail.terminalStatusPaneCount', { count: paneCount(visibleLayout), max: maxPanes })}</span>
        )}
        <span className="ml-auto hidden opacity-80 sm:inline">{t('instanceDetail.terminalChromeLabel')}</span>
      </footer>

      <Dialog
        open={picker !== null}
        onOpenChange={(open) => {
          if (!open) {
            setPicker(null)
            setPickerQuery('')
          }
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{t('instanceDetail.consoleImmersivePickerTitle')}</DialogTitle>
            <DialogDescription>
              {picker?.kind === 'replace'
                ? t('instanceDetail.consoleImmersivePickerReplaceHint')
                : t('instanceDetail.consoleImmersivePickerSplitHint')}
            </DialogDescription>
          </DialogHeader>
          <input
            value={pickerQuery}
            onChange={(event) => {
              setPickerQuery(event.target.value)
              setPickerIndex(0)
            }}
            onKeyDown={(event) => {
              // 拾取器键盘化：↑↓ 移高亮、Enter 选中，全程不必碰鼠标。
              if (event.key === 'ArrowDown') {
                event.preventDefault()
                setPickerIndex((index) => Math.min(index + 1, pickerItems.length - 1))
              } else if (event.key === 'ArrowUp') {
                event.preventDefault()
                setPickerIndex((index) => Math.max(0, index - 1))
              } else if (event.key === 'Enter') {
                const picked = pickerItems[activePickerIndex]
                if (picked) {
                  event.preventDefault()
                  chooseInstance(picked.id)
                }
              }
            }}
            placeholder={t('instanceDetail.consoleImmersiveInstanceSearch')}
            aria-label={t('instanceDetail.consoleImmersiveInstanceSearch')}
            autoFocus
            className="h-10 w-full rounded-lg border bg-background px-3 text-sm outline-none focus:border-primary"
          />
          <div className="max-h-80 space-y-1 overflow-y-auto rounded-lg border bg-muted/20 p-1">
            {isSearchingInstances ? (
              <p className="px-3 py-4 text-sm text-muted-foreground">{t('common.loading')}</p>
            ) : pickerItems.length === 0 ? (
              <p className="px-3 py-4 text-sm text-muted-foreground">{t('instanceDetail.consoleImmersiveNoInstance')}</p>
            ) : (
              pickerItems.map((instance, index) => (
                <Button
                  key={instance.id}
                  type="button"
                  variant="invisible"
                  size="auto"
                  // 实例候选行：整行可点，无按钮外壳；data-* 钩子供键盘高亮与测试使用
                  data-picker-option="true"
                  data-picker-active={index === activePickerIndex ? 'true' : undefined}
                  onClick={() => chooseInstance(instance.id)}
                  className={cn(
                    'flex w-full items-center justify-between rounded-md px-3 py-2.5 text-left transition-colors hover:bg-accent',
                    index === activePickerIndex && 'bg-accent',
                  )}
                >
                  <span className="min-w-0 truncate font-medium">{instance.name}</span>
                  <span className="ml-3 shrink-0 font-mono text-xs text-muted-foreground">{instance.status}</span>
                </Button>
              ))
            )}
          </div>
          <DialogFooter>
            <Button variant="outline" size="sm" onClick={() => setPicker(null)}>{t('common.cancel')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>,
    document.body,
  )
}

function ImmersiveHeader({
  instanceId,
  singleHost,
  paneCount: count,
  maxPanes,
  maximized,
  onAdd,
  onSplitHorizontal,
  onSplitVertical,
  onExit,
  usePaneData,
}: {
  instanceId: number
  singleHost: boolean
  paneCount: number
  maxPanes: number
  maximized: boolean
  onAdd?: () => void
  onSplitHorizontal: () => void
  onSplitVertical: () => void
  onExit: () => void
  usePaneData?: (instanceId: number) => { instance?: ImmersiveInstanceBrief; metrics?: ImmersiveMetricsBrief }
}) {
  const { t } = useTranslation()
  // 实例详情与指标：取数在应用侧（hook 化查表器，pane 动态增删故无法预先取数）。
  // 未注入时用恒空的默认实现——**始终调用**，保持 hook 顺序稳定。
  const paneData = (usePaneData ?? emptyPaneData)(instanceId)
  const instance = paneData.instance
  const metrics = paneData.metrics
  const { tps } = readTickMetrics(metrics)
  const cpu = readInstanceCpu(metrics)
  const status = instance?.status
  const showMetrics = !singleHost || tps != null || metrics?.playersAvailable || cpu != null

  return (
    // 方案 A 命令枢纽条：单行 h-11——身份（状态点+实例名+状态徽章）| 指标段 | 动作组。
    // 去掉 JM logo、两行标题块与「沉浸工作台」装饰小字：沉浸态的屏幕是留给内容的。
    <header className="flex h-11 shrink-0 items-center gap-3 border-b border-[var(--terminal-border)] bg-[var(--terminal-chrome)] px-3 text-[var(--terminal-chrome-fg)] shadow-sm sm:px-4">
      <span className="flex min-w-0 items-center gap-2">
        <span
          aria-hidden
          className={cn('size-2 shrink-0 rounded-full', instance?.status === 'RUNNING' ? 'bg-[var(--terminal-status)]' : 'bg-[var(--terminal-chrome-muted)]')}
        />
        <b
          title={instance?.name}
          className={cn('font-mono text-[13px] text-[var(--terminal-chrome-fg)]', singleHost ? 'overflow-x-auto whitespace-nowrap [scrollbar-width:none]' : 'truncate')}
        >
          {instance?.name ?? `#${instanceId}`}
        </b>
        <span
          className={cn(
            'shrink-0 rounded px-1.5 py-px text-[10px] font-medium',
            !singleHost && 'hidden sm:inline',
            instance?.status === 'RUNNING' ? 'bg-black/10 text-[var(--terminal-chrome-fg)]' : 'bg-black/10 text-[var(--terminal-chrome-muted)]',
          )}
        >
          {status ? (singleHost ? t(`instances.${status.toLowerCase()}`, status) : status) : t('common.loading')}
        </span>
      </span>

      {showMetrics && (
        <span className={cn(
          'min-w-0 items-center gap-3 overflow-x-auto text-[var(--terminal-chrome-muted)]',
          singleHost ? 'hidden sm:flex' : 'flex',
        )}>
          {(!singleHost || tps != null) && <MetricSegment label="TPS" value={tps?.toFixed(1) ?? t('metrics.unavailable')} />}
          {(!singleHost || metrics?.playersAvailable) && <MetricSegment label={t('serverConsole.online')} value={metrics?.playersAvailable ? String(metrics.onlinePlayers) : t('metrics.unavailable')} />}
          {(!singleHost || cpu != null) && <MetricSegment label="CPU" value={cpu != null ? `${Math.round(cpu)}%` : '—'} />}
          {!singleHost && <MetricSegment label={t('instanceDetail.consoleImmersivePaneCount')} value={`${count}/${maxPanes}`} />}
        </span>
      )}

      <span className="ml-auto flex shrink-0 items-center gap-1.5">
        {onAdd && <>
          <HeaderAction icon={Plus} label={t('instanceDetail.consoleImmersiveAddPane')} onClick={onAdd} variant="primary" />
          <HeaderAction icon={PanelLeftClose} label={t('instanceDetail.consoleImmersiveSplitHorizontal')} onClick={onSplitHorizontal} disabled={maximized} iconOnly />
          <HeaderAction icon={PanelTop} label={t('instanceDetail.consoleImmersiveSplitVertical')} onClick={onSplitVertical} disabled={maximized} iconOnly />
        </>}
        <Button
          type="button"
          variant="invisible"
          size="auto"
          // 沉浸态顶栏的「退出」：深底上的描边控件，配色与边框由 className 决定（不走主题 token）
          aria-label={t('instanceDetail.consoleImmersiveExit')}
          onClick={onExit}
          className="ml-1 inline-flex h-10 min-w-10 items-center justify-center gap-1.5 rounded-md border border-black/15 bg-black/5 px-2.5 text-xs font-medium text-[var(--terminal-chrome-fg)] transition-colors hover:border-red-500/40 hover:bg-red-500/10 hover:text-red-700 sm:h-8"
        >
          <X className="size-3.5" />
          <span className="hidden sm:inline">{t('instanceDetail.consoleImmersiveExit')}</span>
        </Button>
      </span>
    </header>
  )
}

function HeaderAction({
  icon: Icon,
  label,
  onClick,
  disabled = false,
  variant = 'ghost',
  iconOnly = false,
}: {
  icon: LucideIcon
  label: string
  onClick: () => void
  disabled?: boolean
  /** 视觉层级（可用性走查）：primary=主动作（添加控制台），ghost=中性，danger=破坏/退出向。 */
  variant?: 'primary' | 'ghost' | 'danger'
  /** iconOnly：只渲染图标（aria-label/title 兜底语义），用于分屏类高频紧凑动作。 */
  iconOnly?: boolean
}) {
  return (
    <Button
      type="button"
      variant="invisible"
      size="auto"
      // 分屏操作：图标（可带文字）的紧凑控件，深底配色由 className 的三档变体决定
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
      className={cn(
        'inline-flex h-8 items-center justify-center gap-1.5 rounded-md px-2.5 text-[var(--terminal-chrome-fg)] transition-colors disabled:pointer-events-none disabled:opacity-35',
        variant === 'primary' && 'border border-transparent bg-[var(--terminal-chrome-fg)] font-medium text-[var(--terminal-chrome)] hover:opacity-85',
        variant === 'ghost' && 'border border-black/15 bg-black/5 hover:bg-black/10',
        variant === 'danger' && 'border border-black/15 bg-black/5 hover:border-red-500/40 hover:bg-red-500/10 hover:text-red-700',
      )}
    >
      <Icon className="size-4" />
      {!iconOnly && <span className="hidden text-xs font-medium sm:inline">{label}</span>}
    </Button>
  )
}

/** 顶栏指标段（方案 A 命令枢纽条）：无边框 label+mono 值，融入单行头部而非浮凸芯片。 */
function MetricSegment({ label, value }: { label: string; value: string }) {
  return (
    <span className="inline-flex shrink-0 items-baseline gap-1.5">
      <span className="whitespace-nowrap text-[11px] text-[var(--terminal-chrome-muted)]">{label}</span>
      <b className="whitespace-nowrap font-mono text-xs font-semibold tabular-nums text-[var(--terminal-chrome-fg)]">{value}</b>
    </span>
  )
}

function ImmersivePane({
  pane,
  focused,
  maximized,
  canClose,
  basis,
  onFocus,
  onReplace,
  onToggleMaximize,
  onClose,
  usePaneData,
  children,
}: {
  pane: ImmersivePaneLeaf
  focused: boolean
  maximized: boolean
  canClose: boolean
  /** 父 split 指定的份额（拖拽后的 ratio）；未指定走 flex-1 均分。 */
  basis?: string
  onFocus: () => void
  onReplace?: () => void
  onToggleMaximize: () => void
  onClose: () => void
  usePaneData?: (instanceId: number) => { instance?: ImmersiveInstanceBrief; metrics?: ImmersiveMetricsBrief }
  children: ReactNode
}) {
  const { t } = useTranslation()
  // 始终调用（未注入时用恒空默认实现），保持 hook 顺序稳定。
  const { instance } = (usePaneData ?? emptyPaneData)(pane.instanceId)
  const status = instance?.status ?? 'LOADING'

  return (
    <section
      data-testid={`console-immersive-pane-${pane.id}`}
      data-console-immersive-focused={focused ? 'true' : undefined}
      style={basis ? { flex: `0 0 ${basis}` } : undefined}
      className={cn(
        'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-panel)] shadow-sm transition-shadow',
        focused ? 'border-[var(--terminal-accent)] ring-1 ring-[var(--terminal-accent)]/30' : 'hover:border-[var(--terminal-fg)]/30',
      )}
      // Pointer Events 统一鼠标/触屏/触控笔：原先只听 mousedown，部分触屏浏览器
      // 点按 pane 根本不聚焦，分屏操作无从谈起。
      onPointerDownCapture={onFocus}
      onFocusCapture={onFocus}
    >
      <header className="flex h-10 shrink-0 items-center gap-3 border-b border-[var(--terminal-border)] bg-[var(--terminal-panel-2)] px-3">
        <span className={cn('size-2 shrink-0 rounded-full', status === 'RUNNING' ? 'bg-[var(--terminal-status)]' : 'bg-[var(--terminal-subtle)]')} />
        <div className="min-w-0 flex-1">
          <p className="truncate font-mono text-xs font-semibold text-[var(--terminal-fg-strong)]">{instance?.name ?? `#${pane.instanceId}`}</p>
          <p className="truncate text-[10px] text-[var(--terminal-muted)]">{status}</p>
        </div>
        {onReplace && <div className="flex shrink-0 items-center gap-1">
          <PaneAction label={t('instanceDetail.consoleImmersiveChangeInstance')} onClick={onReplace}>
            <RefreshCw className="size-3.5 shrink-0" />
            <span className="hidden px-0.5 text-[11px] font-medium sm:inline">{t('instanceDetail.consoleImmersiveChangeInstance')}</span>
          </PaneAction>
          <PaneAction label={maximized ? t('instanceDetail.consoleImmersiveRestore') : t('instanceDetail.consoleImmersiveMaximize')} onClick={onToggleMaximize}>
            {maximized ? <Minimize2 className="size-3.5" /> : <Maximize2 className="size-3.5" />}
          </PaneAction>
          {canClose && <PaneAction label={t('instanceDetail.consoleImmersiveClosePane')} onClick={onClose}><X className="size-3.5" /></PaneAction>}
        </div>}
      </header>
      <div className="min-h-0 min-w-0 flex-1 bg-[var(--terminal-bg)]">{children}</div>
    </section>
  )
}

function PaneAction({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <Button
      type="button"
      variant="invisible"
      size="auto"
      // 窗格操作（最大化/关闭）：纯图标小控件，min-h-7 与内距由 className 维持
      aria-label={label}
      title={label}
      onClick={onClick}
      // inline-flex 而非 grid：图标 + 文字两子元素要横排（grid 会叠成两行）。
      className="inline-flex min-h-7 items-center justify-center rounded-md px-1 text-[var(--terminal-muted)] transition-colors hover:bg-[var(--terminal-hover)] hover:text-[var(--terminal-fg-strong)]"
    >
      {children}
    </Button>
  )
}

/** 
 * 分屏拖拽条（可用性增强）：分割占比不再永远 50/50。
 *
 * Pointer Events 一套代码覆盖鼠标/触屏/触控笔；拖拽期间 setPointerCapture，
 * 指针出条体也不丢事件。份额换算以**父 split 容器**的实际尺寸为基准——
 * 嵌套分屏里每层的基准互不相同，不能用窗口尺寸。
 */
function PaneResizer({
  direction,
  ratio,
  onResize,
}: {
  direction: PaneSplitDirection
  ratio: number
  onResize: (next: number) => void
}) {
  const { t } = useTranslation()
  const drag = useRef<{ startPos: number; span: number; startRatio: number } | null>(null)

  const handlePointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    const parent = event.currentTarget.parentElement
    if (!parent) return
    const gutter = direction === 'horizontal' ? event.currentTarget.offsetWidth : event.currentTarget.offsetHeight
    const span = (direction === 'horizontal' ? parent.clientWidth : parent.clientHeight) - gutter
    if (span <= 0) return
    drag.current = {
      startPos: direction === 'horizontal' ? event.clientX : event.clientY,
      span,
      startRatio: ratio,
    }
    event.currentTarget.setPointerCapture?.(event.pointerId)
    event.preventDefault()
  }

  const handlePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    const state = drag.current
    if (!state) return
    const pos = direction === 'horizontal' ? event.clientX : event.clientY
    onResize(clampRatio(state.startRatio + (pos - state.startPos) / state.span))
  }

  const endDrag = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!drag.current) return
    drag.current = null
    event.currentTarget.releasePointerCapture?.(event.pointerId)
  }

  return (
    <div
      data-testid="console-immersive-resizer"
      role="separator"
      aria-orientation={direction === 'horizontal' ? 'vertical' : 'horizontal'}
      aria-label={t('instanceDetail.consoleImmersiveResize')}
      title={t('instanceDetail.consoleImmersiveResize')}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={endDrag}
      onPointerCancel={endDrag}
      onDoubleClick={() => onResize(0.5)}
      className={cn(
        'group relative z-10 shrink-0 touch-none transition-colors',
        direction === 'horizontal' ? 'w-2 cursor-col-resize hover:bg-[var(--terminal-hover)]' : 'h-2 cursor-row-resize hover:bg-[var(--terminal-hover)]',
      )}
    >
      <span
        aria-hidden
        className={cn(
          // 默认就可见（bg-white/15），hover 涨宽并上品牌色——「这里能拖」不靠猜。
          'absolute rounded-full bg-[var(--terminal-border)] transition-all group-hover:bg-[var(--terminal-accent)]',
          direction === 'horizontal'
            ? 'inset-y-2 left-1/2 w-[3px] -translate-x-1/2 group-hover:w-1'
            : 'inset-x-2 top-1/2 h-[3px] -translate-y-1/2 group-hover:h-1',
        )}
      />
    </div>
  )
}
