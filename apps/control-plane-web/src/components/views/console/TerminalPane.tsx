import { createPortal } from 'react-dom'
import { useEffect, useState, type KeyboardEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Play } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { cn } from '@jianmanager/ui'
import { ConsoleCommandBar } from '@/components/views/console/ConsoleCommandBar'
import { InstanceConsoleView, type ConsoleToolbarHandlers } from '@/components/views/console/InstanceConsoleView'
import { ConsoleImmersiveMode } from '@/components/views/console/ConsoleImmersiveMode'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import type { FetchTerminalCreds } from '@/lib/console/terminal-session-manager'
import type { ConsoleHistoryState } from '@/lib/console/console-history'
import { readTerminalTheme, terminalThemeVars, writeTerminalTheme, type TerminalThemeId } from '@/lib/console/terminal-themes'

/** 
 * 工作区终端面板：为单个实例打开控制台。
 * 复用一次性 token，逻辑与实例详情页「终端」Tab 一致：运行态可写，否则只读。
 *
 *起承载的是输出/输入分离的新控制台（{@link InstanceConsoleView}），
 * 不再是 xterm 渲染壳。工具栏语义（重连 / 字号 / 搜索 / 全屏）保持不变。
 */
/** 普通终端全屏承载层：脱离路由壳的 transform/overflow，固定到真实视口。 */
function TerminalFullscreenPortal({ children }: { children: ReactNode }) {
  const [host] = useState<HTMLDivElement | null>(() => {
    if (typeof document === 'undefined') return null
    const element = document.createElement('div')
    element.dataset.terminalFullscreenPortal = 'true'
    return element
  })

  useEffect(() => {
    if (!host) return
    document.body.appendChild(host)
    const bodyOverflow = document.body.style.overflow
    const documentOverflow = document.documentElement.style.overflow
    document.body.style.overflow = 'hidden'
    document.documentElement.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = bodyOverflow
      document.documentElement.style.overflow = documentOverflow
      host.remove()
    }
  }, [host])

  if (!host) return null

  return createPortal(
    <div
      data-testid="terminal-fullscreen-portal"
      className="fixed inset-0 z-[1000] flex h-[100dvh] min-h-0 w-screen min-w-0 overflow-hidden bg-[var(--terminal-panel)] p-[env(safe-area-inset-top)_env(safe-area-inset-right)_env(safe-area-inset-bottom)_env(safe-area-inset-left)]"
    >
      <style>{`
        [data-testid="terminal-fullscreen-portal"] [data-testid="console-workspace-shell"] {
          height: 100% !important;
          min-height: 0 !important;
          width: 100% !important;
        }
        [data-testid="terminal-fullscreen-portal"] [data-testid="terminal-workspace"] {
          height: 100% !important;
          min-height: 0 !important;
          max-height: none !important;
          border-radius: 0 !important;
        }
      `}</style>
      {children}
    </div>,
    host,
  )
}

