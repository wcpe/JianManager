// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { useConsoleStore } from './console'
import { SIDEBAR_WIDTH_DEFAULT, SIDEBAR_WIDTH_MAX, SIDEBAR_WIDTH_MIN } from '@/lib/console/sidebar-layout'

/** 
 * 侧栏折叠态切换。
 *让顶部 logo 整体复用既有 `toggleSidebar` action 触发收缩/展开，
 * 折叠态下 logo 仍可点回展开。这里直接验证被复用的 store action：
 * 反复切换须在「展开 ⇄ 折叠」间严格取反，保证 logo 点击行为可预期。
 */
describe('useConsoleStore.toggleSidebar', () => {
  beforeEach(() => {
    // 每例从展开态起步，互不污染。
    useConsoleStore.setState({ sidebarCollapsed: false })
  })

  it('collapses an expanded sidebar', () => {
    useConsoleStore.getState().toggleSidebar()
    expect(useConsoleStore.getState().sidebarCollapsed).toBe(true)
  })

  it('expands a collapsed sidebar (logo 折叠态仍可点回展开)', () => {
    useConsoleStore.setState({ sidebarCollapsed: true })
    useConsoleStore.getState().toggleSidebar()
    expect(useConsoleStore.getState().sidebarCollapsed).toBe(false)
  })

  it('round-trips back to the original state after two toggles', () => {
    const before = useConsoleStore.getState().sidebarCollapsed
    useConsoleStore.getState().toggleSidebar()
    useConsoleStore.getState().toggleSidebar()
    expect(useConsoleStore.getState().sidebarCollapsed).toBe(before)
  })
})

/** 
 * 侧栏宽度持久化（可拖拽调宽）。
 * 状态真源在 store：拖动结束/键盘调整提交后写 localStorage，刷新挂载时读回并 clamp。
 */
describe('useConsoleStore.sidebarWidth', () => {
  beforeEach(() => {
    localStorage.clear()
    useConsoleStore.setState({ sidebarWidth: SIDEBAR_WIDTH_DEFAULT })
  })

  it('setSidebarWidth 更新状态并持久化到 localStorage', () => {
    useConsoleStore.getState().setSidebarWidth(320)
    expect(useConsoleStore.getState().sidebarWidth).toBe(320)
    expect(localStorage.getItem('sidebar.width')).toBe('320')
  })

  it('setSidebarWidth 取整并夹到最小/最大边界后持久化', () => {
    useConsoleStore.getState().setSidebarWidth(100)
    expect(useConsoleStore.getState().sidebarWidth).toBe(SIDEBAR_WIDTH_MIN)
    expect(localStorage.getItem('sidebar.width')).toBe(String(SIDEBAR_WIDTH_MIN))

    useConsoleStore.getState().setSidebarWidth(9999)
    expect(useConsoleStore.getState().sidebarWidth).toBe(SIDEBAR_WIDTH_MAX)
    expect(localStorage.getItem('sidebar.width')).toBe(String(SIDEBAR_WIDTH_MAX))

    useConsoleStore.getState().setSidebarWidth(287.6)
    expect(useConsoleStore.getState().sidebarWidth).toBe(288)
    expect(localStorage.getItem('sidebar.width')).toBe('288')
  })

  it('setSidebarWidth 收到非有限数时回退默认宽度', () => {
    useConsoleStore.getState().setSidebarWidth(Number.NaN)
    expect(useConsoleStore.getState().sidebarWidth).toBe(SIDEBAR_WIDTH_DEFAULT)
    expect(localStorage.getItem('sidebar.width')).toBe(String(SIDEBAR_WIDTH_DEFAULT))
  })

  it('模块初始化时读取持久值并 clamp 到合法区间', async () => {
    localStorage.setItem('sidebar.width', '9999')
    vi.resetModules()
    const { useConsoleStore: fresh } = await import('./console')
    expect(fresh.getState().sidebarWidth).toBe(SIDEBAR_WIDTH_MAX)
  })

  it('模块初始化时持久值非法则回退默认宽度', async () => {
    localStorage.setItem('sidebar.width', 'not-a-number')
    vi.resetModules()
    const { useConsoleStore: fresh } = await import('./console')
    expect(fresh.getState().sidebarWidth).toBe(SIDEBAR_WIDTH_DEFAULT)
  })
})
