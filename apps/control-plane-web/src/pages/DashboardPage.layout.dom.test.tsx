import { describe, it, expect, beforeEach, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'

import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { useConsoleStore } from '@/stores/console'
import DashboardPage from './DashboardPage'
// 布局用例挂载真实控制台和实例列表。先加载路由模块，避免把首次转换整个依赖树的耗时算进 DOM 等待。
import './InstanceDetailPage'
import './InstancesPage'

vi.mock('@/api/events', () => ({
  useInstanceEvents: () => undefined,
}))
// 布局夹具只替换实例数据和操作，保留路由所需的其他导出和真实的筛选查询。
vi.mock('@/api/instances', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/instances')>(),
  useInstances: () => ({ data: [{ id: 2, uuid: 'i-lobby', name: 'lobby-proxy', status: 'STOPPED' }] }),
  useInstanceSearch: () => ({ data: { items: [], total: 0, page: 1, pageSize: 30 } }),
  useInstance: () => ({ data: { id: 2, uuid: 'i-lobby', name: 'lobby-proxy', status: 'STOPPED', nodeId: 1, serverPort: 25577 } }),
  useSearchInstances: () => ({ data: { items: [], total: 0, page: 1, pageSize: 200 }, isLoading: false, isFetching: false }),
  useInstanceAggregate: () => ({ data: { total: 0, byStatus: { CRASHED: 0 }, byNode: [], byRole: {} } }),
  useStartInstance: () => ({ mutate: () => undefined }),
  useStopInstance: () => ({ mutate: () => undefined }),
  useRestartInstance: () => ({ mutate: () => undefined }),
  useRecheckInstance: () => ({ mutate: () => undefined, isPending: false }),
  useKillInstance: () => ({ mutate: () => undefined }),
  useDeleteInstance: () => ({ mutate: () => undefined }),
  useAdoptInstanceRuntime: () => ({ mutate: () => undefined }),
  useInstanceLifecyclePendingMap: () => new Map(),
  // 侧栏资源面板的标签编辑走实例更新 mutation，这里固定为成功。
  useUpdateInstance: () => ({ mutateAsync: async () => undefined }),
  // 实例控制台始终初始化重建 mutation，布局测试不触发实际重建。
  useRebuildInstance: () => ({ mutate: () => undefined }),
  // 路由挂 InstanceConsolePage 时会调用，固定为非搭建中。
  isProvisioningInstance: () => false,
  // 同上，损毁重建在途判定也已收敛为 api/instances 的具名导出（恒 false=非重建中）。
  isRebuildingInstance: () => false,
  // 实例控制台在设置页签读取运行环境；布局测试路由为概览页，禁用态空数据即可。
  useInstanceEnv: () => ({ data: undefined, isLoading: false, isError: false }),
}))
vi.mock('@/api/nodes', () => ({
  useNodes: () => ({ data: [{ id: 1, name: 'alpha', status: 1, diskUsage: 12 }] }),
}))
vi.mock('@/api/sidebarFreeLayout', () => ({
  useSidebarFreeLayout: () => ({ data: { version: 1, root: [] } }),
  useSaveSidebarFreeLayout: () => ({ mutateAsync: vi.fn(async (layout: unknown) => layout) }),
}))
vi.mock('@/api/metrics', () => ({
  useMetricOverview: () => ({ data: { totals: { onlineNodeCount: 1, runningInstances: 2 } } }),
  useInstanceMetrics: () => ({ data: { tps: 19.8, msptMillis: 28, memoryMb: 2048, heapMaxMb: 4096, cpuPercent: 36, onlinePlayers: 12, probeAvailable: false } }),
  // 实例概览会请求 TPS 时序，布局测试返回空序列即可。
  useMetricSeries: () => ({ data: { series: [] } }),
  // 侧栏行尾小字走 `useInstanceWindowMetrics`（内部用批量序列端点）：布局测试给空序列。
  useMetricSeriesBatch: () => ({ data: { series: {} } }),
}))
vi.mock('@/api/serverState', () => ({
  useServerState: () => ({ data: { connected: false, state: { server: { onlinePlayers: 12, maxPlayers: 200 } } } }),
}))
vi.mock('@/api/logs', () => ({
  useLogs: () => ({ data: { items: [] } }),
}))
vi.mock('@/api/tasks', () => ({
  useInstanceTask: () => ({ data: null }),
  useTasks: () => ({ data: { items: [], total: 0, limit: 100, offset: 0 } }),
}))
vi.mock('@/api/notification-feed', () => ({
  useFeedUnreadCount: () => ({ data: 0 }),
  useNotificationFeed: () => ({ data: { items: [] } }),
}))

