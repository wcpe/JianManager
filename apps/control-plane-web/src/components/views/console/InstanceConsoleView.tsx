import {
  useCallback,
  useDeferredValue,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent,
  type WheelEvent,
  type MouseEvent,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { Check, CircleAlert, CircleCheck, CircleX, Clock, Copy, History, Languages, ListFilter, Maximize2, Minimize2, Monitor, Palette, PanelRight, RotateCcw, Search, TriangleAlert, WrapText, ZoomIn, ZoomOut } from 'lucide-react'

import { cn } from '@jianmanager/ui'

import { copyToClipboard } from '@/lib/shared/clipboard'
import { loadCommandHistory, pushCommandHistory } from '@/lib/console/console-command-history'
import { consoleErrorLines, consoleLinesToText, filterConsoleLines } from '@/lib/console/console-filter'
import type { ConsoleLevelFilter } from '@/lib/console/console-filter'
import { findStartupSeq, mergeHistoryAndLive } from '@/lib/console/console-history'
import type { ConsoleHistoryState, HistoryJumpOutcome } from '@/lib/console/console-history'
import { applyPlayerChunk } from '@/lib/console/console-players'
import { findConsoleMatches } from '@/lib/console/console-search'
import type { ConsoleSearchMatch } from '@/lib/console/console-search'
import { useDirectorRender } from '@/lib/director/director-render'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import type { FetchTerminalCreds, TerminalSessionState } from '@/lib/console/terminal-session-manager'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Button } from '@jianmanager/ui/components/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { Separator } from '@jianmanager/ui/components/separator'
import { TooltipProvider } from '@jianmanager/ui/components/tooltip'
import { ConsoleCommandBar } from '@/components/views/console/ConsoleCommandBar'
import {
  ConsoleToolbarButton,
  ConsoleToolbarMoreMenu,
  ConsoleTooltip,
  consoleToolbarButtonClass,
  type ConsoleToolbarMoreActions,
} from '@/components/views/console/ConsoleToolbar'
import {
  ConsoleToolSidebar,
  DEFAULT_CONSOLE_TOOL_TABS,
  type ConsoleToolTabId,
} from '@/components/views/console/ConsoleToolSidebar'
import { ConsoleOutputView } from '@/components/views/console/ConsoleOutputView'
import type { ConsoleOutputHandle } from '@/components/views/console/ConsoleOutputView'
import { getTerminalTheme, terminalThemeVars, TERMINAL_THEMES, type TerminalThemeId } from '@/lib/console/terminal-themes'
import { useConsoleToolbarLayout, type ConsoleToolbarItemId } from '@/lib/console/console-toolbar'

/** 
 * 实例控制台：输出区（只读 DOM 虚拟列表）+ 命令栏（原生 input）。
 *
 * 取代原 `components/Terminal.tsx` 的 xterm 渲染壳。输入路径整体废弃——
 * 不再监听 `onData`、不再手工回显/退格/↑↓ 历史（那套在 stdin 管道上假装 pty 的仿造品）。
 *
 * 会话保活语义不变：WS 与行缓冲常驻 {@link terminalSessionManager}，
 * 本组件 mount 时 acquire + 订阅，卸载（含 `<Activity>` 隐藏）只退订，不断连、不丢缓冲。
 *
 * 本壳另承载两条依赖行模型的能力：
 * - ****：命令历史按实例持久化、在线玩家名（两路真实来源取并集）下传命令栏做补全
 * - ****：级别过滤（先过滤后搜索，使命中计数与屏上高亮一致）、复制范围菜单
 * - ****：历史回溯——DB 游标分页取更早日志 prepend 到缓冲之前，滚动锚定、
 *   回溯横幅、「跳到本次启动 / 时间点」定位（数据源分层见 console-history.ts）
 */

/** 
 * 「跳到时间点 / 本次启动」未能到达时的原因文案。
 *
 * 三种失败必须区分开：已回溯到库里最早、撞上单次回溯页数上限、请求失败。
 * 都塞一句「跳转失败」用户不知道该改时间、该再点一次、还是该看网络。
 */
const JUMP_FAILURE_KEY: Record<Exclude<HistoryJumpOutcome, 'reached'>, string> = {
  exhausted: 'instanceDetail.consoleJumpExhausted',
  capped: 'instanceDetail.consoleJumpCapped',
  failed: 'instanceDetail.consoleJumpFailed',
}

/** 级别过滤档位与其 i18n 标签。 */
const LEVEL_FILTERS: readonly {
  value: ConsoleLevelFilter
  labelKey: string
  tooltipKey: string
  icon: typeof ListFilter
}[] = [
  { value: 'all', labelKey: 'instanceDetail.consoleFilterAll', tooltipKey: 'instanceDetail.consoleToolbarFilterTipAll', icon: ListFilter },
  { value: 'warn', labelKey: 'instanceDetail.consoleFilterWarn', tooltipKey: 'instanceDetail.consoleToolbarFilterTipWarn', icon: TriangleAlert },
  { value: 'error', labelKey: 'instanceDetail.consoleFilterError', tooltipKey: 'instanceDetail.consoleToolbarFilterTipError', icon: CircleAlert },
]
/** 自动换行偏好键（可用性增强）：默认关，等高路径保持原行为。 */
const WRAP_PREF_KEY = 'console.wrapText'
const TERMINAL_FONT_MIN = 11
const TERMINAL_FONT_MAX = 20

function readWrapPref(): boolean {
  try { return localStorage.getItem(WRAP_PREF_KEY) === '1' } catch { return false }
}

/** TerminalPane 注入的终端操作回调（按钮渲染与菜单可点击执行共用同一组处理函数）。 */
export interface ConsoleToolbarHandlers {
  reconnect?: () => void
  redecode?: (encoding: 'gbk' | 'utf8') => void
  themeId?: TerminalThemeId
  onThemeChange?: (theme: TerminalThemeId) => void
  fullscreen?: boolean
  onFullscreenChange?: (next: boolean) => void
  onEnterImmersive?: () => void
}

export interface InstanceConsoleViewProps {
  instanceId: number
  /** 
   * 拉取一次性终端连接凭据（wsUrl + token）。**每次连接前现取**：
   * 一次性 token 首连即被 CP 消费失效，重连必须重取新 token，否则复用会 401。
   */
  fetchToken?: FetchTerminalCreds
  /** 实例非运行：命令栏禁用，但**保持连接**以看关服/崩溃输出。 */
  readOnly?: boolean
  /** token 正在加载中，显示占位而非尝试连接。 */
  isLoading?: boolean
  fontSize?: number
  /** 外层工具栏控制的搜索框开关。 */
  searchOpen?: boolean
  onSearchOpenChange?: (open: boolean) => void
  /** 
   * 会话保活：true=卸载（含 Activity 隐藏）只退订，
   * 连接与缓冲由连接管理器常驻；false（默认）=独立表面语义，卸载即释放会话
   * （未被控制台热集 pin 时）。
   */
  persistSession?: boolean
  /** 命令栏禁用原因（非 RUNNING 时的一行说明，spec §2.2）。 */
  disabledReason?: string
  /** 命令栏的直达动作（停机/崩溃态的「启动实例」按钮）。 */
  disabledAction?: ReactNode
  /** 沉浸工作台的深色表面变体。 */
  immersive?: boolean
  /** 
   * 在线玩家名册（补全候选的来源之一，应用侧 `useOnlinePlayers` 的结果）。
   * 与控制台输出解析出的 join/quit/list 名册取并集；缺省即只用后者兜底。
   */
  onlinePlayers?: readonly string[]
  /** 
   * 历史回溯控制器（应用侧 `useConsoleHistory` 的返回值）：
   * 含已加载历史行与 loadEarlier/loadUntil/findStartupTime/seqAtTime 等方法。
   */
  historyBacktrack: ConsoleHistoryState
  /** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
  onNotify?: (kind: 'success' | 'error', message: string) => void
  /** 由 TerminalPane 注入的终端操作回调（重连/重解/主题/全屏/专注）。 */
  toolbarActions?: ConsoleToolbarHandlers
  /** 调整输出字号（工具栏与排版卡片共用）。 */
  onFontSizeChange?: (size: number) => void
  /** 当前终端主题；缺省使用经典午夜。 */
  terminalTheme?: TerminalThemeId
}