export interface TerminalPaneProps {
  /** 当前打开终端的实例 id */
  instanceId: number
  /** 
   * 隐藏自带的面包屑/占位按钮工具栏。
   * 可组合工作区中由卡壳 {@link WorkspaceCard} 统一承载卡头，
   * 此时本组件只渲染终端区，避免双重头部。
   */
  hideHeader?: boolean
  /** 
   * 终端会话保活：控制台 keep-alive 宿主下传 true，
   * 卸载/隐藏不释放连接；独立表面（画布卡片等）保持默认卸载即释放。
   */
  persistSession?: boolean
  /** 沉浸模式内的 pane：去掉自身工具栏与 F11 入口，避免嵌套打开第二层 portal。 */
  embeddedImmersive?: boolean
  /** pane 获得鼠标/键盘焦点时通知沉浸层更新焦点边框。 */
  onPaneFocus?: () => void
  /** 实例状态（应用侧 `useInstance`；缺省即「未知」，不连 WS）。 */
  status?: string
  /** 实例名（面包屑展示；缺省回退 `#id`）。 */
  instanceName?: string
  /** 
   * 现取一次性终端凭据（应用侧 `useTerminalToken` + refetch）。
   * 每次连接前现取：一次性 token 首连即被消费失效，复用会 401。
   */
  fetchToken?: FetchTerminalCreds
  /** 启动实例（应用侧 `useStartInstance`）；停机/崩溃态的直达动作。 */
  onStartInstance?: () => void
  /** 启动请求进行中（按钮禁用）。 */
  isStarting?: boolean
  /** 终端凭据获取中（应用侧 `useTerminalToken` 的 loading）。 */
  isTokenLoading?: boolean
  /** 终端凭据获取失败的原因（应用侧 `useTerminalToken` 的 error；有值时展示失败态）。 */
  tokenError?: string
  /** 是否有 `terminal.access`（应用侧权限；无则命令栏禁用）。 */
  canAccessTerminal?: boolean
  /** 
   * 在线玩家名册（命令补全的权威候选来源，应用侧 `useOnlinePlayers` 按本实例过滤后注入）。
   * 透传给 {@link InstanceConsoleView}；缺省即只用控制台输出解析出的 join/quit/list 名册兜底。
   */
  onlinePlayers?: readonly string[]
  /** 
   * 提示通道（复制/跳转回执；应用侧接 toast）。
   *
   * 同时透传给 {@link InstanceConsoleView}（输出区与命令栏的回执）与沉浸台（其自身的复制回执），
   * 故取三值并集；缺省即静默——**生产路径必须注入**，否则回执全部丢失。
   */
  onNotify?: (kind: 'success' | 'error' | 'info', message: string) => void
  /** 历史回溯控制器（透传给 {@link InstanceConsoleView}；应用侧 `useConsoleHistory`）。 */
  historyBacktrack: ConsoleHistoryState
  /** 
   * 渲染停机日志回放（应用侧接线层组件，自带 `useLogs` 取数与「完整历史」链接）。
   * 缺省时不渲染该段（停机态只剩命令栏禁用提示）。
   */
  renderStoppedLogs?: (args: { instanceId: number; status: string }) => ReactNode
}