/** 控制台 Shell 宽屏布局回归：外壳和工作区必须显式吃满可用宽度。 */
describe('DashboardPage 宽屏布局', () => {
  beforeEach(() => {
    loginMockUser()
    useConsoleStore.setState({ mobileNavRequest: 0, sidebarCollapsed: false, assistantDockOpen: false })
  })

  it('Shell、右列和工作区容器显式满宽，避免宽屏右侧留白', () => {
    const { container } = renderWithProviders(<DashboardPage />, { route: '/instances/2' })

    const shell = container.firstElementChild as HTMLElement
    const mainColumn = shell.querySelector('aside')?.nextElementSibling as HTMLElement
    const main = shell.querySelector('main') as HTMLElement

    expect(shell).toHaveClass('w-screen')
    expect(shell).toHaveClass('overflow-hidden')
    expect(shell).toHaveAttribute('data-slot', 'console-shell')
    expect(mainColumn).toHaveClass('w-full')
    expect(main).toHaveClass('w-full')
    expect(main).toHaveAttribute('data-slot', 'console-main')
  })

  it('折叠只改侧栏自身状态：外壳不再有「锁定宽度 / 动画落位」的第二段状态机', async () => {
    const user = userEvent.setup()
    const { container } = renderWithProviders(<DashboardPage />, { route: '/instances/2' })

    // 先等待懒加载的实例控制台落地，避免侧栏断言抢在路由组件初始化前完成。
    await waitFor(() => expect(container.querySelector('[data-page="instance-console"]')).toBeInTheDocument(), { timeout: 5_000 })

    const shell = container.querySelector('[data-slot="console-shell"]') as HTMLElement
    const sidebar = container.querySelector('[data-slot="console-sidebar"]') as HTMLElement
    const content = container.querySelector('[data-slot="console-content"]') as HTMLElement

    // 外壳**不得**承载侧栏折叠态：一旦挂上 data-sidebar-target，根组件就必须订阅 sidebarCollapsed，
    // 于是点一次 logo 要 reconcile 整棵树（实测 532ms）。折叠态只由侧栏自身的 data-state 表达，
    // 顶栏品牌列的宽度由 index.css 的 :has() 从这里派生。此断言即该约束的守护。
    expect(shell).not.toHaveAttribute('data-sidebar-target')
    expect(sidebar).toHaveAttribute('data-state', 'expanded')
    expect(content).toHaveClass('jm-console-content')
    // 阶段 6 补丁：`data-sidebar-layout` / `data-sidebar-motion`（320ms 落位状态机）整段退场，
    // 宽度过渡改由 `.jm-console-sidebar` 自己承担（见 console-shell-motion.test.ts）。
    expect(shell).not.toHaveAttribute('data-sidebar-layout')
    expect(shell).not.toHaveAttribute('data-sidebar-motion')

    // 【契约变更·本次】折叠入口**只有一处**：侧栏底部的常驻开关。
    // 顶栏品牌区那个已删除（它在折叠态被条件卸载，正是「缩回去展不开」的成因）；
    // 底部开关两种状态都常驻，是页面里唯一的出口——因此这里断言它唯一，防止有人再加回一个重复入口。
    const toggles = screen.getAllByRole('button', { name: '收起侧栏' })
    expect(toggles).toHaveLength(1)
    await user.click(toggles[0])

    // 目标态与侧栏状态同帧切换：没有中间态，也就没有「两段式位移」。
    expect(shell).not.toHaveAttribute('data-sidebar-target')
    expect(sidebar).toHaveAttribute('data-state', 'collapsed')
    // 内容区只是同一 flex 行的兄弟节点，外壳不再给它加任何过渡/平移钩子。
    expect(shell).not.toHaveAttribute('data-sidebar-motion')
  })

  it('顶栏是唯一一条：工作区切换在顶栏内，不再另起一行', async () => {
    const { container } = renderWithProviders(<DashboardPage />, { route: '/instances' })

    const header = container.querySelector('[data-slot="console-header"]') as HTMLElement
    // 【44px 而非 53px】顶栏整体收矮（用户要求「改矮一些、整体比例缩小」）：
    // 53px 里塞 24px logo + 13px 文字，纵向留白过多。44px 是「logo 24 + 上下 10」的自然高度。
    expect(header).toHaveClass('h-[44px]')
    expect(container.querySelector('[data-slot="console-workspace-bar"]')).toBeNull()
    expect(within(header).getByRole('navigation', { name: '工作区' })).toBeInTheDocument()
    // 顶栏不输出页名：页名只由内容页的大标题承担。
    expect(container.querySelector('[aria-label="breadcrumb"]')).toBeNull()
  })

  it('从工作区进入实例页后能选择当前页以外的标签', async () => {
    const user = userEvent.setup()
    server.use(
      http.get(API('/instances/filter-options'), () =>
        HttpResponse.json({ envOptions: [], tagOptions: ['other-page'] })),
    )
    renderWithProviders(<DashboardPage />, { route: '/instances?view=list' })
    const tags = await screen.findByRole('combobox', { name: '标签' })
    await waitFor(() => expect(tags).toBeEnabled())
    await user.click(tags)
    await user.click(await screen.findByRole('option', { name: 'other-page' }))
    await waitFor(() => expect(new URLSearchParams(window.location.search).get('tag')).toBe('other-page'))
  })

  it('移动端提供可见导航入口，并能展开导航面板', async () => {
    const user = userEvent.setup()
    renderWithProviders(<DashboardPage />, { route: '/instances' })

    const mobileNav = screen.getByLabelText('移动导航')
    expect(mobileNav).toHaveAttribute('data-slot', 'mobile-console-nav')

    // 底部工作区按钮只负责回到工作区首页，二级导航由顶栏左侧的侧栏入口打开。
    await user.click(screen.getByRole('button', { name: '打开导航' }))
    expect(mobileNav.querySelector('[data-slot="mobile-nav-panel"]')).toHaveAttribute('data-state', 'open')
    // 阶段 6：底部格子是「工作区」，面板里列该工作区下的分组。
    // 面板内容按权限裁剪（本用例未登录特定角色，`instance.read` / `node.read` 不可见），
    // 因此只断言本用例真正关心的事：面板里出现了可点链接。
    expect(within(mobileNav).getAllByRole('link').length).toBeGreaterThan(0)
  })

  it('移动端导航面板收起时保留关闭动画状态', async () => {
    const user = userEvent.setup()
    renderWithProviders(<DashboardPage />, { route: '/instances' })

    const mobileNav = screen.getByLabelText('移动导航')
    await user.click(screen.getByRole('button', { name: '打开导航' }))

    const panel = mobileNav.querySelector('[data-slot="mobile-nav-panel"]') as HTMLElement
    await waitFor(() => expect(panel).toHaveAttribute('data-state', 'open'))

    await user.click(within(mobileNav).getByRole('button', { name: '收起移动导航' }))

    expect(panel).toHaveAttribute('data-state', 'closed')
  })

  it('移动端群组网络面板只点亮当前子页面', async () => {
    const user = userEvent.setup()
    renderWithProviders(<DashboardPage />, { route: '/networks/topology' })

    const mobileNav = screen.getByLabelText('移动导航')
    // 阶段 6：群组网络已归入「服务器运维」工作区的「群组与工作台」分组。
    await user.click(screen.getByRole('button', { name: '打开导航' }))

    expect(within(mobileNav).getByRole('link', { name: '网络拓扑' })).toHaveAttribute('aria-current', 'page')
    expect(within(mobileNav).getByRole('link', { name: '分组管理' })).not.toHaveAttribute('aria-current')
  })

  it('浮窗打开才加载会话和模型，关闭后恢复入口焦点，重开保留草稿', async () => {
    const user = userEvent.setup()
    server.use(
      http.get(API('/assistant/conversations'), () => HttpResponse.json({ items: [] })),
      http.get(API('/assistant/models'), () => HttpResponse.json({ items: [], defaultModelId: null })),
    )
    const { queryClient } = renderWithProviders(<DashboardPage />, { route: '/instances' })
    const models = ['assistant', 'models']
    const conversations = ['assistant', 'chat', 'conversations']
    expect(queryClient.getQueryState(models)?.fetchStatus).toBe('idle')
    expect(queryClient.getQueryState(conversations)?.fetchStatus).toBe('idle')
    const trigger = screen.getByRole('button', { name: '打开 AI 助手' })
    await user.click(trigger)
    const dock = screen.getByRole('complementary', { name: 'AI 助手' })
    const field = await within(dock).findByRole('textbox', { name: '输入消息' })
    await waitFor(() => {
      expect(field).toHaveFocus()
      expect(queryClient.getQueryState(models)?.status).toBe('success')
      expect(queryClient.getQueryState(conversations)?.status).toBe('success')
    })
    await user.type(field, '保留这份草稿')
    await user.keyboard('{Escape}')
    expect(trigger).toHaveFocus()
    expect(screen.queryByRole('complementary', { name: 'AI 助手' })).toBeNull()
    await user.click(trigger)
    const reopened = await screen.findByRole('textbox', { name: '输入消息' })
    expect(reopened).toHaveValue('保留这份草稿')
    await user.clear(reopened)
    await user.keyboard('{Escape}')
  })

  it('直接打开助手页面会启用模型和会话查询', async () => {
    const { queryClient } = renderWithProviders(<DashboardPage />, { route: '/assistant' })
    await waitFor(() => {
      expect(queryClient.getQueryState(['assistant', 'models'])?.status).toBe('success')
      expect(queryClient.getQueryState(['assistant', 'chat', 'conversations'])?.status).toBe('success')
    })
  })
})