export function InstanceConsoleView({
  instanceId,
  fetchToken,
  readOnly = false,
  isLoading = false,
  fontSize = 14,
  searchOpen,
  onSearchOpenChange,
  persistSession = false,
  disabledReason,
  disabledAction,
  immersive = false,
  onlinePlayers = [],
  historyBacktrack,
  onNotify,
  toolbarActions,
  onFontSizeChange,
  terminalTheme = 'midnight',
}: InstanceConsoleViewProps) {
  const { t } = useTranslation()
  const theme = getTerminalTheme(terminalTheme)
  const toolbarLayout = useConsoleToolbarLayout()
  /** 提示通道的局部别名，避免逐处重复 optional 链。 */
  const notify = useCallback((kind: 'success' | 'error', message: string) => onNotify?.(kind, message), [onNotify])

  // 行缓冲经 useSyncExternalStore 消费：快照引用稳定（缓冲内部缓存），
  // 订阅登记挂在管理器而非会话上，故「先订阅、后 acquire」与「会话被 LRU 淘汰」都不漏通知。
  const subscribe = useCallback(
    (onChange: () => void) => terminalSessionManager.subscribeLines(instanceId, onChange),
    [instanceId],
  )
  const getSnapshot = useCallback(() => terminalSessionManager.getLines(instanceId), [instanceId])
  const lines = useSyncExternalStore(subscribe, getSnapshot)
  const droppedCount = terminalSessionManager.getDroppedCount(instanceId)

  // 导播台节流：非激活场景的 WS 保活但**暂停落行**，
  // 输出由管理器累积，切回激活时一次性 flush。无 Provider 时恒激活（167 不变）。
  const { active: directorActive } = useDirectorRender()

  // 命令历史按实例持久化：初值从 localStorage 取，故刷新/重挂载后仍在。
  // 用 useState 惰性初值而非 effect 回填——effect 回填会先渲染一帧空历史，↑ 在那一帧按下即无效。
  const [history, setHistory] = useState<string[]>(() => loadCommandHistory(instanceId))
  const [toolSidebarOpen, setToolSidebarOpen] = useState(false)
  const [toolTabs, setToolTabs] = useState<ConsoleToolTabId[]>([...DEFAULT_CONSOLE_TOOL_TABS])
  const [activeToolTab, setActiveToolTab] = useState<ConsoleToolTabId>('history')
  const [draftRequest, setDraftRequest] = useState<{ value: string; token: number } | undefined>()
  const draftTokenRef = useRef(0)
  const [levelFilter, setLevelFilter] = useState<ConsoleLevelFilter>('all')
  // 自动换行偏好（可用性增强）：跨实例与刷新保留，默认关（等高路径零行为变化）。
  const [wrapText, setWrapText] = useState(readWrapPref)
  useEffect(() => {
    try { localStorage.setItem(WRAP_PREF_KEY, wrapText ? '1' : '0') } catch { /* 隐私模式忽略 */ }
  }, [wrapText])
  const outputRef = useRef<ConsoleOutputHandle>(null)
  /** 
   * 锚点选区的当前文本。
   *
   * 存 ref 而非 state：右键菜单点下去那一刻读一次就够，选区一动就重渲染整个控制台
   * 纯属浪费——输出区自己已经把高亮画好了。
   */
  const anchorSelectionRef = useRef('')

  const changeFontSize = useCallback(
    (delta: number) => {
      if (!onFontSizeChange) return
      onFontSizeChange(Math.max(TERMINAL_FONT_MIN, Math.min(TERMINAL_FONT_MAX, fontSize + delta)))
    },
    [fontSize, onFontSizeChange],
  )

  // 终端内用 Ctrl/Cmd + 加减号或 Ctrl/Cmd + 滚轮调整字号。保留修饰键是为了不吞掉
  // 命令输入里的普通加减号，也避免滚轮上下滚动日志时误触字号变化。
  const handleTerminalKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const target = event.target
    const editable = target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement
      || (target instanceof HTMLElement && target.isContentEditable)
    if (editable || !onFontSizeChange || !(event.ctrlKey || event.metaKey) || event.altKey) return
    // US 键盘的加号通常由 `=` 键配合 Shift 产生，但浏览器在 Ctrl+= 时
    // 常把 key 报成 `=`，两种形态都接受。
    const increase = event.key === '+' || event.key === '='
    const decrease = event.key === '-' || event.key === '_'
    if (!increase && !decrease) return
    event.preventDefault()
    changeFontSize(increase ? 1 : -1)
  }

  const handleTerminalWheel = (event: WheelEvent<HTMLDivElement>) => {
    const target = event.target instanceof Element ? event.target : null
    if (!target?.closest('[data-testid="console-output"]')) return
    if (!onFontSizeChange || !(event.ctrlKey || event.metaKey) || event.deltaY === 0) return
    event.preventDefault()
    changeFontSize(event.deltaY < 0 ? 1 : -1)
  }

  // ---- 会话订阅----
  useEffect(() => {
    if (isLoading || !fetchToken) return
    terminalSessionManager.acquire(instanceId, fetchToken)
    return () => {
      terminalSessionManager.detach(instanceId)
      // 独立表面（画布卡片等）卸载即释放；控制台 keep-alive 宿主下只退订。
      if (!persistSession) terminalSessionManager.release(instanceId)
    }
    // 故意不依赖 readOnly/fontSize：实例状态与字号变化不重建订阅、不断连。
  }, [fetchToken, instanceId, isLoading, persistSession])

  // 连接状态独立于输出缓冲订阅。连接中/已断开时继续让输入框可写，会造成命令只在本地回显、
  // 实际没有发到服务器的错觉，因此命令栏和工具栏都消费这一状态。
  // 会话管理器是状态真源。这里仅用一个版本号触发重渲染，避免把连接状态复制成
  // 另一份容易过期的 React 状态。
  const [, refreshSessionState] = useState(0)
  useEffect(() => {
    if (!fetchToken || isLoading) return
    return terminalSessionManager.onStateChange(instanceId, () => refreshSessionState((value) => value + 1))
  }, [fetchToken, instanceId, isLoading])

  const sessionState: TerminalSessionState =
    !fetchToken || isLoading ? (isLoading ? 'connecting' : 'connected') : terminalSessionManager.getState(instanceId) ?? 'connecting'

  const connectionBlocked = Boolean(fetchToken) && (isLoading || sessionState !== 'connected')
  const connectionLabel = isLoading || sessionState === 'connecting'
    ? t('instanceDetail.consoleConnectionConnecting')
    : sessionState === 'connected'
    ? t('instanceDetail.consoleConnectionConnected')
    : t('instanceDetail.consoleConnectionClosed')
  const connectionDotClass = isLoading || sessionState === 'connecting'
    ? 'animate-pulse bg-amber-400'
    : sessionState === 'connected'
    ? 'bg-emerald-400'
    : 'bg-rose-400'

  // 断线时把恢复动作放到命令栏旁边。用户不需要先理解工具栏布局，看到
  // 「终端已断开」就能直接恢复连接。连接中不显示按钮，避免重复拨号。
  const reconnectAction =
    connectionBlocked &&
    !isLoading &&
    sessionState !== 'connecting' &&
    toolbarActions?.reconnect ? (
      <Button
        type="button"
        size="xs"
        variant="outline"
        data-testid="console-reconnect-from-command-bar"
        onClick={toolbarActions.reconnect}
        className="border-[var(--terminal-border)] text-[var(--terminal-muted)] hover:text-[var(--terminal-fg-strong)]"
      >
        <RotateCcw className="mr-1 size-3" aria-hidden="true" />
        {t('instanceDetail.terminalReconnect')}
      </Button>
    ) : undefined

  useEffect(() => {
    terminalSessionManager.setPaused(instanceId, !directorActive)
  }, [directorActive, instanceId])

  // ---- 在线玩家（Tab 补全的候选来源，两路取并集）----
  // ①/players 聚合接口：权威名册，但依赖探针在位。取数在应用侧接线层，此处经 props 注入；
  //   页签隐藏时（Activity）effects 卸载，轮询自动停。
  // ②控制台输出里的 join/quit/list 行：零依赖兜底，探针没装时补全仍可用。
  // ②控制台输出里的 join/quit/list 行：零依赖兜底，探针没装时补全仍可用。
  const [parsedPlayers, setParsedPlayers] = useState<readonly string[]>([])
  useEffect(() => {
    if (isLoading || !fetchToken) return
    const names = new Set<string>()
    let pending = ''
    // 订阅原始流而非行快照：按整段增量解析，不用每来一行就重扫 5000 行缓冲。
    return terminalSessionManager.onOutput(instanceId, (text) => {
      const result = applyPlayerChunk(names, pending, text)
      pending = result.pending
      if (result.changed) setParsedPlayers([...names])
    })
    // 与会话订阅同依赖：onOutput 需要会话已存在，故必须排在 acquire 之后（effect 按声明序执行）。
  }, [fetchToken, instanceId, isLoading])

  const players = useMemo(() => {
    const merged = new Set(parsedPlayers)
    // 应用侧已按本实例过滤好名册（`/players` 是跨实例聚合，过滤属取数层职责）。
    for (const name of onlinePlayers) merged.add(name)
    return [...merged].sort((a, b) => a.localeCompare(b))
  }, [onlinePlayers, parsedPlayers])

  // ---- 命令提交 ----
  const submitCommand = useCallback(
    (line: string) => {
      if (readOnly || connectionBlocked) return
      // 回显与下发都在管理器内完成：回显必须落在常驻缓冲里，才能跨卸载留存。
      terminalSessionManager.sendCommand(instanceId, line)
      // 持久化写盘与内存态同源（相邻去重 + 500 条上限都在模块内）。
      setHistory(pushCommandHistory(instanceId, line))
    },
    [connectionBlocked, instanceId, readOnly],
  )

  const fillCommandDraft = useCallback((command: string) => {
    draftTokenRef.current += 1
    setDraftRequest({ value: command, token: draftTokenRef.current })
  }, [])

  // ---- 历史回溯（spec §4）----
  // 接缝取自行缓冲的最早保留时刻：未溢出时等于会话创建时刻；溢出后推进到首行，
  // 让 DB 补齐会话内被挤掉的那段日志（mergeHistoryAndLive 在边界去重）。
  //
  // 级别过滤刻意只在前端应用：的档位语义是「≥ 阈值」且**堆栈块整块保留**，而数据库
  // 的 `level` 是精确等值，传 `level=error` 会把同一异常的 stdout 堆栈帧（通常落 INFO）
  // 过滤掉，结果只剩没有调用栈的异常头。历史页先完整取回，再由 filterConsoleLines 保留块语义。
  // 取数（useConsoleHistory，含 DB 分页）在应用侧接线层，此处经 props 注入。

  /** 历史（DB，seq 为负）在前、实时缓冲在后，拼成一条连续的时间轴。 */
  const allLines = useMemo(() => mergeHistoryAndLive(historyBacktrack.lines, lines), [historyBacktrack.lines, lines])

  // ---- 级别过滤----
  // 过滤在搜索**之前**做：搜索命中计数必须与屏上可见的高亮一一对应，否则「第 3/7 项」
  // 里会有几项落在被滤掉的行上，↑↓ 跳过去看不到任何黄底。
  const visibleLines = useMemo(() => filterConsoleLines(allLines, levelFilter), [allLines, levelFilter])

  // ---- 定位：跳到本次启动 / 跳到时间点（spec §4.3）----
  const [jumpTarget, setJumpTarget] = useState<{ seq: number; token: number } | undefined>(undefined)
  const [jumping, setJumping] = useState(false)
  const [timeJumpOpen, setTimeJumpOpen] = useState(false)
  const [timeJumpValue, setTimeJumpValue] = useState('')
  // token 单调递增：连续两次跳到同一行时 seq 不变，靠它让输出区重新定位。
  const jumpTokenRef = useRef(0)

  const locateSeq = useCallback((seq: number) => {
    jumpTokenRef.current += 1
    setJumpTarget({ seq, token: jumpTokenRef.current })
  }, [])

  /** 定位到某个时刻：历史里有就落在第一条不早于它的行，否则落在内存缓冲首行。 */
  const locateTime = useCallback(
    (targetIso: string) => {
      const seq = historyBacktrack.seqAtTime(targetIso)
      if (seq !== null) {
        locateSeq(seq)
        return
      }
      // 目标晚于全部已加载历史 → 落点在内存缓冲那一段，定位到缓冲首行（会话起点）。
      const first = lines.at(0)
      if (first !== undefined) locateSeq(first.seq)
    },
    [historyBacktrack, lines, locateSeq],
  )

  /** 
   * 「跳到本次启动」：先在屏上找（缓冲 + 已加载历史，瞬时无请求），
   * 找不到再去库里问启动行的时间、一路回溯到那儿再定位（spec §4.3）。
   */
  const jumpToStartup = useCallback(async () => {
    const onScreen = findStartupSeq(allLines)
    if (onScreen !== null) {
      locateSeq(onScreen)
      return
    }
    setJumping(true)
    try {
      const time = await historyBacktrack.findStartupTime()
      if (!time) {
        notify('error', t('instanceDetail.consoleJumpStartupMissing'))
        return
      }
      const outcome = await historyBacktrack.loadUntil(time)
      if (outcome !== 'reached') {
        notify('error', t(JUMP_FAILURE_KEY[outcome]))
        return
      }
      locateTime(time)
    } finally {
      setJumping(false)
    }
  }, [allLines, historyBacktrack, locateSeq, locateTime, notify, t])

  /** 「跳到时间…」：一路回溯到覆盖该时刻，再定位到第一条不早于它的行。 */
  const jumpToTime = useCallback(
    async (targetIso: string) => {
      setJumping(true)
      try {
        const outcome = await historyBacktrack.loadUntil(targetIso)
        if (outcome !== 'reached') {
          notify('error', t(JUMP_FAILURE_KEY[outcome]))
          return
        }
        locateTime(targetIso)
        setTimeJumpOpen(false)
      } finally {
        setJumping(false)
      }
    },
    [historyBacktrack, locateTime, notify, t],
  )

  // ---- 搜索（把既有 xterm 搜索平移到行模型）----
  const [internalSearchOpen, setInternalSearchOpen] = useState(false)
  const searchVisible = searchOpen ?? internalSearchOpen
  // 输入框保持即时响应；实际搜索使用延迟值，避免每个字符都同步扫描整段日志并触发高亮重排。
  const [searchQuery, setSearchQuery] = useState('')
  const deferredSearchQuery = useDeferredValue(searchQuery)
  const [searchCurrentIndex, setSearchCurrentIndex] = useState(0)
  const searchInputRef = useRef<HTMLInputElement>(null)

  const matches = useMemo(
    () => findConsoleMatches(visibleLines, searchVisible ? deferredSearchQuery : ''),
    [deferredSearchQuery, searchVisible, visibleLines],
  )
  // 命中集随新日志涌入而变长，游标可能越界；钳制而不重置，使当前项尽量原地不动。
  const currentIndex = matches.length > 0 ? Math.min(searchCurrentIndex, matches.length - 1) : 0
  const currentMatch: ConsoleSearchMatch | undefined = matches[currentIndex]

  const setSearchVisible = useCallback(
    (open: boolean) => {
      if (searchOpen === undefined) setInternalSearchOpen(open)
      onSearchOpenChange?.(open)
    },
    [onSearchOpenChange, searchOpen],
  )

  useLayoutEffect(() => {
    if (!searchVisible) return
    searchInputRef.current?.focus()
    searchInputRef.current?.select()
  }, [searchVisible])

  const moveSearchMatch = (delta: number) => {
    if (matches.length === 0) return
    setSearchCurrentIndex((currentIndex + delta + matches.length) % matches.length)
  }

  const handleSearchKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault()
      setSearchVisible(false)
    } else if (event.key === 'Enter') {
      event.preventDefault()
      moveSearchMatch(event.shiftKey ? -1 : 1)
    }
  }

  // ---- 右键菜单 ----
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  // 菜单开启时按实际尺寸把落点收进视口，贴右/下边缘时向左/上收，避免溢出屏幕看不全。
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(null)
  useLayoutEffect(() => {
    if (!menu || !menuRef.current) {
      setMenuPos(null)
      return
    }
    const { offsetWidth: w, offsetHeight: h } = menuRef.current
    const margin = 8
    setMenuPos({
      left: Math.max(margin, Math.min(menu.x, window.innerWidth - w - margin)),
      top: Math.max(margin, Math.min(menu.y, window.innerHeight - h - margin)),
    })
  }, [menu])

  /** 
   * 全量文本一律取 `raw`：用户要的是原始日志，不是我们拆列重排过的（spec §1.1）。
   * 取 allLines 而非仅内存缓冲：用户刚往上回溯出来的历史也在屏上，「复制全部」漏掉它
   * 只会让人以为复制失败了（引入历史层后的必然口径）。
   */
  const allText = () => consoleLinesToText(allLines)

  /** 
   * 复制并给回执（硬约束）：成功/失败都 toast，不 void 掉返回值。
   * 面板常跑在 `http://<LAN-IP>:50100` 非安全上下文，copyToClipboard 内含 execCommand 兜底，
   * 但兜底也可能失败——静默失败会让用户以为复制成功、去粘贴才发现是空的。
   */
  const notifyCopy = async (text: string) => {
    if (!text) {
      notify('error', t('instanceDetail.consoleCopyNothing'))
      return
    }
    const ok = await copyToClipboard(text)
    if (ok) notify('success', t('common.copied'))
    else notify('error', t('common.copyFailed'))
  }

  const copySelection = () => {
    // 两种选区并存：跨行走锚点选区（区间文本由输出区从行缓冲取，屏幕外的行
    // 没有 DOM 节点故拿不到），同一行内仍是原生字符级选区。
    // 锚点选区一旦成立就会关掉原生选区，故它优先；为空时再退回读原生选区。
    void notifyCopy(anchorSelectionRef.current || (window.getSelection()?.toString() ?? ''))
  }

  /** 复制当前可见屏：行取自输出区的滚动位置反算，不含 overscan。 */
  const copyViewport = () => {
    void notifyCopy(consoleLinesToText(outputRef.current?.getVisibleLines() ?? []))
  }

  /** 仅复制错误行：ERROR 级 + 其完整堆栈块，不含命令回显/系统提示。 */
  const copyErrors = () => {
    void notifyCopy(consoleLinesToText(consoleErrorLines(allLines)))
  }

  const saveLog = () => {
    const text = allText()
    if (!text) {
      notify('error', t('instanceDetail.consoleCopyNothing'))
      return
    }
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `terminal-${instanceId}.log`
    a.click()
    URL.revokeObjectURL(url)
    notify('success', t('instanceDetail.consoleSavedLog'))
  }

  const handleMenuKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>('[role="menuitem"]'))
    const current = document.activeElement as HTMLElement | null
    const index = Math.max(0, items.findIndex((item) => item === current))
    if (event.key === 'Escape') {
      event.preventDefault()
      setMenu(null)
    } else if (event.key === 'ArrowDown') {
      event.preventDefault()
      items[(index + 1) % items.length]?.focus()
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      items[(index - 1 + items.length) % items.length]?.focus()
    }
  }

  const openMenu = (event: MouseEvent<HTMLDivElement>) => {
    event.preventDefault()
    setMenu({ x: event.clientX, y: event.clientY })
  }

  const hiddenCount = allLines.length - visibleLines.length
  const currentThemeId = toolbarActions?.themeId ?? terminalTheme

  // ---- 工具侧栏页签动作 ----
  const openToolSidebar = (tab: ConsoleToolTabId = 'toolbar') => {
    setToolTabs((prev) => {
      const base = prev.length > 0 ? prev : [...DEFAULT_CONSOLE_TOOL_TABS]
      return base.includes(tab) ? base : [...base, tab]
    })
    setActiveToolTab(tab)
    setToolSidebarOpen(true)
  }
  const closeToolTab = (tab: ConsoleToolTabId) => {
    const index = toolTabs.indexOf(tab)
    const nextTabs = toolTabs.filter((item) => item !== tab)
    if (nextTabs.length === 0) {
      setToolTabs([])
      setToolSidebarOpen(false)
      return
    }
    setToolTabs(nextTabs)
    if (activeToolTab === tab) {
      setActiveToolTab(nextTabs[Math.min(Math.max(index, 0), nextTabs.length - 1)] ?? nextTabs[0]!)
    }
  }
  const closeToolTabsLeft = (tab: ConsoleToolTabId) => {
    const index = toolTabs.indexOf(tab)
    if (index <= 0) return
    const remaining = toolTabs.slice(index)
    setToolTabs(remaining)
    if (!remaining.includes(activeToolTab)) setActiveToolTab(tab)
  }
  const closeToolTabsRight = (tab: ConsoleToolTabId) => {
    const index = toolTabs.indexOf(tab)
    if (index < 0 || index >= toolTabs.length - 1) return
    const remaining = toolTabs.slice(0, index + 1)
    setToolTabs(remaining)
    if (!remaining.includes(activeToolTab)) setActiveToolTab(tab)
  }
  const closeAllToolTabs = () => {
    setToolTabs([])
    setToolSidebarOpen(false)
  }

  /** 工具栏项真源：全部基于同一组回调声明，工具栏渲染与「更多」菜单点击共享行为。 */
  const toolbarItemNodes: Partial<Record<ConsoleToolbarItemId, (showText: boolean) => ReactNode>> = {
    filters: (showText) => (
      <div className="flex shrink-0 items-center gap-1">
        <div
          role="group"
          aria-label={t('instanceDetail.consoleFilterLabel')}
          className="flex shrink-0 items-center gap-0.5 rounded-md bg-[var(--terminal-hover)] p-0.5"
        >
          {LEVEL_FILTERS.map((option) => {
            const LevelIcon = option.icon
            const active = levelFilter === option.value
            return (
              <ConsoleTooltip key={option.value} label={t(option.tooltipKey)}>
                <Button
                  type="button"
                  variant="invisible"
                  size="auto"
                  onClick={() => setLevelFilter(option.value)}
                  aria-label={t(option.tooltipKey)}
                  aria-pressed={active}
                  className={cn(
                    'inline-flex items-center justify-center rounded transition-colors',
                    showText
                      ? 'h-8 gap-1 px-1.5 text-[11px] sm:h-6'
                      : 'size-7 p-0 sm:size-6',
                    active
                      ? 'bg-[var(--terminal-active)] text-[var(--terminal-fg-strong)]'
                      : 'text-[var(--terminal-muted)] hover:text-[var(--terminal-fg)]',
                  )}
                >
                  <LevelIcon className="size-3.5" />
                  {showText && <span className="whitespace-nowrap">{t(option.labelKey)}</span>}
                </Button>
              </ConsoleTooltip>
            )
          })}
        </div>
        {levelFilter !== 'all' && (
          <span
            data-testid="console-filter-hidden-count"
            title={t('instanceDetail.consoleFilterHidden', { count: hiddenCount })}
            className="shrink-0 font-mono text-[10px] tabular-nums text-[var(--terminal-subtle)]"
          >
            <span className="hidden sm:inline">{t('instanceDetail.consoleFilterHidden', { count: hiddenCount })}</span>
            <span className="sm:hidden">-{hiddenCount}</span>
          </span>
        )}
      </div>
    ),
    wrap: () => (
      <ConsoleToolbarButton
        label={`${t('instanceDetail.consoleWrapToggle')}：${wrapText ? t('instanceDetail.consoleWrapOn') : t('instanceDetail.consoleWrapOff')}`}
        text={`${t('instanceDetail.consoleWrapToggle')}：${wrapText ? t('instanceDetail.consoleWrapOn') : t('instanceDetail.consoleWrapOff')}`}
        showText
        active={wrapText}
        aria-pressed={wrapText}
        data-state={wrapText ? 'on' : 'off'}
        onClick={() => setWrapText((value) => !value)}
        icon={
          <span className="relative inline-flex size-4 items-center justify-center">
            <WrapText className={wrapText ? 'size-3.5 text-emerald-500' : 'size-3.5 text-muted-foreground'} />
            {wrapText ? (
              <CircleCheck className="absolute -right-1 -top-1 size-2.5 fill-background text-emerald-500" />
            ) : (
              <CircleX className="absolute -right-1 -top-1 size-2.5 fill-background text-muted-foreground" />
            )}
          </span>
        }
      />
    ),
    history: (showText) => (
      <ConsoleToolbarButton
        label={t('instanceDetail.terminalHistory')}
        showText={showText}
        active={toolSidebarOpen && activeToolTab === 'history'}
        onClick={() => openToolSidebar('history')}
        icon={<History className="size-3.5" />}
      />
    ),
    tools: (showText) => (
      <ConsoleToolbarButton
        label={t('instanceDetail.consoleToolbarSidebar')}
        showText={showText}
        active={toolSidebarOpen}
        onClick={() => (toolSidebarOpen ? setToolSidebarOpen(false) : openToolSidebar('toolbar'))}
        icon={<PanelRight className="size-3.5" />}
      />
    ),
    backtrack: (showText) => (
      <DropdownMenu>
        <ConsoleTooltip label={t('instanceDetail.consoleBacktrackMenu')}>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              size="auto"
              variant="ghost"
              aria-label={t('instanceDetail.consoleBacktrackMenu')}
              className={consoleToolbarButtonClass(showText)}
            >
              <Clock className="size-3.5" />
              {showText && <span className="whitespace-nowrap">{t('instanceDetail.consoleBacktrackShort')}</span>}
            </Button>
          </DropdownMenuTrigger>
        </ConsoleTooltip>
        <DropdownMenuContent align="start" className="min-w-48">
          <div className="px-2 py-1 text-[11px] leading-relaxed text-muted-foreground">
            <div>
              {t('instanceDetail.consoleBacktrackLayers', {
                memory: lines.length,
                database: historyBacktrack.rowCount,
              })}
            </div>
            {historyBacktrack.oldestTime && (
              <div>
                {t('instanceDetail.consoleBacktrackOldest', {
                  time: new Date(historyBacktrack.oldestTime).toLocaleString(),
                })}
              </div>
            )}
            <div className="text-[10px] text-muted-foreground/70">
              {t('instanceDetail.consoleBacktrackHint')}
            </div>
          </div>
          <DropdownMenuItem disabled={jumping} onClick={() => void jumpToStartup()}>
            {t('instanceDetail.consoleJumpToStartup')}
          </DropdownMenuItem>
          <DropdownMenuItem disabled={jumping} onClick={() => setTimeJumpOpen(true)}>
            {t('instanceDetail.consoleJumpToTime')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    ),
    search: (showText) => (
      <ConsoleToolbarButton
        label={t('instanceDetail.terminalSearchOpen', { defaultValue: '搜索终端' })}
        showText={showText}
        active={searchVisible}
        aria-pressed={searchVisible}
        onClick={() => setSearchVisible(!searchVisible)}
        icon={<Search className="size-3.5" />}
      />
    ),
    copy: (showText) => (
      <ConsoleToolbarButton
        label={t('instanceDetail.consoleToolbarCopyTip')}
        text={t('instanceDetail.consoleCopyMenu')}
        showText={showText}
        onClick={(event) => {
          const rect = event.currentTarget.getBoundingClientRect()
          setMenu({ x: rect.left, y: rect.bottom })
        }}
        icon={<Copy className="size-3.5" />}
      />
    ),
    ...(onFontSizeChange
      ? {
          fontSize: (showText) => (
            <div
              role="group"
              aria-label={t('instanceDetail.consoleToolbarFontSize')}
              className={cn(
                'flex shrink-0 items-center rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-input)]',
                showText ? 'h-8 gap-0.5 px-1 sm:h-7' : 'h-8 sm:h-7',
              )}
            >
              {showText && (
                <span className="px-0.5 text-[11px] text-[var(--terminal-muted)]">
                  {t('instanceDetail.consoleToolbarFontSize')}
                </span>
              )}
              <ConsoleTooltip label={t('instanceDetail.terminalFontDown')}>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={t('instanceDetail.terminalFontDown')}
                  onClick={() => changeFontSize(-1)}
                  className="size-7 rounded p-0 text-[var(--terminal-muted)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)] sm:size-6"
                >
                  <ZoomOut className="size-3.5" />
                </Button>
              </ConsoleTooltip>
              <span className="min-w-7 text-center font-mono text-[10px] tabular-nums text-[var(--terminal-muted)]">
                {fontSize}px
              </span>
              <ConsoleTooltip label={t('instanceDetail.terminalFontUp')}>
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  aria-label={t('instanceDetail.terminalFontUp')}
                  onClick={() => changeFontSize(1)}
                  className="size-7 rounded p-0 text-[var(--terminal-muted)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)] sm:size-6"
                >
                  <ZoomIn className="size-3.5" />
                </Button>
              </ConsoleTooltip>
            </div>
          ),
        }
      : {}),
    ...(toolbarActions?.reconnect
      ? {
          reconnect: (showText) => (
            <ConsoleToolbarButton
              label={t('instanceDetail.terminalReconnect')}
              showText={showText}
              onClick={toolbarActions.reconnect}
              icon={<RotateCcw className="size-3.5" />}
            />
          ),
        }
      : {}),
    ...(toolbarActions?.redecode
      ? {
          redecode: (showText) => (
            <DropdownMenu>
              <ConsoleTooltip label={t('instanceDetail.terminalRedecode')}>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    size="auto"
                    variant="ghost"
                    aria-label={t('instanceDetail.terminalRedecode')}
                    data-testid="terminal-redecode-trigger"
                    className={consoleToolbarButtonClass(showText)}
                  >
                    <Languages className="size-3.5" />
                    {showText && <span className="whitespace-nowrap">{t('instanceDetail.terminalRedecode')}</span>}
                  </Button>
                </DropdownMenuTrigger>
              </ConsoleTooltip>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  data-testid="terminal-redecode-gbk"
                  onClick={() => toolbarActions.redecode?.('gbk')}
                >
                  {t('instanceDetail.terminalRedecodeGbk')}
                </DropdownMenuItem>
                <DropdownMenuItem
                  data-testid="terminal-redecode-utf8"
                  onClick={() => toolbarActions.redecode?.('utf8')}
                >
                  {t('instanceDetail.terminalRedecodeUtf8')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          ),
        }
      : {}),
    ...(toolbarActions?.onThemeChange
      ? {
          theme: (showText) => (
            <DropdownMenu>
              <ConsoleTooltip label={t('instanceDetail.terminalTheme')}>
                <DropdownMenuTrigger asChild>
                  <Button
                    type="button"
                    size="auto"
                    variant="ghost"
                    aria-label={t('instanceDetail.terminalTheme')}
                    data-testid="terminal-theme-trigger"
                    className={consoleToolbarButtonClass(showText)}
                  >
                    <Palette className="size-3.5" />
                    {showText && <span className="whitespace-nowrap">{t('instanceDetail.terminalTheme')}</span>}
                  </Button>
                </DropdownMenuTrigger>
              </ConsoleTooltip>
              <DropdownMenuContent align="end" className="min-w-44">
                {TERMINAL_THEMES.map((item) => (
                  <DropdownMenuItem
                    key={item.id}
                    data-testid={`terminal-theme-${item.id}`}
                    onClick={() => toolbarActions.onThemeChange?.(item.id)}
                    className="gap-2"
                  >
                    <span className="inline-flex shrink-0 overflow-hidden rounded border border-border">
                      {item.swatches.map((color) => (
                        <span key={color} className="size-2.5" style={{ backgroundColor: color }} />
                      ))}
                    </span>
                    <span className="truncate">{t(item.labelKey)}</span>
                    {currentThemeId === item.id && <Check className="ml-auto size-3.5 shrink-0" />}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          ),
        }
      : {}),
    ...(toolbarActions?.onFullscreenChange
      ? {
          fullscreen: (showText) => (
            <ConsoleToolbarButton
              label={
                toolbarActions.fullscreen
                  ? t('instanceDetail.terminalExitFullscreen')
                  : t('instanceDetail.terminalFullscreen')
              }
              showText={showText}
              active={toolbarActions.fullscreen}
              aria-pressed={toolbarActions.fullscreen}
              onClick={() => toolbarActions.onFullscreenChange?.(!toolbarActions.fullscreen)}
              icon={
                toolbarActions.fullscreen
                  ? <Minimize2 className="size-3.5" />
                  : <Maximize2 className="size-3.5" />
              }
            />
          ),
        }
      : {}),
    ...(toolbarActions?.onEnterImmersive
      ? {
          immersive: (showText) => (
            <ConsoleToolbarButton
              label={t('instanceDetail.consoleImmersiveEnter')}
              showText={showText}
              onClick={toolbarActions.onEnterImmersive}
              icon={<Monitor className="size-3.5" />}
            />
          ),
        }
      : {}),
  }
  const shownToolbarItems = toolbarLayout.shown.filter((id) => toolbarItemNodes[id] !== undefined)
  const fontSizeIsShown = shownToolbarItems.includes('fontSize')

  const moreActions: ConsoleToolbarMoreActions = {
    levelFilter,
    onLevelFilterChange: setLevelFilter,
    wrapText,
    onWrapToggle: () => setWrapText((value) => !value),
    searchVisible,
    onSearchToggle: () => setSearchVisible(!searchVisible),
    onReconnect: toolbarActions?.reconnect,
    onRedecode: toolbarActions?.redecode,
    themeId: currentThemeId,
    onThemeChange: toolbarActions?.onThemeChange,
    fontSize,
    onFontSizeChange,
    fullscreen: toolbarActions?.fullscreen,
    onFullscreenChange: toolbarActions?.onFullscreenChange,
    onEnterImmersive: toolbarActions?.onEnterImmersive,
    onOpenHistory: () => openToolSidebar('history'),
    onOpenTools: () => openToolSidebar('toolbar'),
    onOpenToolbarSettings: () => openToolSidebar('toolbar'),
    onCopyViewport: copyViewport,
    onCopyBuffer: () => { void notifyCopy(allText()) },
    onCopyErrors: copyErrors,
    onSaveLog: saveLog,
    onJumpStartup: () => { void jumpToStartup() },
    onJumpTime: () => setTimeJumpOpen(true),
    jumpDisabled: jumping,
    memoryCount: lines.length,
    databaseCount: historyBacktrack.rowCount,
    oldestTime: historyBacktrack.oldestTime,
  }

  if (isLoading) {
    return (
      <div
        data-testid="terminal-workspace"
        data-terminal-layout="fixed-height"
        data-terminal-theme={theme.id}
        style={terminalThemeVars(theme.id)}
        className="relative flex h-full min-h-0 w-full min-w-0 items-center justify-center overflow-hidden rounded-lg border border-[var(--terminal-border)] bg-[var(--terminal-bg)] shadow-inner"
      >
        <div className="flex items-center gap-2 text-sm text-[var(--terminal-muted)]">
          <div className="h-4 w-4 animate-spin rounded-full border-2 border-gray-400 border-t-transparent" />
          {t('instanceDetail.connecting')}
        </div>
      </div>
    )
  }

  return (
    <div
      data-testid="console-workspace-shell"
      className="relative flex h-full min-h-0 w-full min-w-0 flex-1 flex-col gap-3 sm:flex-row sm:items-start"
      onKeyDown={handleTerminalKeyDown}
      onWheel={handleTerminalWheel}
    >
      {/* 一体壳：圆角深色面板把过滤条/输出区/命令栏包成一台连续终端，
          overflow-hidden 让子层边缘服从圆角，不再各自为政拼缝。 */}
      <div
        data-testid="terminal-workspace"
        data-terminal-layout="full-height"
        data-terminal-theme={theme.id}
        style={terminalThemeVars(theme.id)}
        className="relative flex h-full min-h-0 w-full min-w-0 flex-1 flex-col overflow-hidden rounded-lg border border-[var(--terminal-border)] bg-[var(--terminal-panel)] shadow-inner"
      >
      <div data-testid="terminal-output-shell" className="relative flex h-full min-h-0 flex-1 gap-0">
        {searchVisible && (
          <div
            role="search"
            aria-label={t('instanceDetail.terminalSearchOpen')}
            className="absolute left-2 top-2 z-20 flex max-w-[calc(100%-4rem)] items-center gap-2 rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-panel-2)] px-2 py-1 text-xs text-[var(--terminal-fg)] shadow-lg"
          >
            <input
              ref={searchInputRef}
              type="search"
              value={searchQuery}
              onChange={(event) => {
                setSearchQuery(event.target.value)
                setSearchCurrentIndex(0)
              }}
              onKeyDown={handleSearchKeyDown}
              aria-label={t('instanceDetail.terminalSearchInput')}
              placeholder={t('instanceDetail.terminalSearchPlaceholder')}
              className="h-7 w-52 max-w-[50vw] rounded border border-[var(--terminal-border)] bg-[var(--terminal-input)] px-2 text-xs text-[var(--terminal-fg-strong)] outline-none placeholder:text-[var(--terminal-subtle)] focus:border-[var(--terminal-accent)]"
            />
            <span role="status" aria-live="polite" className="whitespace-nowrap text-[var(--terminal-muted)]">
              {searchQuery.trim()
                ? t('instanceDetail.terminalSearchPosition', {
                    current: matches.length > 0 ? currentIndex + 1 : 0,
                    count: matches.length,
                  })
                : t('instanceDetail.terminalSearchReady')}
            </span>
            {/* 禁用态用 pointer-events-none 屏蔽指针：只降透明度时 hover 仍会点亮，
                变成「看起来能点、点了没反应」；指针事件既已屏蔽，cursor 声明必为死代码故不留。 */}
            <Button
              type="button"
              variant="invisible"
              size="auto"
              onClick={() => moveSearchMatch(-1)}
              disabled={matches.length === 0}
              aria-label={t('instanceDetail.terminalSearchPrevious')}
              className="rounded px-1.5 py-0.5 text-xs font-normal text-[var(--terminal-fg)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)] disabled:pointer-events-none disabled:opacity-40"
            >
              ↑
            </Button>
            <Button
              type="button"
              variant="invisible"
              size="auto"
              onClick={() => moveSearchMatch(1)}
              disabled={matches.length === 0}
              aria-label={t('instanceDetail.terminalSearchNext')}
              className="rounded px-1.5 py-0.5 text-xs font-normal text-[var(--terminal-fg)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)] disabled:pointer-events-none disabled:opacity-40"
            >
              ↓
            </Button>
            <Button
              type="button"
              variant="invisible"
              size="auto"
              onClick={() => setSearchVisible(false)}
              aria-label={t('instanceDetail.terminalSearchClose')}
              className="rounded px-1.5 py-0.5 text-xs font-normal text-[var(--terminal-muted)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)]"
            >
              x
            </Button>
          </div>
        )}

        <div className="flex min-w-0 flex-1 flex-col">
          {/* 单条终端工具栏：默认只放高频图标（过滤/搜索/回溯/重连/复制/全屏），
              其余收纳在「更多」菜单；用户可拖拽调整顺序与显隐，偏好持久化。 */}
          <div
            data-testid="terminal-output-toolbar"
            className="flex h-9 flex-none items-center gap-1 border-b border-[var(--terminal-border)] bg-[var(--terminal-panel)] px-1 text-[11px] text-[var(--terminal-muted)] sm:h-8 sm:px-1.5"
          >
            {fetchToken && (
              <div
                data-testid="terminal-connection-state"
                role="status"
                aria-label={connectionLabel}
                title={connectionLabel}
                className="flex shrink-0 items-center gap-1 rounded px-1.5 py-1 text-[10px] text-[var(--terminal-muted)]"
              >
                <span aria-hidden className={cn('size-1.5 rounded-full', connectionDotClass)} />
                <span className="hidden whitespace-nowrap md:inline">{connectionLabel}</span>
              </div>
            )}
            {onFontSizeChange && !fontSizeIsShown && (
              <div
                data-testid="terminal-font-quick-controls"
                role="group"
                aria-label={t('instanceDetail.consoleToolbarFontSize')}
                title={t('instanceDetail.terminalFontShortcutHint')}
                className="flex shrink-0 items-center rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-input)]"
              >
                <ConsoleTooltip label={t('instanceDetail.terminalFontDown')}>
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    aria-label={t('instanceDetail.terminalFontDown')}
                    data-testid="terminal-font-decrease"
                    onClick={() => changeFontSize(-1)}
                    className="size-7 rounded p-0 text-[var(--terminal-muted)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)] sm:size-6"
                  >
                    <ZoomOut className="size-3.5" />
                  </Button>
                </ConsoleTooltip>
                <span data-testid="terminal-font-size-value" className="min-w-7 px-0.5 text-center font-mono text-[10px] tabular-nums text-[var(--terminal-muted)]">
                  {fontSize}px
                </span>
                <ConsoleTooltip label={t('instanceDetail.terminalFontUp')}>
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    aria-label={t('instanceDetail.terminalFontUp')}
                    data-testid="terminal-font-increase"
                    onClick={() => changeFontSize(1)}
                    className="size-7 rounded p-0 text-[var(--terminal-muted)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)] sm:size-6"
                  >
                    <ZoomIn className="size-3.5" />
                  </Button>
                </ConsoleTooltip>
              </div>
            )}
            <TooltipProvider delayDuration={100} skipDelayDuration={0}>
              <div
                data-toolbar-align={toolbarLayout.align}
                data-toolbar-mode={toolbarLayout.displayMode}
                className={cn(
                  'scrollbar-none flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto sm:gap-1',
                  toolbarLayout.align === 'right' && 'justify-end',
                )}
              >
                {shownToolbarItems.map((id) => {
                  const mode = toolbarLayout.itemDisplayModes[id] ?? toolbarLayout.displayMode
                  const item = toolbarItemNodes[id]?.(mode === 'icon-text')
                  return (
                    <div key={id} data-console-toolbar-item={id} className="flex shrink-0 items-center">
                      {item}
                    </div>
                  )
                })}
              </div>
              <div className="flex shrink-0 items-center">
                <ConsoleToolbarMoreMenu {...moreActions} />
              </div>
            </TooltipProvider>
          </div>
          <ConsoleOutputView
            ref={outputRef}
            lines={visibleLines}
            droppedCount={droppedCount}
            fontSize={fontSize}
            ansiPalette={theme.ansi}
            matches={matches}
            currentMatch={currentMatch}
            filterActive={levelFilter !== 'all'}
            onContextMenu={openMenu}
            onNotify={notify}
            onSelectionChange={(text) => {
              anchorSelectionRef.current = text
            }}
            logNamePrefix={`terminal-${instanceId}`}
            onLoadEarlier={historyBacktrack.loadEarlier}
            history={
              historyBacktrack.loading || historyBacktrack.error || historyBacktrack.exhausted || historyBacktrack.retryRequired
                ? {
                    loading: historyBacktrack.loading,
                    exhausted: historyBacktrack.exhausted,
                    retryRequired: historyBacktrack.retryRequired,
                    rowCount: historyBacktrack.rowCount,
                    memoryCount: lines.length,
                    oldestTime: historyBacktrack.oldestTime,
                    error: historyBacktrack.error,
                  }
                : undefined
            }
            jumpTarget={jumpTarget}
            immersive={immersive}
            wrap={wrapText}
          />
        </div>

      </div>

      <ConsoleCommandBar
        disabled={readOnly || connectionBlocked}
        disabledReason={connectionBlocked ? connectionLabel : readOnly ? disabledReason : undefined}
        action={connectionBlocked ? reconnectAction : disabledAction}
        onSubmit={submitCommand}
        history={history}
        draftRequest={draftRequest}
        players={players}
        fontSize={fontSize}
        immersive={immersive}
      />

      {/* 右键菜单：portal 到 body——控制台/路由壳带 transform（will-change/matrix），
          fixed 的包含块会被劫持为该祖先，视口坐标整体偏移；出壳后 fixed 才真正相对视口。 */}
      {menu &&
        createPortal(
          <>
            <div
              className="fixed inset-0 z-20"
              onClick={() => setMenu(null)}
              onContextMenu={(e) => {
                e.preventDefault()
                setMenu(null)
              }}
            />
            <div
              ref={menuRef}
              role="menu"
              aria-label={t('instanceDetail.terminalMenu')}
              tabIndex={-1}
              onKeyDown={handleMenuKeyDown}
              className="fixed z-30 min-w-36 rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-panel-2)] py-1 text-sm text-[var(--terminal-fg)] shadow-lg"
              style={{
                ...terminalThemeVars(theme.id),
                left: menuPos?.left ?? menu.x,
                top: menuPos?.top ?? menu.y,
              }}
            >
              <button
                type="button"
                role="menuitem"
                className="block w-full px-3 py-1 text-left hover:bg-[var(--terminal-active)]"
                onClick={() => {
                  copySelection()
                  setMenu(null)
                }}
              >
                {t('instanceDetail.terminalCopySelection')}
              </button>
              {/* 复制范围：排障时要贴的往往不是「全部」——可见屏对应「我正看着的这段」，
                  仅错误行对应「把异常发给别人」，两者都比 5000 行全量更常用。 */}
              <button
                type="button"
                role="menuitem"
                className="block w-full px-3 py-1 text-left hover:bg-[var(--terminal-active)]"
                onClick={() => {
                  copyViewport()
                  setMenu(null)
                }}
              >
                {t('instanceDetail.consoleCopyViewport')}
              </button>
              <button
                type="button"
                role="menuitem"
                className="block w-full px-3 py-1 text-left hover:bg-[var(--terminal-active)]"
                onClick={() => {
                  void notifyCopy(allText())
                  setMenu(null)
                }}
              >
                {t('instanceDetail.consoleCopyBuffer')}
              </button>
              <button
                type="button"
                role="menuitem"
                className="block w-full px-3 py-1 text-left hover:bg-[var(--terminal-active)]"
                onClick={() => {
                  copyErrors()
                  setMenu(null)
                }}
              >
                {t('instanceDetail.consoleCopyErrors')}
              </button>
              <button
                type="button"
                role="menuitem"
                className="block w-full px-3 py-1 text-left hover:bg-[var(--terminal-active)]"
                onClick={() => {
                  saveLog()
                  setMenu(null)
                }}
              >
                {t('instanceDetail.consoleSaveLog')}
              </button>
              {/* 菜单项之间的纯装饰分隔线。控制台是深色自定义表面，只保留原来的半透明白描边色 */}
              <Separator decorative className="my-1 bg-[var(--terminal-border)]" />
              <button
                type="button"
                role="menuitem"
                className="block w-full px-3 py-1 text-left hover:bg-[var(--terminal-active)]"
                onClick={() => {
                  terminalSessionManager.clearLines(instanceId)
                  setMenu(null)
                }}
              >
                {t('instanceDetail.terminalClear')}
              </button>
            </div>
          </>,
          document.body,
        )}

      {/* 「跳到时间…」：表单交互一律模态承载（.claude/rules/ui-modals.md），
          不在页面里就地展开一段输入框把日志区顶开。单字段短表单，无需滚动壳。 */}
      <Dialog open={timeJumpOpen} onOpenChange={setTimeJumpOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>{t('instanceDetail.consoleJumpTimeTitle')}</DialogTitle>
            <DialogDescription>{t('instanceDetail.consoleJumpTimeHint')}</DialogDescription>
          </DialogHeader>
          <form
            onSubmit={(event) => {
              event.preventDefault()
              // datetime-local 给的是无时区本地时间串；经 Date 解析成本地时刻再转 ISO，
              // 与后端按 RFC3339 比较的语义对齐（直接把裸串当 ISO 会偏一个时区）。
              const parsed = new Date(timeJumpValue)
              if (Number.isNaN(parsed.getTime())) {
                notify('error', t('instanceDetail.consoleJumpTimeInvalid'))
                return
              }
              void jumpToTime(parsed.toISOString())
            }}
          >
            <label className="block space-y-1 text-sm">
              <span className="text-muted-foreground">{t('instanceDetail.consoleJumpTimeLabel')}</span>
              <input
                type="datetime-local"
                step="1"
                value={timeJumpValue}
                onChange={(event) => setTimeJumpValue(event.target.value)}
                aria-label={t('instanceDetail.consoleJumpTimeLabel')}
                className="h-9 w-full rounded-md border bg-background px-2 text-sm outline-none focus:border-primary"
              />
            </label>
            <DialogFooter className="mt-4">
              <Button type="button" variant="outline" size="sm" onClick={() => setTimeJumpOpen(false)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" size="sm" disabled={jumping || !timeJumpValue}>
                {jumping ? t('instanceDetail.consoleJumpSearching') : t('instanceDetail.consoleJumpConfirm')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      </div>

        {toolSidebarOpen && (
          <ConsoleToolSidebar
            openTabs={toolTabs}
            activeTab={activeToolTab}
            onActiveTabChange={setActiveToolTab}
            onCloseTab={closeToolTab}
            onCloseTabsLeft={closeToolTabsLeft}
            onCloseTabsRight={closeToolTabsRight}
            onCloseAllTabs={closeAllToolTabs}
            onClose={() => setToolSidebarOpen(false)}
            history={history}
            onFillCommand={fillCommandDraft}
            onExecuteCommand={readOnly ? undefined : submitCommand}
            fontSize={fontSize}
            onFontSizeChange={(size) => onFontSizeChange?.(Math.min(20, Math.max(11, size)))}
            wrapText={wrapText}
            onWrapTextChange={setWrapText}
          />
        )}
    </div>
  )
}
