import { afterEach, describe, it, expect, vi } from 'vitest'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import { Activity, type ComponentProps, type ReactNode } from 'react'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import { clearCommandHistory, pushCommandHistory } from '@/lib/console/console-command-history'
import { InstanceConsoleView } from '@/components/views/console/InstanceConsoleView'
import type { ConsoleHistoryState } from '@/lib/console/console-history'

/** 
 * 实例控制台视图 · 受控视图测。
 *
 * 补的是**展示契约**：连接占位、搜索面板开关、命令栏禁用口径、输出区与命令栏并存。
 * 终端会话的真实连接与回溯取数由应用侧 TerminalPane / fr416 端到端用例覆盖
 * （它们经接线层注入名册、回溯控制器与提示通道）。
 */
const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        common: { copied: '已复制', copyFailed: '复制失败' },
        instanceDetail: {
          connecting: '正在连接…',
          terminalSearchOpen: '搜索终端',
          terminalSearchInput: '搜索输出',
          terminalSearchPlaceholder: '输入关键字…',
          terminalSearchPosition: '第 {{current}}/{{count}} 项',
          terminalSearchReady: '输入关键字开始搜索',
          terminalSearchPrevious: '上一个',
          terminalSearchNext: '下一个',
          consoleCommandLabel: '控制台命令输入',
          consoleCommandPlaceholder: '输入命令…',
          consoleCommandSend: '发送',
          consoleCommandDisabledPlaceholder: '命令输入已禁用',
          consoleEmpty: '暂无输出',
          consoleLevelAll: '全部',
          consoleLevelError: '错误',
          consoleLevelWarn: '警告',
          consoleLevelInfo: '信息',
          consoleLevelDebug: '调试',
          consoleLevelFilterLabel: '级别过滤',
          consoleLevelFilterEmpty: '没有符合过滤条件的输出',
          consoleWrapToggle: '自动换行',
          consoleWrapOn: '开启',
          consoleWrapOff: '关闭',
          consoleBacktrackLoading: '正在加载更早日志…',
          consoleBacktrackNotReady: '更早日志暂未就绪',
          consoleJumpToBottom: '跳到底部',
          consoleCopyNothing: '没有可复制的内容',
          consoleSavedLog: '已存为 .log',
          consoleFilterLabel: '级别',
          consoleBacktrackLayers: '内存 {{memory}} 行 · 数据库 {{database}} 行',
          consoleBacktrackHint: '向上滚动加载更早日志',
          consoleFilterHidden: '已隐藏 {{count}} 行',
          consoleBacktrackMenu: '历史回溯与跳转',
          terminalHistory: '历史',
          terminalReconnect: '重新连接',
          consoleConnectionConnected: '终端已连接',
          consoleConnectionConnecting: '终端连接中',
          consoleConnectionClosed: '终端已断开',
          terminalRedecode: '编码重解',
          terminalTheme: '终端主题',
          terminalFontDown: '缩小字号',
          terminalFontUp: '放大字号',
          terminalFontShortcutHint: '快捷键：Ctrl/Cmd + 加减号或滚轮',
          terminalExitFullscreen: '退出全屏',
          terminalFullscreen: '全屏',
          consoleImmersiveEnter: '专注终端',
          consoleCopyMenu: '复制',
          consoleToolbarFontSize: '字号',
          consoleToolbarFilterTipAll: '显示全部级别',
          consoleToolbarFilterTipWarn: '仅显示 WARN 及以上',
          consoleToolbarFilterTipError: '仅显示 ERROR',
          consoleToolbarMore: '更多',
          consoleToolbarMoreTip: '更多与工具栏设置',
          consoleToolbarMoreHint: '点击直接执行；拖动左侧把手调整顺序',
          consoleToolbarSettings: '工具栏设置',
          consoleToolbarSidebar: '终端工具',
          consoleToolHistory: '历史命令',
          consoleToolHistoryDesc: '点选命令直接重发',
          consoleToolHistoryList: '最近命令',
          consoleToolTypography: '排版',
          consoleToolTypographyDesc: '调整终端日志字号与换行',
          consoleToolFontSize: '字体大小',
          consoleToolFontSizeDesc: '同时缩放日志',
          consoleToolWrap: '自动换行',
          consoleToolWrapDesc: '长行自动折行',
          consoleToolToolbar: '工具栏',
          consoleToolToolbarDesc: '配置对齐与显示模式',
          consoleToolAlign: '对齐方式',
          consoleToolAlignLeft: '左对齐',
          consoleToolAlignRight: '右对齐',
          consoleToolMode: '按钮样式',
          consoleToolModeIcon: '仅图标',
          consoleToolModeIconText: '图标+文字',
          consoleToolLayout: '布局与收纳',
          consoleToolsTabsLabel: '终端工具页签',
          consoleToolTabClose: '关闭 {{name}} 页签',
          consoleToolSidebarClose: '关闭工具侧栏',
          consoleToolTabMenu: '页签操作',
          consoleToolTabCloseOne: '关闭当前页签',
          consoleToolTabCloseLeft: '关闭左侧页签',
          consoleToolTabCloseRight: '关闭右侧页签',
          consoleToolTabCloseAll: '关闭全部页签',
          consoleToolbarSwitchToIcon: '切换为仅图标',
          consoleToolbarSwitchToIconText: '切换为图标+文字',
          consoleToolbarItemStyleIcon: '图标',
          consoleToolbarItemStyleIconText: '图文',
          consoleToolModeHint: '可统一设置，也可在下方布局列表逐个工具切换图标或图文。',
          consoleJumpToStartup: '跳到本次启动',
          consoleJumpToTime: '跳到时间点',
          consoleCopyViewport: '复制当前可见屏',
          consoleCopyBuffer: '复制全部缓冲',
          consoleCopyErrors: '仅复制错误行',
          consoleSaveLog: '保存日志',
          consoleToolbarShown: '显示在工具栏',
          consoleToolbarStowed: '收纳在更多菜单',
          consoleToolbarShow: '显示到工具栏',
          consoleToolbarHide: '收纳到更多菜单',
          consoleToolbarDragHint: '拖动左侧把手排序',
          consoleToolbarReset: '恢复默认布局',
          consoleToolbarEmptyShown: '没有显示项',
          consoleToolbarEmptyStowed: '没有收纳项',
          consoleToolbarCopyTip: '复制与保存日志',
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

/** 回溯控制器 stub：默认「什么都没加载」。 */
function historyBacktrack(over: Partial<ConsoleHistoryState> = {}): ConsoleHistoryState {
  return {
    lines: [],
    rowCount: 0,
    loading: false,
    exhausted: false,
    error: null,
    loadEarlier: vi.fn(),
    loadUntil: vi.fn(async () => 'loaded' as never),
    findStartupTime: vi.fn(async () => null),
    seqAtTime: vi.fn(() => null),
    ...over,
  }
}

// 旧布局明确把字号收进「更多」，拖动测试也使用这份布局以免依赖默认顺序。
function seedStowedFontLayout() {
  localStorage.setItem('jm.console.toolbarLayout', JSON.stringify({ shown: ['tools'], stowed: ['wrap', 'fontSize'] }))
}

function renderView(props: Partial<ComponentProps<typeof InstanceConsoleView>> = {}) {
  const onNotify = vi.fn()
  const merged = {
    instanceId: 7,
    historyBacktrack: historyBacktrack(),
    onNotify,
    ...props,
  }
  const { container } = render(
    <I18nextProvider i18n={testI18n}>
      <InstanceConsoleView {...(merged as ComponentProps<typeof InstanceConsoleView>)} />
    </I18nextProvider> as ReactNode,
  )
  return { ...merged, onNotify, container }
}

afterEach(() => {
  vi.restoreAllMocks()
  try {
    localStorage.removeItem('jm.console.toolbarLayout')
    localStorage.removeItem('console.wrapText')
  } catch { /* ignore */ }
})

describe('InstanceConsoleView（实例控制台受控视图）', () => {
  it('token 加载中显示连接提示，命令栏保留并禁止提交。', () => {
    renderView({ isLoading: true })
    expect(screen.getByText('正在连接…')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: '控制台命令输入' })).toBeDisabled()
  })

  it('就绪态同时渲染满高输出区、紧凑工具栏与底部命令栏。', () => {
    const { container } = renderView()
    expect(screen.getByRole('textbox', { name: '控制台命令输入' })).toBeInTheDocument()
    // 输出区容器（虚拟列表根）在 DOM 里。
    expect(container.querySelector('[data-testid="console-output"]')).not.toBeNull()

    const workspace = container.querySelector('[data-testid="terminal-workspace"]')
    expect(workspace).toHaveClass(
      'h-full',
      'flex-1',
      'min-h-0',
      'flex-col',
    )

    const outputShell = container.querySelector('[data-testid="terminal-output-shell"]')
    expect(outputShell).toHaveClass('min-h-0', 'flex-1')

    const output = container.querySelector('[data-testid="console-output"]')
    expect(output).toHaveClass('min-h-0', 'flex-1')

    const toolbar = container.querySelector('[data-testid="terminal-output-toolbar"]')
    expect(toolbar).toHaveClass('h-9', 'sm:h-8', 'flex-none')

    const commandBar = container.querySelector('[data-testid="terminal-command-bar"]')
    expect(commandBar).toHaveClass('sticky', 'bottom-0', 'shrink-0')
  })

  it('字号快捷控件支持按钮、Ctrl/Cmd 加减号和修饰键滚轮', () => {
    const onFontSizeChange = vi.fn()
    renderView({ onFontSizeChange, fontSize: 14 })
    const controls = screen.getByTestId('terminal-font-quick-controls')
    expect(controls).toHaveAttribute('title', '快捷键：Ctrl/Cmd + 加减号或滚轮')

    fireEvent.click(screen.getByTestId('terminal-font-increase'))
    expect(onFontSizeChange).toHaveBeenLastCalledWith(15)
    fireEvent.click(screen.getByTestId('terminal-font-decrease'))
    expect(onFontSizeChange).toHaveBeenLastCalledWith(13)

    const output = screen.getByTestId('console-output')
    expect(fireEvent.keyDown(output, { key: '+', ctrlKey: true })).toBe(false)
    expect(fireEvent.keyDown(output, { key: '=', metaKey: true })).toBe(false)
    expect(fireEvent.keyDown(output, { key: '-', ctrlKey: true })).toBe(false)
    expect(onFontSizeChange.mock.calls).toEqual([[15], [13], [15], [15], [13]])
  })

  it('只在日志区拦截修饰键滚轮，普通滚动和工具栏缩放交给浏览器', () => {
    const onFontSizeChange = vi.fn()
    renderView({ onFontSizeChange, fontSize: 14 })
    const output = screen.getByTestId('console-output')
    const toolbar = screen.getByTestId('terminal-output-toolbar')
    expect(fireEvent.wheel(output, { deltaY: 80 })).toBe(true)
    expect(fireEvent.wheel(output, { deltaY: 0, metaKey: true })).toBe(true)
    expect(fireEvent.wheel(toolbar, { deltaY: 80, ctrlKey: true })).toBe(true)
    expect(onFontSizeChange).not.toHaveBeenCalled()
    expect(fireEvent.wheel(output, { deltaY: -80, ctrlKey: true, cancelable: true })).toBe(false)
    expect(fireEvent.wheel(output, { deltaY: 80, metaKey: true, cancelable: true })).toBe(false)
    expect(onFontSizeChange.mock.calls).toEqual([[15], [13]])
  })

  it('工具栏按钮获得焦点时保留浏览器缩放快捷键', () => {
    const onFontSizeChange = vi.fn()
    renderView({ onFontSizeChange })
    const button = screen.getByTestId('terminal-font-increase')
    expect(fireEvent.keyDown(button, { key: '+', ctrlKey: true })).toBe(true)
    expect(onFontSizeChange).not.toHaveBeenCalled()
  })

  it.each([[11, '-', 70], [20, '+', -70]] as const)('到达 %i 像素边界时快捷键和滚轮均不越界', (fontSize, key, deltaY) => {
    const onFontSizeChange = vi.fn()
    renderView({ onFontSizeChange, fontSize })
    const output = screen.getByTestId('console-output')
    fireEvent.keyDown(output, { key, ctrlKey: true })
    fireEvent.wheel(output, { deltaY, metaKey: true })
    expect(onFontSizeChange.mock.calls).toEqual([[fontSize], [fontSize]])
  })

  it('命令输入框内的修饰键和滚轮不改变字号', () => {
    const onFontSizeChange = vi.fn()
    renderView({ onFontSizeChange, fontSize: 14 })
    const input = screen.getByRole('textbox', { name: '控制台命令输入' })
    fireEvent.keyDown(input, { key: '+', ctrlKey: true })
    fireEvent.wheel(input, { deltaY: -100, ctrlKey: true })
    expect(onFontSizeChange).not.toHaveBeenCalled()
  })

  it('searchOpen 为假时不渲染搜索面板。', () => {
    renderView({ searchOpen: false })
    expect(screen.queryByRole('search')).toBeNull()
  })

  it('searchOpen 为真时渲染搜索面板与位置提示。', () => {
    renderView({ searchOpen: true })
    const panel = screen.getByRole('search')
    expect(panel).toBeInTheDocument()
    expect(screen.getByRole('searchbox', { name: '搜索输出' })).toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('输入关键字开始搜索')
  })

  it('readOnly 时命令栏禁用并给出禁用原因。', () => {
    renderView({ readOnly: true, disabledReason: '实例未运行' })
    expect(screen.getByRole('textbox', { name: '控制台命令输入' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled()
    expect(screen.getByText('实例未运行')).toBeInTheDocument()
  })

  it('终端连接断开时显示连接态并阻止发送命令。', () => {
    vi.spyOn(terminalSessionManager, 'acquire').mockImplementation(() => {})
    vi.spyOn(terminalSessionManager, 'getState').mockReturnValue('closed')
    vi.spyOn(terminalSessionManager, 'onStateChange').mockReturnValue(() => {})
    const reconnect = vi.fn()
    renderView({
      fetchToken: vi.fn(async () => ({ wsUrl: 'ws://test', token: 'token' })),
      toolbarActions: { reconnect },
    })
    expect(screen.getByTestId('terminal-connection-state')).toHaveAttribute('aria-label', '终端已断开')
    expect(screen.getByRole('textbox', { name: '控制台命令输入' })).toBeDisabled()
    expect(within(screen.getByTestId('terminal-connection-state')).getByText('终端已断开')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('console-reconnect-from-command-bar'))
    expect(reconnect).toHaveBeenCalledOnce()
  })

  it('只读实例断线后保留操作原因与启动入口，不用重连替代启动', () => {
    vi.spyOn(terminalSessionManager, 'acquire').mockImplementation(() => {})
    vi.spyOn(terminalSessionManager, 'getState').mockReturnValue('closed')
    const start = vi.fn()
    renderView({
      readOnly: true,
      disabledReason: '实例已崩溃',
      disabledAction: <button onClick={start}>启动实例</button>,
      fetchToken: vi.fn(),
      toolbarActions: { reconnect: vi.fn() },
    })
    const bar = within(screen.getByTestId('terminal-command-bar'))
    expect(bar.getByText('实例已崩溃')).toBeVisible()
    fireEvent.click(bar.getByRole('button', { name: '启动实例' }))
    expect(start).toHaveBeenCalledOnce()
    expect(screen.getByTestId('terminal-connection-state')).toHaveAttribute('aria-label', '终端已断开')
  })

  it('复用已断开的会话时立刻反映接管期间的自动重连', () => {
    const state = vi.spyOn(terminalSessionManager, 'getState').mockReturnValue('closed')
    vi.spyOn(terminalSessionManager, 'acquire').mockImplementation(() => {
      state.mockReturnValue('connecting')
    })
    renderView({ fetchToken: vi.fn(), toolbarActions: { reconnect: vi.fn() } })
    expect(screen.getByTestId('terminal-connection-state')).toHaveAttribute('aria-label', '终端连接中')
    expect(screen.queryByTestId('console-reconnect-from-command-bar')).not.toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: '控制台命令输入' })).toBeDisabled()
  })

  it('重连期间保持输入禁用，连接恢复后允许发送并移除恢复入口', () => {
    vi.spyOn(terminalSessionManager, 'acquire').mockImplementation(() => {})
    const state = vi.spyOn(terminalSessionManager, 'getState').mockReturnValue('closed')
    const subscription = vi.spyOn(terminalSessionManager, 'onStateChange').mockReturnValue(() => {})
    const send = vi.spyOn(terminalSessionManager, 'sendCommand').mockReturnValue(true)
    renderView({ fetchToken: vi.fn(), toolbarActions: { reconnect: vi.fn() } })
    const update = subscription.mock.calls.at(-1)![1]
    const input = screen.getByRole('textbox', { name: '控制台命令输入' })
    expect(input).toBeDisabled()
    expect(screen.getByTestId('console-reconnect-from-command-bar')).toBeEnabled()
    state.mockReturnValue('connecting')
    act(() => update('connecting'))
    expect(input).toBeDisabled()
    expect(screen.queryByTestId('console-reconnect-from-command-bar')).not.toBeInTheDocument()
    state.mockReturnValue('connected')
    act(() => update('connected'))
    expect(input).toBeEnabled()
    expect(send).not.toHaveBeenCalled()
    fireEvent.change(input, { target: { value: 'list' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(send).toHaveBeenCalledWith(7, 'list')
    clearCommandHistory(7)
  })

  it('终端主题：根节点按主题写入 CSS 变量与 data 属性，输出区使用主题变量类', () => {
    const { container } = renderView({ terminalTheme: 'nord' })
    const workspace = container.querySelector('[data-testid="terminal-workspace"]') as HTMLElement
    expect(workspace).toHaveAttribute('data-terminal-theme', 'nord')
    expect(workspace.style.getPropertyValue('--terminal-bg')).toBe('#2e3440')
    const output = container.querySelector('[data-testid="console-output"]')
    expect(output).toHaveClass('bg-[var(--terminal-bg)]', 'text-[var(--terminal-fg)]')
  })

  it('工具栏单条纯图标：默认按布局顺序展示高频项，注入回调渲染为图标按钮；空闲时不常驻回溯横幅', () => {
    const { container } = renderView({
      toolbarActions: { reconnect: vi.fn() },
    })
    const toolbar = container.querySelector('[data-testid="terminal-output-toolbar"]') as HTMLElement
    expect(toolbar).not.toBeNull()
    expect(screen.queryByText('可写')).toBeNull()
    const reconnect = within(toolbar).getByRole('button', { name: '重新连接' })
    expect(reconnect).toBeInTheDocument()
    expect(reconnect).toHaveTextContent('')
    expect(reconnect.querySelector('svg')).not.toBeNull()
    const items = [...toolbar.querySelectorAll('[data-console-toolbar-item]')].map((el) =>
      el.getAttribute('data-console-toolbar-item'),
    )
    expect(items).toEqual(['filters', 'search', 'backtrack', 'tools', 'reconnect', 'copy'])
    expect(container.querySelector('[data-testid="terminal-toolbar"]')).toBeNull()
    expect(container.querySelector('[data-testid="console-backtrack-banner"]')).toBeNull()
  })

  it('窄屏未指定偏好时自动换行，桌面偏好不被窄屏写回', async () => {
    const user = userEvent.setup()
    const originalWidth = window.innerWidth
    try {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 })
      const { container } = renderView()
      const wrap = container.querySelector('[data-console-toolbar-item=wrap] button')
      expect(wrap).toHaveAttribute('aria-pressed', 'true')
      expect(localStorage.getItem('console.wrapText')).toBeNull()
      await user.click(wrap!)
      expect(localStorage.getItem('console.wrapText')).toBe('0')
    } finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalWidth })
    }
  })

  it('自动换行在排版卡片中明确展示当前开关状态', async () => {
    const user = userEvent.setup()
    renderView()
    await user.click(screen.getByRole('button', { name: '终端工具' }))
    await user.click(screen.getByRole('tab', { name: /排版/ }))
    const wrap = screen.getByTestId('console-tool-wrap-switch')
    expect(screen.getByTestId('console-tool-wrap-status')).toHaveTextContent('关闭')
    expect(wrap).toHaveAttribute('aria-checked', 'false')
    await user.click(wrap)
    expect(screen.getByTestId('console-tool-wrap-status')).toHaveTextContent('开启')
    expect(wrap).toHaveAttribute('aria-checked', 'true')
  })

  it('「更多」菜单列出收纳项并可直接点击执行，不影响工具栏显示项', async () => {
    const user = userEvent.setup()
    renderView({ onFontSizeChange: vi.fn() })
    await user.click(screen.getByTestId('console-toolbar-more'))
    const wrapRow = await screen.findByTestId('console-toolbar-more-row-wrap')
    await user.click(within(wrapRow).getByRole('menuitem', { name: /自动换行/ }))

    await user.click(screen.getByRole('button', { name: '终端工具' }))
    await user.click(screen.getByRole('tab', { name: /排版/ }))
    expect(screen.getByTestId('console-tool-wrap-switch')).toHaveAttribute('aria-checked', 'true')
  })

  it('旧布局收纳的字号控件不会常驻，重新显示后也可以再次收纳', async () => {
    const user = userEvent.setup()
    seedStowedFontLayout()
    const onFontSizeChange = vi.fn()
    renderView({ onFontSizeChange, fontSize: 14 })
    const toolbar = within(screen.getByTestId('terminal-output-toolbar'))
    expect(toolbar.queryByRole('group', { name: '字号' })).toBeNull()
    fireEvent.keyDown(screen.getByTestId('console-output'), { key: '+', ctrlKey: true })
    expect(onFontSizeChange).toHaveBeenCalledWith(15)

    await user.click(toolbar.getByRole('button', { name: '终端工具' }))
    await user.click(screen.getByRole('tab', { name: /工具栏/ }))
    const stowed = screen.getByTestId('console-toolbar-row-stowed-fontSize')
    await user.click(within(stowed).getByRole('button', { name: '显示到工具栏' }))
    expect(toolbar.getByRole('group', { name: '字号' })).toBeInTheDocument()

    const shown = screen.getByTestId('console-toolbar-row-shown-fontSize')
    await user.click(within(shown).getByRole('button', { name: '收纳到更多菜单' }))
    expect(toolbar.queryByRole('group', { name: '字号' })).toBeNull()
    expect(JSON.parse(localStorage.getItem('jm.console.toolbarLayout') ?? '{}').stowed).toContain('fontSize')
  })

  it('工具侧栏「工具栏」卡片可收纳/显示项、切换对齐与图标+文字模式，并持久化', async () => {
    const user = userEvent.setup()
    const { container } = renderView({ onFontSizeChange: vi.fn() })
    const toolbar = container.querySelector('[data-testid="terminal-output-toolbar"]') as HTMLElement
    const bar = toolbar.querySelector('[data-toolbar-align]') as HTMLElement
    expect(within(toolbar).getByRole('group', { name: '字号' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '终端工具' }))
    const sidebar = screen.getByTestId('console-tool-sidebar')
    expect(sidebar).toBeInTheDocument()
    const workspace = container.querySelector('[data-testid="terminal-workspace"]') as HTMLElement
    expect(workspace.contains(sidebar)).toBe(false)
    expect(sidebar).toHaveClass('bg-card', 'text-card-foreground')
    await user.click(screen.getByRole('tab', { name: /工具栏/ }))

    const wrapRow = screen.getByTestId('console-toolbar-row-stowed-wrap')
    await user.click(within(wrapRow).getByRole('button', { name: '显示到工具栏' }))
    expect(toolbar.querySelector('[data-console-toolbar-item="wrap"]')).not.toBeNull()
    expect(JSON.parse(localStorage.getItem('jm.console.toolbarLayout') ?? '{}').shown).toContain('wrap')

    const wrapShownRow = screen.getByTestId('console-toolbar-row-shown-wrap')
    await user.click(within(wrapShownRow).getByRole('button', { name: '收纳到更多菜单' }))
    expect(toolbar.querySelector('[data-console-toolbar-item="wrap"]')).toBeNull()

    await user.click(screen.getByTestId('console-tool-align-right'))
    expect(bar).toHaveAttribute('data-toolbar-align', 'right')
    await user.click(screen.getByTestId('console-tool-mode-icon-text'))
    expect(bar).toHaveAttribute('data-toolbar-mode', 'icon-text')
    expect(within(toolbar).getByRole('button', { name: '搜索终端' })).toHaveTextContent('搜索终端')
    expect(JSON.parse(localStorage.getItem('jm.console.toolbarLayout') ?? '{}')).toMatchObject({
      align: 'right',
      displayMode: 'icon-text',
    })
  })

  it('按钮样式支持单个工具覆盖：只变对应按钮，全局切换会清空覆盖', async () => {
    const user = userEvent.setup()
    const { container } = renderView({
      toolbarActions: { reconnect: vi.fn() },
      onFontSizeChange: vi.fn(),
    })
    const toolbar = container.querySelector('[data-testid="terminal-output-toolbar"]') as HTMLElement
    const search = within(toolbar).getByRole('button', { name: '搜索终端' })
    const reconnect = within(toolbar).getByRole('button', { name: '重新连接' })
    expect(search).toHaveTextContent('')
    expect(reconnect).toHaveTextContent('')

    await user.click(screen.getByRole('button', { name: '终端工具' }))
    await user.click(screen.getByRole('tab', { name: /工具栏/ }))
    await user.click(screen.getByTestId('console-toolbar-style-shown-search'))
    expect(search).toHaveTextContent('搜索终端')
    expect(reconnect).toHaveTextContent('')
    expect(JSON.parse(localStorage.getItem('jm.console.toolbarLayout') ?? '{}').itemDisplayModes).toEqual({
      search: 'icon-text',
    })

    await user.click(screen.getByTestId('console-tool-mode-icon-text'))
    expect(search).toHaveTextContent('搜索终端')
    expect(reconnect).toHaveTextContent('重新连接')
    expect(JSON.parse(localStorage.getItem('jm.console.toolbarLayout') ?? '{}').itemDisplayModes).toEqual({})

    await user.click(screen.getByTestId('console-toolbar-style-shown-search'))
    expect(search).toHaveTextContent('')
    expect(reconnect).toHaveTextContent('重新连接')
    expect(JSON.parse(localStorage.getItem('jm.console.toolbarLayout') ?? '{}').itemDisplayModes).toEqual({
      search: 'icon',
    })
  })

  it.each(['布局编辑器', '更多菜单'])('%s 取消拖动只清除预览，正常松开才写入新顺序', async (surface) => {
    const user = userEvent.setup()
    seedStowedFontLayout()
    renderView({ onFontSizeChange: vi.fn() })
    const more = surface === '更多菜单'
    if (more) {
      await user.click(screen.getByTestId('console-toolbar-more'))
    } else {
      await user.click(screen.getByRole('button', { name: '终端工具' }))
      await user.click(screen.getByRole('tab', { name: /工具栏/ }))
    }
    const grip = screen.getByTestId(more ? 'console-toolbar-more-grip-fontSize' : 'console-toolbar-grip-stowed-fontSize')
    const row = more ? 'data-more-row-id' : 'data-toolbar-row-id'
    const order = () => Array.from(document.querySelectorAll(`[${row}]`), (el) => el.getAttribute(row))
    const key = 'jm.console.toolbarLayout'
    const original = order()
    const stored = localStorage.getItem(key)
    const dragToTop = () => {
      fireEvent.pointerDown(grip, { button: 0, clientX: 20, clientY: 30, pointerId: 1 })
      fireEvent.pointerMove(grip, { clientX: 20, clientY: -20, pointerId: 1 })
      expect(screen.getByTestId('console-toolbar-drag-preview')).toBeInTheDocument()
    }
    dragToTop()
    fireEvent.pointerCancel(grip, { pointerId: 1 })
    expect(screen.queryByTestId('console-toolbar-drag-preview')).toBeNull()
    expect(order()).toEqual(original)
    expect(localStorage.getItem(key)).toBe(stored)

    dragToTop()
    fireEvent.pointerUp(grip, { pointerId: 1 })
    expect(order()).not.toEqual(original)
    expect(JSON.parse(localStorage.getItem(key) ?? '{}').stowed[0]).toBe('fontSize')
  })

  it('拖拽布局项时显示跟随指针的浮起预览', () => {
    seedStowedFontLayout()
    renderView({ onFontSizeChange: vi.fn() })
    fireEvent.click(screen.getByRole('button', { name: '终端工具' }))
    fireEvent.click(screen.getByRole('tab', { name: /工具栏/ }))
    const grip = screen.getByTestId('console-toolbar-grip-stowed-fontSize')
    fireEvent.pointerDown(grip, { button: 0, clientX: 20, clientY: 30, pointerId: 1 })
    expect(screen.getByTestId('console-toolbar-drag-preview')).toHaveTextContent('字号')
    const editor = screen.getByTestId('console-toolbar-layout-editor')
    fireEvent.pointerUp(editor, { clientX: 20, clientY: 40, pointerId: 1 })
    expect(screen.queryByTestId('console-toolbar-drag-preview')).toBeNull()
  })

  it('工具侧栏页签支持关闭与右键菜单（关闭左侧/右侧/全部）', async () => {
    const user = userEvent.setup()
    renderView({ onFontSizeChange: vi.fn() })
    await user.click(screen.getByRole('button', { name: '终端工具' }))
    expect(screen.getByTestId('console-tool-sidebar')).toBeInTheDocument()

    fireEvent.contextMenu(screen.getByTestId('console-tool-tab-wrap-typography'))
    expect(await screen.findByTestId('console-tool-tab-context-menu')).toBeInTheDocument()
    expect(screen.getByTestId('console-tool-tab-menu-close-left')).toBeEnabled()
    await user.click(screen.getByTestId('console-tool-tab-menu-close-right'))
    expect(screen.queryByRole('tab', { name: /工具栏/ })).toBeNull()

    fireEvent.contextMenu(screen.getByTestId('console-tool-tab-wrap-history'))
    expect(await screen.findByTestId('console-tool-tab-menu-close-left')).toBeDisabled()
    await user.click(screen.getByTestId('console-tool-tab-menu-close-all'))
    expect(screen.queryByTestId('console-tool-sidebar')).toBeNull()
  })

  it('默认高频图标按钮均带快速 Tooltip（悬停后展示说明）', async () => {
    const user = userEvent.setup()
    renderView()
    const search = screen.getByRole('button', { name: '搜索终端' })
    await user.hover(search)
    expect(await screen.findByRole('tooltip')).toHaveTextContent('搜索终端')
    await user.unhover(search)
  })

  it('回溯服务端暂未就绪时显示继续加载入口，点击重试', () => {
    const loadEarlier = vi.fn()
    const { container } = renderView({
      historyBacktrack: historyBacktrack({ retryRequired: true, loadEarlier }),
    })
    const banner = container.querySelector('[data-testid="console-backtrack-banner"]') as HTMLElement
    expect(banner).toHaveTextContent('更早日志暂未就绪')
    fireEvent.click(banner.querySelector('button')!)
    expect(loadEarlier).toHaveBeenCalledTimes(1)
  })

  it('回溯加载中时顶部浮现紧凑状态条，不隐藏状态反馈', () => {
    const { container } = renderView({
      historyBacktrack: historyBacktrack({ loading: true }),
    })
    expect(container.querySelector('[data-testid="console-backtrack-banner"]')).toHaveTextContent(
      '正在加载更早日志…',
    )
  })

  it('禁用态可带直达动作（停机/崩溃态的「启动实例」按钮）。', () => {
    renderView({
      readOnly: true,
      disabledReason: '实例未运行',
      disabledAction: <button type="button">启动实例</button>,
    })
    expect(screen.getByRole('button', { name: '启动实例' })).toBeInTheDocument()
  })
})

