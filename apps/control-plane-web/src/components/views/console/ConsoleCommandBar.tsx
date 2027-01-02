import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ClipboardEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import { usePhoneScreen } from '@/lib/hooks/use-narrow-workspace'
import { useInstanceDraft } from '@/lib/console/use-instance-draft'
import { useTranslation } from 'react-i18next'
import { CornerDownLeft, History, Terminal as TerminalIcon, User } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { cn } from '@jianmanager/ui'

import { searchCommandHistory } from '@/lib/console/console-command-history'
import type { CommandHistoryMatch } from '@/lib/console/console-command-history'
import { applyCommonPrefix, applyCompletion, computeCompletion } from '@/lib/console/console-completion'
import type { CompletionState } from '@/lib/console/console-completion'

/** 
 * 控制台命令栏（spec §2.2智能输入）：原生 `<textarea>`。
 *
 * 之所以必须是原生控件：Worker 给的是 stdin 管道而不是 pty，旧实现只能在 xterm 的
 * `onData` 里手工重建行编辑器——逐字符回显、手工退格、手工 ↑↓——结果长着终端的样子
 * 却没有终端的能力（← 只会往 stdin 发 `ESC[D`、readline 键全失效、输入法组合过程被打乱）。
 * 换成原生 textarea，**行编辑 / 输入法 / 粘贴 / 撤销全部免费获得**。
 *
 * 本组件补浏览器不给、而排障确实需要的几样：
 * - readline 惯用键（`Ctrl+A/E/W/U`）与 ↑↓ 历史
 * - `Ctrl+R` 模糊搜索历史（历史的持久化由宿主负责，此处只消费 `history`）
 * - 候选式 Tab 补全：**多候选时只推进到公共前缀 + 开候选列表，绝不盲补第一个**
 * - 多行粘贴保护：≥2 行先问「逐行发送 / 仅首行 / 取消」，不一股脑连发
 */

export interface ConsoleCommandBarProps {
  /** 非 RUNNING 即禁用（spec §2.2）。 */
  disabled?: boolean
  /** 禁用原因（一行说明，与禁用同时出现，不让用户猜为什么输不进去）。 */
  disabledReason?: string
  /** 直达动作（停机/崩溃态的「启动实例」按钮等）。 */
  action?: ReactNode
  /** 提交整行。**不含行尾**：Worker 侧写 stdin 时自行补换行。 */
  onSubmit: (line: string) => void
  /** 命令历史（旧→新）。↑ 从最新一条开始回溯；`^R` 在其上模糊搜索。 */
  history?: readonly string[]
  /** 
   * 在线玩家名（第二段补全的候选）。
   *
   * **必须来自真实来源**（`/players` 在线聚合 + 控制台 join/quit/list 行），
   * 本组件不内置任何玩家名——补出一个不存在的玩家只会让命令白跑一趟。
   */
  players?: readonly string[]
  fontSize?: number
  /** 沉浸工作台使用固定深色表面，避免亮色主题把命令栏渲成白底白字。 */
  immersive?: boolean
  /** 外部请求把命令放入草稿并聚焦输入框，不自动执行。 */
  draftRequest?: { value: string; token: number }
}

/** 从光标向前删一个词（先吃空白、再吃非空白），返回新值与新光标位。 */
function deleteWordBefore(value: string, caret: number): { value: string; caret: number } {
  let at = caret
  // `at > 0` 保证下标在界内；用 charAt 取字符，省掉一次判空（越界只会拿到空串，不会走到）。
  while (at > 0 && /\s/.test(value.charAt(at - 1))) at--
  while (at > 0 && !/\s/.test(value.charAt(at - 1))) at--
  return { value: value.slice(0, at) + value.slice(caret), caret: at }
}

/** 
 * 把粘贴文本切成待发送行。
 *
 * 尾部空行丢弃：从别处复制的一条命令常带尾随换行（`stop\n`），那仍是**一行**，
 * 不该弹确认；中间的空行同样丢弃（往 MC 送空命令只会刷 Unknown command）。
 */
function splitPastedLines(text: string): string[] {
  return text
    .split(/\r\n|\r|\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0)
}