export function TerminalPane({
  instanceId,
  hideHeader = false,
  persistSession = false,
  embeddedImmersive = false,
  onPaneFocus,
  status = '',
  instanceName,
  fetchToken,
  onStartInstance,
  isStarting = false,
  isTokenLoading = false,
  tokenError,
  canAccessTerminal = true,
  onlinePlayers,
  onNotify,
  historyBacktrack,
  renderStoppedLogs,
}: TerminalPaneProps) {
  const { t } = useTranslation()
  const [fullscreen, setFullscreen] = useState(false)
  const [immersive, setImmersive] = useState(false)
  const [fontSize, setFontSize] = useState(14)
  const [terminalSearchOpen, setTerminalSearchOpen] = useState(false)
  const [themeId, setThemeId] = useState<TerminalThemeId>(readTerminalTheme)

  // 普通全屏需要接住窗口级快捷键：焦点可能在 portal 内的输入框、菜单或工具侧栏。
  useEffect(() => {
    // 专注层可见时由它独占进出快捷键，避免同一次 F11 再次打开。
    if (embeddedImmersive || immersive) return
    const handleWindowKeyDown = (event: WindowEventMap['keydown']) => {
      if (event.key === 'F11') {
        if (event.defaultPrevented) return
        event.preventDefault()
        if (event.repeat) return
        if (fullscreen) setFullscreen(false)
        else setImmersive(true)
        return
      }
      if (event.key !== 'Escape') return
      if (terminalSearchOpen) {
        event.preventDefault()
        setTerminalSearchOpen(false)
      } else if (fullscreen) {
        event.preventDefault()
        setFullscreen(false)
      }
    }
    window.addEventListener('keydown', handleWindowKeyDown)
    return () => window.removeEventListener('keydown', handleWindowKeyDown)
  }, [embeddedImmersive, immersive, fullscreen, terminalSearchOpen])

  // 实例状态由 props 注入（应用侧 useInstance）；缺省即「未知」，不连 WS。
  const isRunning = status === 'RUNNING'
  // 完全停机（STOPPED）的实例无进程可 attach：CP→Worker 拨号失败时终端会陷入
  // 「连上即断、重连重置计数」的死循环刷断连（FIX-B），故 STOPPED 一律展示静态占位、不连 WS。
  // STARTING/STOPPING/CRASHED 仍连终端（只读）以看启动/关服/崩溃输出，行为不变。
  const isStopped = status === 'STOPPED'
  // 仅在状态已知且非完全停机时请求 token / 挂载终端：STOPPED 与状态未知都不发起 WS
  // （enabled=false 连 token 都不取），避免对停机/加载中实例无谓拨号或闪现终端。
  // token 的取数（含每次连接前现取）在应用侧接线层，此处只消费注入的 fetchToken。
  const canAttach = !!status && !isStopped

  // 命令栏禁用时的一行原因 + 直达动作（spec §2.2）。
  // 停机/崩溃给「启动实例」；STARTING/STOPPING 是过渡态，给按钮只会诱导用户重复触发。
  // 无 terminal.access 时命令栏禁用（平台管理员 hasPerm 恒 true）。
  const canStart = isStopped || status === 'CRASHED'
  const disabledReason = !canAccessTerminal
    ? t('permissions.terminalDenied')
    : status
      ? t('instanceDetail.consoleInputDisabled', { status })
      : undefined
  const startAction = canStart ? (
    <Button
      size="xs"
      variant="outline"
      data-testid="instance-operate-start-from-terminal"
      disabled={isStarting || !canAccessTerminal || !onStartInstance}
      onClick={() => {
        onStartInstance?.()
      }}
    >
      <Play className="mr-1 size-3" />
      {t('instanceDetail.consoleStartInstance')}
    </Button>
  ) : undefined

  const handlePaneKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'f') {
      event.preventDefault()
      setTerminalSearchOpen(true)
    } else if (event.key === 'Escape' && terminalSearchOpen) {
      event.preventDefault()
      setTerminalSearchOpen(false)
    }
  }

  const changeTheme = (next: TerminalThemeId) => {
    setThemeId(next)
    writeTerminalTheme(next)
  }

  // 注入终端操作回调：按钮渲染与「更多」菜单点击复用同一组处理函数。
  const toolbarActions: ConsoleToolbarHandlers | undefined =
    canAttach && !embeddedImmersive
      ? {
          reconnect: () => terminalSessionManager.reconnect(instanceId),
          redecode: (encoding) => terminalSessionManager.redecode(instanceId, encoding),
          themeId,
          onThemeChange: changeTheme,
          fullscreen,
          onFullscreenChange: setFullscreen,
          onEnterImmersive: () => setImmersive(true),
        }
      : undefined

  const pane = (
    <div
      className={cn(
        'flex h-full min-h-0 min-w-0 w-full flex-col overflow-hidden bg-[var(--terminal-panel)] text-[var(--terminal-fg)]',
        fullscreen && 'h-full min-h-0 w-full rounded-none border-0 shadow-none',
      )}
      style={terminalThemeVars(themeId)}
      data-terminal-theme={themeId}
      onKeyDown={handlePaneKeyDown}
      onFocusCapture={onPaneFocus}
      onMouseDownCapture={onPaneFocus}
    >
      {/* 工具栏：面包屑 + 禁用占位按钮（分段模式下由父组件承载，隐藏） */}
      {!hideHeader && (
        <div className="flex items-center justify-between border-b border-[var(--terminal-border)] px-4 py-2">
          <div className="flex items-center gap-1.5 text-sm">
            <span className="text-[var(--terminal-muted)]">{t('console.title')}</span>
            <span className="text-[var(--terminal-muted)]">/</span>
            <span className="font-medium">{instanceName ?? `#${instanceId}`}</span>
          </div>
          <div className="flex gap-2">
            <Button variant="outline" size="sm" disabled title={t('console.splitSoon')} className="border-[var(--terminal-border)] text-[var(--terminal-muted)]">
              {t('console.split')}
            </Button>
            <Button variant="outline" size="sm" disabled title={t('console.directorSoon')} className="border-[var(--terminal-border)] text-[var(--terminal-muted)]">
              {t('console.director')}
            </Button>
          </div>
        </div>
      )}

      {/* 控制台区 */}
      <div data-testid="terminal-pane-body" className="flex min-h-0 flex-1 flex-col overflow-hidden">
        {!status ? (
          // 实例状态未知（加载中）：先不挂载控制台，避免拿不到状态就拨号/闪现。
          <div className="flex min-h-[400px] items-center justify-center rounded-lg bg-[var(--terminal-bg)] p-4">
            <p className="text-sm text-[var(--terminal-subtle)]">{t('instanceDetail.connecting')}</p>
          </div>
        ) : isStopped || !canAccessTerminal ? (
          // 完全停机：不连 WS（避免死循环刷断连 FIX-B），改从 DB 回放历史日志——
          // 令关服过程/崩溃现场在停机态仍可见。命令栏仍在位但禁用 + 带「启动实例」直达动作
          // （spec §2.2）：让「为什么输不进去、怎么才能输」在同一处说清，而不是干脆没有输入框。
          // 无 terminal.access 同样禁用输入，只读输出仍可看。
          <div className="flex min-h-0 flex-1 flex-col">
            <div className="min-h-0 flex-1 overflow-hidden">
              {renderStoppedLogs?.({ instanceId, status })}
            </div>
            <ConsoleCommandBar
              disabled
              disabledReason={disabledReason}
              action={startAction}
              onSubmit={() => {}}
              fontSize={fontSize}
              immersive={embeddedImmersive}
            />
          </div>
        ) : tokenError ? (
          <div className="flex min-h-[400px] items-center justify-center rounded-lg bg-[var(--terminal-bg)] p-4">
            <p className="text-sm text-[var(--terminal-muted)]">
              {t('instanceDetail.terminalConnectFailed')}: {tokenError || t('common.error')}
            </p>
          </div>
        ) : (
          <InstanceConsoleView
            key={String(instanceId)}
            instanceId={instanceId}
            fetchToken={fetchToken}
            readOnly={!isRunning || !canAccessTerminal}
            isLoading={isTokenLoading}
            fontSize={fontSize}
            searchOpen={terminalSearchOpen}
            onSearchOpenChange={setTerminalSearchOpen}
            // 全屏切换会移动 portal 内容；期间保活，避免独立表面释放并重建会话。
            persistSession={persistSession || fullscreen}
            disabledReason={disabledReason}
            disabledAction={startAction}
            immersive={embeddedImmersive}
            onlinePlayers={onlinePlayers}
            onNotify={onNotify}
            historyBacktrack={historyBacktrack}
            toolbarActions={toolbarActions}
            onFontSizeChange={(size) => setFontSize(Math.min(20, Math.max(11, size)))}
            terminalTheme={themeId}
          />
        )}
      </div>

      {immersive && !embeddedImmersive && (
        <ConsoleImmersiveMode
          key={instanceId}
          initialInstanceId={instanceId}
          hostInstanceId={instanceId}
          usePaneData={() => ({ instance: { id: instanceId, name: instanceName ?? '#' + instanceId, status } })}
          terminalTheme={themeId}
          onExit={() => setImmersive(false)}
          onNotify={onNotify}
          renderPane={({ instanceId: paneInstanceId, onFocus }) => (
            <TerminalPane
              instanceId={paneInstanceId}
              hideHeader
              embeddedImmersive
              onPaneFocus={onFocus}
              // 沉浸 pane 与底层主视图共享同一会话：pane 卸载（退出沉浸台）绝不能触发
              // release-dispose，否则会连带释放实例页主视图正在用的会话导致控制台空白。
              // 进入和退出专注模式时，会话的可见性和释放都由原终端管理。
              persistSession
              // 沉浸 pane 复用外层已注入的取数面（状态 / 凭据 / 权限 / 回溯 / 名册 / 提示），不再各自取数。
              status={status}
              instanceName={instanceName}
              fetchToken={fetchToken}
              onStartInstance={onStartInstance}
              isStarting={isStarting}
              isTokenLoading={isTokenLoading}
              tokenError={tokenError}
              canAccessTerminal={canAccessTerminal}
              onlinePlayers={onlinePlayers}
              onNotify={onNotify}
              historyBacktrack={historyBacktrack}
              renderStoppedLogs={renderStoppedLogs}
            />
          )}
        />
      )}
    </div>
  )

  if (fullscreen && !embeddedImmersive) return <TerminalFullscreenPortal>{pane}</TerminalFullscreenPortal>
  return pane
}