describe('历史命令的运行状态与草稿', () => {
  const instanceId = 8
  const view = (readOnly = false, hidden = false, fetchToken?: ComponentProps<typeof InstanceConsoleView>['fetchToken']) => (
    <I18nextProvider i18n={testI18n}>
      <Activity mode={hidden ? 'hidden' : 'visible'}>
        <InstanceConsoleView
          instanceId={instanceId}
          historyBacktrack={historyBacktrack()}
          onNotify={vi.fn()}
          readOnly={readOnly}
          fetchToken={fetchToken}
        />
      </Activity>
    </I18nextProvider>
  )
  const history = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole('button', { name: '终端工具' }))
    await user.click(screen.getByRole('tab', { name: /历史命令/ }))
    return screen.getByRole('button', { name: '历史草稿' })
  }

  afterEach(() => {
    vi.restoreAllMocks()
    clearCommandHistory(instanceId)
  })

  it('历史菜单打开后切为只读时不发送，恢复可写后可以执行', async () => {
    const user = userEvent.setup()
    pushCommandHistory(instanceId, '历史草稿')
    const send = vi.spyOn(terminalSessionManager, 'sendCommand').mockImplementation(() => false)
    const { container, rerender } = render(view())
    fireEvent.contextMenu(await history(user))
    const execute = await screen.findByTestId('console-command-context-execute')
    expect(execute).toBeEnabled()
    rerender(view(true))
    expect(container.querySelector('textarea')).toBeDisabled()
    expect(execute).toBeDisabled()
    await user.click(execute)
    expect(send).not.toHaveBeenCalled()
    rerender(view())
    await user.click(execute)
    expect(send).toHaveBeenCalledExactlyOnceWith(instanceId, '历史草稿')
  })

  it('终端断线时也禁用历史命令执行，恢复后只发送一次', async () => {
    const user = userEvent.setup()
    pushCommandHistory(instanceId, '历史草稿')
    vi.spyOn(terminalSessionManager, 'acquire').mockImplementation(() => {})
    const state = vi.spyOn(terminalSessionManager, 'getState').mockReturnValue('closed')
    const subscription = vi.spyOn(terminalSessionManager, 'onStateChange').mockReturnValue(() => {})
    const send = vi.spyOn(terminalSessionManager, 'sendCommand').mockReturnValue(true)
    render(view(false, false, vi.fn()))
    fireEvent.contextMenu(await history(user))
    const execute = await screen.findByTestId('console-command-context-execute')
    expect(execute).toBeDisabled()
    await user.click(execute)
    expect(send).not.toHaveBeenCalled()
    state.mockReturnValue('connected')
    act(() => subscription.mock.calls.at(-1)![1]('connected'))
    expect(execute).toBeEnabled()
    await user.click(execute)
    expect(send).toHaveBeenCalledExactlyOnceWith(instanceId, '历史草稿')
  })

  it('返回终端保留手工编辑，再选择相同历史时仍可主动覆盖', async () => {
    const user = userEvent.setup()
    pushCommandHistory(instanceId, '历史草稿')
    const { container, rerender } = render(view())
    await user.click(await history(user))
    const input = container.querySelector('textarea')!
    expect(input).toHaveValue('历史草稿')
    await user.clear(input)
    await user.type(input, '用户后续编辑')
    rerender(view(false, true))
    rerender(view())
    expect(input).toHaveValue('用户后续编辑')
    await user.click(screen.getByRole('button', { name: '历史草稿' }))
    expect(input).toHaveValue('历史草稿')
  })
})