/** 把编辑区内容拆成待发送命令，保留非空行的原始空白。 */
function splitCommandLines(text: string): string[] {
  return text.split(/\r\n|\r|\n/).filter((line) => line.trim().length > 0)
}

const COMPLETION_ICON: Record<CompletionState['kind'], typeof TerminalIcon> = {
  command: TerminalIcon,
  player: User,
  selector: User,
}

export function ConsoleCommandBar({
  disabled = false,
  disabledReason,
  action,
  onSubmit,
  history = [],
  players = [],
  fontSize = 14,
  immersive = false,
  draftRequest,
}: ConsoleCommandBarProps) {
  const { t } = useTranslation()
  const phone = usePhoneScreen()
  const inputRef = useRef<HTMLTextAreaElement>(null)
  const [value, setValue] = useState('')
  /** 历史游标：-1 = 正在编辑草稿，≥0 = 指向 history 的下标。 */
  const [historyIndex, setHistoryIndex] = useState(-1)
  const draftRef = useRef('')
  const appliedDraftToken = useRef<number | undefined>(undefined)
  /** 需要在 value 落定后设置的光标位（React 受控 input 无法在 setState 同步设选区）。 */
  const pendingCaretRef = useRef<number | null>(null)

  // ----：Tab 补全候选 ----
  const [completion, setCompletion] = useState<{ state: CompletionState; index: number } | null>(null)
  // ----：^R 反向历史搜索 ----
  const [reverseSearch, setReverseSearch] = useState<{ query: string; index: number } | null>(null)
  const reverseInputRef = useRef<HTMLInputElement>(null)
  // ----：多行粘贴确认 ----
  /** 模态框接管焦点前固定替换区间，编辑粘贴内容时只更新文本。 */
  const [paste, setPaste] = useState<{ text: string; start: number; end: number } | null>(null)
  const pastedText = paste?.text ?? ''
  const dirty = !!(value.trim() || pastedText.trim())
  useInstanceDraft('command', dirty)
  const pastedLines = paste ? splitCommandLines(pastedText) : []

  useEffect(() => {
    const caret = pendingCaretRef.current
    if (caret == null) return
    pendingCaretRef.current = null
    inputRef.current?.setSelectionRange(caret, caret)
  }, [value, paste])

  useEffect(() => {
    // 页签恢复可见时会重连 effect，已消费的指令不能覆盖用户后续编辑。
    if (!draftRequest || draftRequest.token === appliedDraftToken.current) return
    appliedDraftToken.current = draftRequest.token
    setValue(draftRequest.value)
    setHistoryIndex(-1)
    draftRef.current = draftRequest.value
    setCompletion(null)
    pendingCaretRef.current = draftRequest.value.length
    inputRef.current?.focus()
  }, [draftRequest])

  const reverseSearchOpen = reverseSearch !== null
  useLayoutEffect(() => {
    if (reverseSearchOpen) reverseInputRef.current?.focus()
  }, [reverseSearchOpen])

  const applyEdit = useCallback((next: string, caret: number) => {
    setValue(next)
    pendingCaretRef.current = caret
  }, [])

  const submitLine = useCallback(
    (line: string) => {
      // 空行不下发：往 MC 控制台送空命令只会刷一条无意义的 Unknown command。
      if (!line.trim()) return
      onSubmit(line)
    },
    [onSubmit],
  )

  const submit = useCallback(() => {
    const lines = splitCommandLines(value)
    if (lines.length === 0) return
    for (const line of lines) submitLine(line)
    setValue('')
    setHistoryIndex(-1)
    setCompletion(null)
    draftRef.current = ''
  }, [submitLine, value])

  const navigateHistory = useCallback(
    (delta: -1 | 1) => {
      if (history.length === 0) return
      if (historyIndex === -1) {
        if (delta === 1) return // 已在草稿，↓ 无处可去
        draftRef.current = value
        // history.length === 0 已在函数开头返回，末条必存在（判空仅为收窄类型）。
        const latest = history.at(-1)
        if (latest === undefined) return
        setHistoryIndex(history.length - 1)
        applyEdit(latest, latest.length)
        return
      }
      const next = historyIndex + delta
      if (next < 0) return // 已到最早一条，继续 ↑ 不动
      if (next >= history.length) {
        setHistoryIndex(-1)
        applyEdit(draftRef.current, draftRef.current.length)
        return
      }
      // next 已被上面两个边界分支夹在 [0, history.length) 内，取不到属不可达分支。
      const nextLine = history[next]
      if (nextLine === undefined) return
      setHistoryIndex(next)
      applyEdit(nextLine, nextLine.length)
    },
    [applyEdit, history, historyIndex, value],
  )

  const acceptCompletion = (candidate: string) => {
    if (!completion) return
    const next = applyCompletion(value, completion.state, candidate)
    applyEdit(next.value, next.caret)
    setCompletion(null)
    inputRef.current?.focus()
  }

  const handleTab = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    const input = event.currentTarget
    // 已开候选：Tab 在候选间下移（显式动作，不是盲补）。
    if (completion) {
      event.preventDefault()
      setCompletion({ ...completion, index: (completion.index + 1) % completion.state.candidates.length })
      return
    }
    const caret = input.selectionStart ?? input.value.length
    const state = computeCompletion(input.value, caret, players)
    // 无候选就把 Tab 交还浏览器（焦点移走），不吞掉无障碍键。
    if (!state) return
    event.preventDefault()

    if (state.candidates.length === 1) {
      // 唯一候选直接补：这不是「盲补」，是无歧义。
      const only = state.candidates.at(0)
      if (only === undefined) return
      const next = applyCompletion(input.value, state, only)
      applyEdit(next.value, next.caret)
      setCompletion(null)
      return
    }
    // 多候选：只推进到**所有候选都认的公共前缀**，其余交给用户选（「不盲补」）。
    const advanced = applyCommonPrefix(input.value, state)
    if (advanced) {
      applyEdit(advanced.value, advanced.caret)
      const refreshed = computeCompletion(advanced.value, advanced.caret, players)
      setCompletion(refreshed ? { state: refreshed, index: 0 } : null)
      return
    }
    setCompletion({ state, index: 0 })
  }

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    // 输入法组合期间一律不拦截：组合中的 Enter 是「确认候选词」，抢走就会把拼音
    // 当命令提交、并让候选框里的字重复回显——正是行缓冲方案要消灭的那类病。
    if (event.nativeEvent.isComposing) return

    const input = event.currentTarget
    const caret = input.selectionStart ?? input.value.length

    if (event.key === 'Tab' && !event.ctrlKey && !event.altKey && !event.metaKey) {
      handleTab(event)
      return
    }

    // Shift+Enter 保留 textarea 默认行为插入换行；Ctrl/Cmd+Enter 无论是否有补全候选都直接发送。
    if (event.key === 'Enter' && event.shiftKey) return
    if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
      event.preventDefault()
      submit()
      return
    }

    // ^R 打开历史模糊搜索。Ctrl+R 是浏览器刷新键，但（不同于 Ctrl+W/T/N）可被 preventDefault
    // 拦下；命令栏聚焦时把它借给 readline 语义，符合用户在终端里的肌肉记忆。
    if (event.ctrlKey && !event.altKey && !event.metaKey && event.key.toLowerCase() === 'r') {
      event.preventDefault()
      setCompletion(null)
      setReverseSearch({ query: '', index: 0 })
      return
    }

    if (completion) {
      const { candidates } = completion.state
      if (event.key === 'ArrowDown') {
        event.preventDefault()
        setCompletion({ ...completion, index: (completion.index + 1) % candidates.length })
        return
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault()
        setCompletion({ ...completion, index: (completion.index - 1 + candidates.length) % candidates.length })
        return
      }
      if (event.key === 'Enter') {
        // 候选列表开着时 Enter 是「确认候选」而非「提交命令」：否则用户刚打开候选就
        // 误提交一条半截命令。要提交先 Esc 关列表。
        event.preventDefault()
        // 候选集恒非空（computeCompletion 对空候选返回 null），index 又由取模维持在界内，
        // 取不到属不可达分支。
        const candidate = candidates[completion.index]
        if (candidate !== undefined) acceptCompletion(candidate)
        return
      }
      if (event.key === 'Escape') {
        event.preventDefault()
        setCompletion(null)
        return
      }
    }

    if (event.key === 'Enter') {
      event.preventDefault()
      submit()
      return
    }
    if (event.key === 'ArrowUp' && !event.altKey && !event.ctrlKey && !event.metaKey) {
      event.preventDefault()
      navigateHistory(-1)
      return
    }
    if (event.key === 'ArrowDown' && !event.altKey && !event.ctrlKey && !event.metaKey) {
      event.preventDefault()
      navigateHistory(1)
      return
    }

    // readline 惯用键：旧 xterm 输入让这几个键「全部失效」，是弃它的直接动因之一。
    // Ctrl+A/E 覆盖浏览器的「全选/无动作」，取 readline 的行首/行尾语义。
    if (event.ctrlKey && !event.altKey && !event.metaKey) {
      const key = event.key.toLowerCase()
      if (key === 'a') {
        // 命令栏遵循浏览器/编辑器的全选语义；行首使用 Home 或 Ctrl+Home。
        event.preventDefault()
        input.setSelectionRange(0, input.value.length)
        return
      }
      if (key === 'e') {
        event.preventDefault()
        input.setSelectionRange(input.value.length, input.value.length)
        return
      }
      if (key === 'u') {
        event.preventDefault()
        applyEdit(input.value.slice(caret), 0)
        return
      }
      if (key === 'w' || event.key === 'Backspace') {
        // Ctrl+W 在 Chrome/Edge 是保留的「关闭标签页」快捷键，preventDefault 未必拦得住；
        // 故同时把 Ctrl+Backspace（浏览器原生删词）与 Alt+Backspace 走同一路径，
        // 保证「删一个词」这件事总有可用按键。
        event.preventDefault()
        const next = deleteWordBefore(input.value, caret)
        applyEdit(next.value, next.caret)
        return
      }
    }
    if (event.altKey && event.key === 'Backspace') {
      event.preventDefault()
      const next = deleteWordBefore(input.value, caret)
      applyEdit(next.value, next.caret)
    }
  }

  /** 
   * 多行粘贴保护。
   *
   * 单行粘贴一律放行给浏览器原生路径——`readText()` 在 HTTP 非安全上下文不可用（FIX-1），
   * 原生 paste 事件则始终可用，不能为了「统一处理」把它接管掉。
   * 只有 ≥2 行才拦下问用户：粘一段 10 行的脚本进控制台，一股脑连发过去往往不是本意。
   */
  const handlePaste = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    const text = event.clipboardData?.getData('text') ?? ''
    if (disabled || splitPastedLines(text).length < 2) return
    event.preventDefault()
    setCompletion(null)
    const { selectionStart: start, selectionEnd: end } = event.currentTarget
    // textarea 的选区偏移按换行符归一化后的值计算。
    setPaste({ text: text.replace(/\r\n?/g, '\n'), start, end })
  }

  const sendPastedLines = () => {
    if (disabled) return
    setPaste(null)
    for (const line of pastedLines) submitLine(line)
    setValue('')
    setHistoryIndex(-1)
    draftRef.current = ''
  }

  const insertPastedText = (text: string) => {
    if (!paste || disabled) return
    const next = value.slice(0, paste.start) + text + value.slice(paste.end)
    setPaste(null)
    setHistoryIndex(-1)
    draftRef.current = next
    applyEdit(next, paste.start + text.length)
    inputRef.current?.focus()
  }

  // ---- ^R 浮层 ----
  const reverseMatches: CommandHistoryMatch[] = reverseSearch
    ? searchCommandHistory(history, reverseSearch.query)
    : []
  const reverseIndex = reverseMatches.length > 0 ? Math.min(reverseSearch?.index ?? 0, reverseMatches.length - 1) : 0

  const closeReverseSearch = () => {
    setReverseSearch(null)
    inputRef.current?.focus()
  }

  const fillFromReverseSearch = (line: string) => {
    setReverseSearch(null)
    // 填入而非直接提交：`^R` 找到的命令常需要改个参数再发，直接发出去很危险。
    applyEdit(line, line.length)
    setHistoryIndex(-1)
    inputRef.current?.focus()
  }

  const handleReverseKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return
    if (event.key === 'Escape') {
      event.preventDefault()
      closeReverseSearch()
      return
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      if (reverseMatches.length > 0) {
        setReverseSearch({ query: reverseSearch?.query ?? '', index: (reverseIndex + 1) % reverseMatches.length })
      }
      return
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      if (reverseMatches.length > 0) {
        setReverseSearch({
          query: reverseSearch?.query ?? '',
          index: (reverseIndex - 1 + reverseMatches.length) % reverseMatches.length,
        })
      }
      return
    }
    if (event.key === 'Enter') {
      event.preventDefault()
      const hit = reverseMatches[reverseIndex]
      if (hit) fillFromReverseSearch(hit.value)
      else closeReverseSearch()
    }
  }

  /** 
   * Ghost 预览：把高亮候选的剩余部分以灰字排在光标之后。
   *
   * 两个前提缺一不可：
   * ① token 就在行尾（否则 ghost 会盖住光标之后的既有文本，看起来像输入被篡改）；
   * ② 候选**大小写一致地**以 token 开头——用户敲 `st` 而候选是 `Steve` 时，
   *    显示 `st` + `eve` 会看成 `steve`，那是个服务端不认的名字，属视觉谎言。
   *    这种情况不画 ghost，候选列表已经把真实候选摆在那里了。
   */
  const activeCandidate = completion?.state.candidates[completion.index]
  const ghost =
    completion &&
    activeCandidate &&
    completion.state.tokenEnd === value.length &&
    activeCandidate.startsWith(completion.state.token)
      ? activeCandidate.slice(completion.state.token.length)
      : ''

  return (
    <div
      data-testid="terminal-command-bar"
      className={cn(
        'sticky bottom-0 z-10 shrink-0 border-t border-[var(--terminal-border)] px-1.5 py-1.5 shadow-[var(--terminal-shadow)] sm:px-2',
        'bg-[var(--terminal-panel)]',
        immersive && 'px-2.5 py-2 sm:px-3',
      )}
    >
      {/* ^R 历史搜索浮层：浮在命令栏上方，不顶开布局（ui-modals 纪律：不内联展开挤占页面）。 */}
      {reverseSearch && (
        <div
          role="dialog"
          aria-label={t('instanceDetail.consoleHistorySearchTitle')}
          className="absolute bottom-full left-2 right-2 z-30 mb-1 rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-panel-2)] text-[var(--terminal-fg-strong)] shadow-lg"
        >
          <div className="flex items-center gap-2 border-b border-[var(--terminal-border)] px-2 py-1.5">
            <History className="size-3.5 shrink-0 text-[var(--terminal-muted)]" />
            <input
              ref={reverseInputRef}
              type="text"
              value={reverseSearch.query}
              onChange={(event) => setReverseSearch({ query: event.target.value, index: 0 })}
              onKeyDown={handleReverseKeyDown}
              aria-label={t('instanceDetail.consoleHistorySearchInput')}
              placeholder={t('instanceDetail.consoleHistorySearchPlaceholder')}
              autoComplete="off"
              spellCheck={false}
              className="h-7 min-w-0 flex-1 bg-transparent font-mono text-xs outline-none"
            />
            <span className="shrink-0 text-[11px] text-[var(--terminal-muted)]">
              {t('instanceDetail.consoleHistorySearchCount', { count: reverseMatches.length })}
            </span>
          </div>
          <ul role="listbox" aria-label={t('instanceDetail.consoleHistorySearchResults')} className="max-h-56 overflow-y-auto py-1">
            {reverseMatches.length === 0 ? (
              <li className="px-3 py-1.5 text-xs text-[var(--terminal-muted)]">{t('instanceDetail.consoleHistorySearchEmpty')}</li>
            ) : (
              reverseMatches.map((match, index) => (
                <li key={match.value}>
                  <button
                    type="button"
                    role="option"
                    aria-selected={index === reverseIndex}
                    onClick={() => fillFromReverseSearch(match.value)}
                    className={cn(
                      'block w-full truncate px-3 py-1 text-left font-mono text-xs transition-colors',
                      index === reverseIndex ? 'bg-[var(--terminal-active)] text-[var(--terminal-fg-strong)]' : 'hover:bg-[var(--terminal-hover)]',
                    )}
                  >
                    {match.value}
                  </button>
                </li>
              ))
            )}
          </ul>
          <div className="border-t border-[var(--terminal-border)] px-3 py-1 text-[11px] text-[var(--terminal-subtle)]">
            {t('instanceDetail.consoleHistorySearchHint')}
          </div>
        </div>
      )}

      {/* 补全候选浮层：同样浮在上方，且不盲补——列表只是高亮，未按 Enter/Tab 前输入不变。 */}
      {completion && !reverseSearch && (
        <div
          className="absolute bottom-full left-6 z-20 mb-1 min-w-40 max-w-[min(28rem,calc(100%-3rem))] rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-panel-2)] text-[var(--terminal-fg-strong)] shadow-lg"
        >
          <ul
            role="listbox"
            aria-label={t('instanceDetail.consoleCompletionLabel')}
            className="max-h-56 overflow-y-auto py-1"
          >
            {completion.state.candidates.map((candidate, index) => {
              const Icon = COMPLETION_ICON[completion.state.kind]
              return (
                <li key={candidate}>
                  <button
                    type="button"
                    role="option"
                    aria-selected={index === completion.index}
                    // mousedown 阻默认：否则输入框先失焦，onBlur 关掉候选列表，
                    // click 落到一个已经不存在的项上——「点候选没反应」的经典成因。
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={() => acceptCompletion(candidate)}
                    className={cn(
                      'flex w-full items-center gap-1.5 px-2.5 py-1 text-left font-mono text-xs transition-colors',
                      index === completion.index ? 'bg-[var(--terminal-active)] text-[var(--terminal-fg-strong)]' : 'hover:bg-[var(--terminal-hover)]',
                    )}
                  >
                    <Icon className="size-3 shrink-0 opacity-60" />
                    <span className="truncate">{candidate}</span>
                  </button>
                </li>
              )
            })}
          </ul>
          <div className="border-t border-[var(--terminal-border)] px-2.5 py-1 text-[11px] text-[var(--terminal-subtle)]">
            {t('instanceDetail.consoleCompletionHint')}
          </div>
        </div>
      )}

      <div className="flex min-w-0 items-center gap-1.5 sm:gap-2">
        {/* `>` prompt：终端式锚点全量展示——输入行在视觉上就是终端的提示符行。 */}
        <span aria-hidden className="shrink-0 font-mono text-sm text-[var(--terminal-command)]">{'>'}</span>
        <div className="relative flex min-w-0 flex-1 items-center">
          <textarea
            ref={inputRef}
            rows={Math.min(4, Math.max(1, value.split('\n').length))}
            value={value}
            disabled={disabled}
            data-testid="console-command-input"
            data-terminal-access={disabled ? 'denied' : 'allowed'}
            onChange={(event) => {
              setValue(event.target.value)
              // 候选开着时随输入重算：不重算会让列表停留在过时的前缀上。
              if (completion) {
                const state = computeCompletion(event.target.value, event.target.selectionStart ?? event.target.value.length, players)
                setCompletion(state ? { state, index: 0 } : null)
              }
            }}
            onKeyDown={handleKeyDown}
            onPaste={handlePaste}
            onBlur={() => setCompletion(null)}
            aria-label={t('instanceDetail.consoleCommandLabel')}
            placeholder={
              disabled ? '' : t(phone ? 'instanceOps.phonePrompt' : 'instanceDetail.consoleCommandPlaceholder')
            }
            // autoComplete/spellCheck 关掉：浏览器的表单补全与拼写红线对游戏服命令毫无意义。
            autoComplete="off"
            autoCorrect="off"
            spellCheck={false}
            style={{ fontSize }}
            className={cn(
              // 终端主题变量驱动：背景/文字/占位/聚焦边框随内置主题切换，不再写死深色。
              'min-h-8 max-h-32 w-full resize-none overflow-y-auto rounded-md border border-[var(--terminal-border)] bg-[var(--terminal-input)] px-2 py-1.5 font-mono text-[var(--terminal-fg-strong)] outline-none placeholder:text-[var(--terminal-subtle)] focus:border-[var(--terminal-accent)] focus:ring-1 focus:ring-[var(--terminal-accent)]',
              'disabled:cursor-not-allowed disabled:opacity-60',
            )}>
          </textarea>
          {disabled && (disabledReason || action) && (
            <div className="absolute inset-x-1 inset-y-px flex min-w-0 items-center gap-1 rounded bg-[var(--terminal-input)] text-xs">
              {disabledReason && (
                <span role="status" title={disabledReason} className="min-w-0 flex-1 truncate px-1 text-[var(--terminal-warning)]">
                  {disabledReason}
                </span>
              )}
              {action && <div className="ml-auto shrink-0">{action}</div>}
            </div>
          )}
          {/* Ghost 预览：等宽字体下用不可见的已输入文本占位，把候选剩余部分排在光标后。 */}
          {!disabled && ghost && (
            <span
              aria-hidden
              data-testid="console-completion-ghost"
              style={{ fontSize }}
              className="pointer-events-none absolute inset-y-0 left-0 flex items-center border border-transparent px-2 font-mono"
            >
              <span className="invisible whitespace-pre">{value}</span>
              <span className="whitespace-pre text-[var(--terminal-muted)]/50">{ghost}</span>
            </span>
          )}
        </div>
        <Button
          aria-label={t('instanceDetail.consoleCommandSend')}
          size="sm"
          variant="default"
          className="h-8 shrink-0 bg-[var(--terminal-accent)] px-1.5 text-[var(--terminal-bg)] hover:brightness-110 sm:px-2"
          disabled={disabled || !value.trim()}
          onClick={submit}
        >
          <CornerDownLeft className="size-3.5 sm:mr-1" />
          <span className="hidden sm:inline">{t('instanceDetail.consoleCommandSend')}</span>
        </Button>
      </div>

      {/* 多行粘贴确认：走模态而非内联展开（.claude/rules/ui-modals.md）。 */}
      <Dialog open={paste !== null} onOpenChange={(open) => !open && setPaste(null)}>
        <DialogContent className={cn(scrollableDialogContentClass, 'sm:max-w-lg')}>
          <DialogHeader>
            <DialogTitle>{t('instanceDetail.consolePasteMultilineTitle')}</DialogTitle>
            <DialogDescription>
              {t('instanceDetail.consolePasteMultilineDesc', {
                count: pastedLines.length,
              })}
            </DialogDescription>
          </DialogHeader>
          <ScrollableDialogBody>
            <textarea
              value={pastedText}
              onChange={(event) => paste && setPaste({ ...paste, text: event.target.value })}
              aria-label={t('instanceDetail.consolePasteEdit', { defaultValue: '编辑粘贴内容' })}
              rows={Math.min(12, Math.max(3, pastedText.split('\n').length))}
              className="w-full resize-y rounded-md border bg-muted/40 p-2 font-mono text-xs leading-relaxed outline-none focus:border-primary"
            />
          </ScrollableDialogBody>
          <DialogFooter>
            <Button variant="ghost" onClick={() => setPaste(null)}>
              {t('common.cancel')}
            </Button>
            <Button
              variant="outline"
              onClick={() => insertPastedText(pastedLines[0] ?? '')}
              disabled={disabled || pastedLines.length === 0}
            >
              {t('instanceDetail.consolePasteFirstOnly')}
            </Button>
            <Button variant="outline" onClick={() => insertPastedText(pastedText)} disabled={disabled || !pastedText}>
              {t('instanceDetail.consolePastePutInInput', { defaultValue: '放入输入框' })}
            </Button>
            <Button onClick={sendPastedLines} disabled={disabled || pastedLines.length === 0}>
              {t('instanceDetail.consolePasteSendAll', { count: pastedLines.length })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
