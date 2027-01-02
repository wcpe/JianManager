import { describe, it, expect, beforeEach, vi } from 'vitest'
import { act, fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { useConsoleStore } from '@/stores/console'
import { ALL_PERMISSION_NODE_IDS, DEFAULT_ROLE_NODES } from '@/lib/shared/roles'
import { FAVORITES_KEY } from '@/lib/console/server-selection'
import { PINNED_TOOLS_KEY } from '@/lib/console/sidebar-tools'
import { SIDEBAR_WIDTH_DEFAULT } from '@/lib/console/sidebar-layout'
import WorkspaceSidebar from './WorkspaceSidebar'
import MobileConsoleNav from './MobileConsoleNav'

/** 
 * 数据源整模块 mock（重构件后）：侧栏的实例窗口 / 计数 / 节点与拓扑成员都来自这些 hook，
 * 用固定小数据集断言结构，不依赖假后端的规模与排序（那些由各页自己的 dom 用例守）。
 */
const { searchCalls } = vi.hoisted(() => ({ searchCalls: [] as unknown[][] }))
vi.mock('@/api/nodes', () => ({
  useNodes: () => ({
    data: [
      { id: 1, name: 'node-main', status: 1 },
      { id: 2, name: 'node-east', status: 0 },
    ],
  }),
}))
vi.mock('@/api/instances', () => ({
  useInstanceAggregate: () => ({
    data: { total: 42, byStatus: {}, byRole: {}, byNode: [{ nodeId: 1, count: 30 }, { nodeId: 2, count: 12 }] },
  }),
  useInstanceSearch: (params: unknown, enabled?: boolean) => {
    searchCalls.push([params, enabled])
    return {
      data: {
        items: [
          { id: 7, uuid: 'i-lobby', nodeId: 1, name: 'lobby-01', status: 'RUNNING', tags: '["env:prod","region:r1"]', type: 'minecraft_java', role: 'backend', serverPort: 25565, createdAt: '2026-10-01T08:00:00Z' },
          { id: 8, uuid: 'i-survival', nodeId: 1, name: 'survival-01', status: 'CRASHED', tags: '["env:prod","region:r1","zone:z1","survival","creative","infra"]', type: 'minecraft_java', role: 'backend', serverPort: 25566, createdAt: '2026-09-20T08:00:00Z' },
          { id: 9, uuid: 'i-mini', nodeId: 2, name: 'mini-01', status: 'STOPPED', tags: '["env:dev"]', type: 'minecraft_java', role: 'universal', serverPort: 25567, createdAt: '2026-08-15T08:00:00Z' },
        ],
        total: 3,
        page: 1,
        pageSize: 100,
      },
    }
  },
  useSearchInstances: () => ({ data: { items: [], total: 0, page: 1, pageSize: 200 } }),
  useUpdateInstance: () => ({ mutateAsync: vi.fn(async () => undefined), isPending: false }),
  useStartInstance: () => ({ mutate: vi.fn() }),
  useStopInstance: () => ({ mutate: vi.fn() }),
  useRestartInstance: () => ({ mutate: vi.fn() }),
}))
vi.mock('@/api/topology', () => ({
  useTopology: () => ({
    data: { networks: [{ id: 5, name: '生存群组', memberInstanceIds: [7] }] },
  }),
}))
vi.mock('@/api/sidebarFreeLayout', () => ({
  useSidebarFreeLayout: () => ({ data: { version: 1, root: [] } }),
  useSaveSidebarFreeLayout: () => ({ mutateAsync: vi.fn(async (layout: unknown) => layout) }),
}))
vi.mock('@/api/instanceGroups', () => ({
  // 侧栏「分组」段读后端组织分组树。这里给一棵三层小树，断言层级能渲染出来。
  useInstanceGroups: () => ({
    data: [
      { id: 100, uuid: 'g-root', name: '晨星集群', parentId: null, sort: 0, instanceCount: 3, memberInstanceIds: [] },
      { id: 101, uuid: 'g-region', name: '东岚大区', parentId: 100, sort: 0, instanceCount: 3, memberInstanceIds: [] },
      { id: 102, uuid: 'g-sg', name: '生存服组', parentId: 101, sort: 0, instanceCount: 2, memberInstanceIds: [7, 8] },
    ],
  }),
  useInstanceGroupSubtree: () => ({ data: [] }),
  useCreateInstanceGroup: () => ({ mutateAsync: vi.fn(async () => ({ id: 999, name: '新建分组' })) }),
  useUpdateInstanceGroup: () => ({ mutateAsync: vi.fn(async () => undefined) }),
  useDeleteInstanceGroup: () => ({ mutateAsync: vi.fn(async () => undefined) }),
  useMergeInstanceGroups: () => ({ mutateAsync: vi.fn(async () => undefined) }),
  useAddInstanceGroupMembers: () => ({ mutateAsync: vi.fn(async () => ({ added: 1 })) }),
  useRemoveInstanceGroupMembers: () => ({ mutateAsync: vi.fn(async () => undefined) }),
}))

/** 平台管理员登录（JWT + 权限 store 全开）。 */
function loginAsAdmin() {
  const payload = btoa(JSON.stringify({ userId: 1, username: 'admin', role: 10, exp: Math.floor(Date.now() / 1000) + 900 }))
  loginMockUser(`mock.${payload}.sig`)
  usePermissionsStore.setState({
    nodes: new Set(ALL_PERMISSION_NODE_IDS),
    roleKey: 'platform_admin',
    isPlatformAdmin: true,
    loaded: true,
  })
}

/** 用户组管理员登录：权限按种子收敛（无 node.read / user.read / system.*）。 */
function loginAsGroupAdmin() {
  const payload = btoa(JSON.stringify({ userId: 2, username: 'op', role: 1, exp: Math.floor(Date.now() / 1000) + 900 }))
  loginMockUser(`mock.${payload}.sig`)
  useAuthStore.setState({ role: 1 })
  usePermissionsStore.setState({
    nodes: new Set(DEFAULT_ROLE_NODES[1]),
    roleKey: 'group_admin',
    isPlatformAdmin: false,
    loaded: true,
  })
}

/** 
 * 新工作区侧栏（重构件后）。
 *
 * 只锁**结构与行为契约**（段顺序、工具收纳、资源面板数据联动、置顶、折叠态、权限收敛），不测视觉。
 */
describe('WorkspaceSidebar 工作区侧栏（重构件）', () => {
  beforeEach(() => {
    localStorage.clear()
    searchCalls.length = 0
    loginAsAdmin()
    useConsoleStore.setState({
      sidebarCollapsed: false,
      mobileNavRequest: 0,
      collapsedGroups: {},
      lastWorkspaceKey: null,
      sidebarWidth: SIDEBAR_WIDTH_DEFAULT,
    })
  })

  it('手机按需打开同一服务器面板，选中实例后保留页签并收起抽屉', async () => {
    vi.stubGlobal('innerWidth', 390)
    try {
      const user = userEvent.setup()
      useConsoleStore.setState({ mobileNavRequest: 1 })
      const { container } = renderWithProviders(<><WorkspaceSidebar /><MobileConsoleNav /></>, {
        route: '/instances/1?tab=players&keep=1',
      })
      const dialog = await screen.findByRole('dialog')
      expect(container.querySelector('[data-slot="console-sidebar"]')).toBeNull()
      expect(within(dialog).getByRole('tab', { name: '导航' })).toHaveAttribute('aria-selected', 'true')
      expect(screen.queryByTestId('sidebar-resource-panel')).toBeNull()
      expect(searchCalls).toHaveLength(0)

      await user.click(within(dialog).getByRole('tab', { name: '服务器' }))
      expect(screen.getAllByTestId('sidebar-resource-panel')).toHaveLength(1)
      expect(within(dialog).getByRole('textbox', { name: '搜索服务器' })).toBeInTheDocument()
      await user.click(within(dialog).getByText('lobby-01'))
      expect(window.location.pathname).toBe('/instances/7')
      expect(window.location.search).toBe('?tab=players&keep=1')
      expect(dialog).toHaveAttribute('data-state', 'closed')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('手机端权限收窄后卸载服务器列表，横屏切回桌面时只渲染一份资源区', async () => {
    vi.stubGlobal('innerWidth', 390)
    try {
      const user = userEvent.setup()
      useConsoleStore.setState({ mobileNavRequest: 1 })
      renderWithProviders(<><WorkspaceSidebar /><MobileConsoleNav /></>, { route: '/' })
      const dialog = await screen.findByRole('dialog')
      await user.click(within(dialog).getByRole('tab', { name: '服务器' }))
      act(() => {
        usePermissionsStore.setState({ nodes: new Set(['network.read']), isPlatformAdmin: false, roleKey: 'group_admin' })
      })
      expect(within(dialog).queryByRole('tab', { name: '服务器' })).toBeNull()
      expect(screen.queryByTestId('sidebar-resource-panel')).toBeNull()
      act(() => { loginAsAdmin() })
      await user.click(within(dialog).getByRole('tab', { name: '服务器' }))
      vi.stubGlobal('innerWidth', 1024)
      fireEvent.resize(window)
      expect(within(dialog).queryByTestId('sidebar-resource-panel')).toBeNull()
      expect(screen.getAllByTestId('sidebar-resource-panel')).toHaveLength(1)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('结构：壳类与段顺序（固定入口 / 资源区 / 底部常驻），标题行已移除', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const aside = container.querySelector('[data-slot="console-sidebar"]') as HTMLElement

    // 沿用旧壳的槽位名与类：宽度动画（jm-*）与折叠态 CSS 仍按这套钩子工作。
    expect(aside).toHaveClass('jm-console-sidebar')
    expect(aside).toHaveClass('w-[var(--sidebar-expanded-width,246px)]')
    expect(aside).toHaveAttribute('data-state', 'expanded')
    expect(aside.querySelector('[data-slot="sidebar-drawer"]')).toHaveClass('jm-sidebar-drawer')

    const surface = aside.querySelector('[data-slot="console-sidebar-surface"]') as HTMLElement
    const shortcuts = surface.querySelector('[data-slot="side-nav-shortcuts"]') as HTMLElement
    const resource = surface.querySelector('[data-slot="side-nav-resource"]') as HTMLElement
    const bottom = surface.querySelector('[data-slot="side-nav-bottom"]') as HTMLElement

    expect([shortcuts, resource, bottom].every(Boolean)).toBe(true)
    expect(shortcuts.compareDocumentPosition(resource) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(resource.compareDocumentPosition(bottom) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // 工作区名标题行已移除（「不要留」），侧栏无障碍名仍由 aside 提供。
    expect(surface.querySelector('[data-slot="side-nav-head"]')).toBeNull()
    expect(aside).toHaveAttribute('aria-label', '服务器运维导航')
  })

  it('固定入口来自真实登记：首页 / 服务器 / 节点，实例与节点带计数', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const shortcuts = container.querySelector('[data-slot="side-nav-shortcuts"]') as HTMLElement

    expect(within(shortcuts).getByRole('link', { name: '首页' })).toBeInTheDocument()
    // 计数口径：实例总数取聚合（42），节点数取节点列表长度（2）。
    expect(within(shortcuts).getByRole('link', { name: /^服务器/ })).toHaveTextContent('42')
    expect(within(shortcuts).getByRole('link', { name: /^节点/ })).toHaveTextContent('2')
  })

  it('底部只剩「更多」入口；已收纳的工具不在底部占位', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/networks/topology' })
    const bottom = container.querySelector('[data-slot="side-nav-bottom"]') as HTMLElement

    // 默认全部工具处于「已收纳」：底部不渲染任何工具链接，只有一个「更多」入口。
    for (const name of ['网络拓扑', '分组管理', '超级工作台', '导播台']) {
      expect(within(bottom).queryByRole('link', { name })).toBeNull()
    }
    expect(within(bottom).getByTestId('sidebar-tools-more')).toBeInTheDocument()
  })

  it('置回的工具在底部有独立一段（与「更多」菜单同源），没有置回时整段与分隔线都不渲染', async () => {
    const user = userEvent.setup()
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const bottom = container.querySelector('[data-slot="side-nav-bottom"]') as HTMLElement

    // 【契约变更·本次】「显示在侧边栏」原本没有渲染位置（拖回后哪儿都不出现）。
    // 现在它在偏好块上方有自己的段；一个都没置回时整段不渲染，偏好块顶部的分隔线也一并消失
    // （用户明确指出：没放任何东西时那条横线是多余的）。
    expect(container.querySelector('[data-slot="sidebar-pinned-tools"]')).toBeNull()
    const prefs = container.querySelector('[data-slot="console-sidebar-preferences"]') as HTMLElement
    expect(getComputedStyle(prefs).borderTopWidth === '1px').toBe(false)

    // 置回一个工具 → 段出现、真链接可点、分隔线回来。
    localStorage.setItem(PINNED_TOOLS_KEY, JSON.stringify(['/super']))
    const { container: after } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const section = after.querySelector('[data-slot="sidebar-pinned-tools"]') as HTMLElement
    expect(section).not.toBeNull()
    expect(within(section).getByRole('link', { name: /超级工作台/ })).toHaveAttribute('href', '/super')

    // 菜单里的「显示在侧边栏」区与它是同一份偏好（不出现两套状态）。
    await user.click(within(bottom).getByTestId('sidebar-tools-more'))
    expect(screen.getByTestId('sidebar-tool-row-shown-/super')).toBeInTheDocument()
  })

  it('资源面板：搜索 + 筛选 + 一个分组方式下拉 + 服务器列表；无「选择服务器」', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const resource = container.querySelector('[data-slot="side-nav-resource"]') as HTMLElement

    expect(within(resource).getByTestId('sidebar-resource-panel')).toBeInTheDocument()
    expect(within(resource).getByRole('textbox', { name: '搜索服务器' })).toBeInTheDocument()
    const panel = within(resource)
    expect(panel.getAllByRole('combobox')).toHaveLength(1)
    expect(panel.getByRole('combobox', { name: '分组方式' })).toHaveTextContent('按节点')
    expect(panel.getByRole('button', { name: '筛选与排序' })).toBeEnabled()
    expect(within(resource).queryByRole('button', { name: '选择服务器' })).toBeNull()

    // 默认分组方式=按节点：组头取节点名，行取窗口实例（名称序）。
    expect(within(resource).getByText('node-main')).toBeInTheDocument()
    expect(within(resource).getByText('node-east')).toBeInTheDocument()
    expect(within(resource).getByText('lobby-01')).toBeInTheDocument()
    expect(within(resource).getByText('survival-01')).toBeInTheDocument()
    expect(within(resource).getByText('mini-01')).toBeInTheDocument()
  })

  it('切换分组会更新实例归属，返回节点视图时仍保留该节点的折叠选择', async () => {
    const user = userEvent.setup()
    renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const panel = within(screen.getByTestId('sidebar-resource-panel'))
    const section = () => panel.getByRole('button', { name: 'node-main · 展开/折叠' })
    const mode = panel.getByRole('combobox', { name: '分组方式' })
    await user.click(section())
    expect(section()).toHaveAttribute('aria-expanded', 'false')
    expect(panel.queryByText('lobby-01')).not.toBeInTheDocument()
    expect(panel.getByText('mini-01')).toBeVisible()

    await user.click(mode)
    await user.click(await screen.findByRole('option', { name: '按分组' }))
    expect(panel.getByText('生存服组')).toBeVisible()
    expect(panel.getByText('lobby-01')).toBeVisible()
    expect(panel.queryByText('node-main')).not.toBeInTheDocument()

    await user.click(mode)
    await user.click(await screen.findByRole('option', { name: '按节点' }))
    expect(section()).toHaveAttribute('aria-expanded', 'false')
    expect(panel.queryByText('lobby-01')).not.toBeInTheDocument()
    await user.click(section())
    expect(section()).toHaveAttribute('aria-expanded', 'true')
    expect(panel.getByText('lobby-01')).toBeVisible()
  })

  it('群组折叠只隐藏拓扑中的成员，重进工作区仍能展开原群组', async () => {
    const user = userEvent.setup()
    localStorage.setItem('jm.sidebar.groupMode', 'network')
    const initial = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const panel = () => within(screen.getByTestId('sidebar-resource-panel'))
    const group = () => panel().getByRole('button', { name: '生存群组 · 展开/折叠' })
    expect(panel().getByText('lobby-01')).toBeVisible()
    await user.click(group())
    expect(group()).toHaveAttribute('aria-expanded', 'false')
    expect(panel().queryByText('lobby-01')).not.toBeInTheDocument()
    expect(panel().getByText('survival-01')).toBeVisible()
    initial.unmount()

    renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    expect(group()).toHaveAttribute('aria-expanded', 'false')
    await user.click(group())
    expect(panel().getByText('lobby-01')).toBeVisible()
  })

  it('单独的筛选菜单可排序并按状态过滤，保持当前分组维度', async () => {
    const user = userEvent.setup()
    renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const panel = within(screen.getByTestId('sidebar-resource-panel'))
    const filter = panel.getByRole('button', { name: '筛选与排序' })
    const mode = panel.getByRole('combobox', { name: '分组方式' })
    await user.click(filter)
    const menu = within(await screen.findByRole('menu'))
    expect(menu.queryByRole('menuitem', { name: '按分组' })).not.toBeInTheDocument()
    await user.click(menu.getByRole('menuitemradio', { name: '按状态（异常优先）' }))
    const rows = panel.getAllByTestId('sidebar-resource-row')
    expect(within(rows[0]).getByText('survival-01')).toBeVisible()
    await user.click(filter)
    await user.click(await screen.findByRole('menuitemcheckbox', { name: '运行中' }))
    expect(panel.getByText('lobby-01')).toBeVisible()
    expect(panel.queryByText('survival-01')).not.toBeInTheDocument()
    expect(panel.queryByText('mini-01')).not.toBeInTheDocument()
    expect(mode).toHaveTextContent('按节点')
  })

  it('服务器列表虚拟化：只挂载可视窗口内的行，不随窗口总量线性增长', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const list = container.querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement

    // 列表是滚动容器（虚拟化的前提：高度由容器自身量出）。
    expect(list).toBeInTheDocument()
    expect(list.className).toContain('overflow-y-auto')

    // 每台服务器在 DOM 里只出现一次（虚拟化不得重复挂载同一行）。
    const rows = list.querySelectorAll('[data-testid="sidebar-resource-row"]')
    const names = [...rows].map((row) => row.textContent ?? '')
    expect(new Set(names).size).toBe(names.length)

    // 【有意的取舍】jsdom 里 `clientHeight` 恒为 0 → 回退视口 900px，窗口覆盖 3 行数据全部可见。
    // 真实浏览器下窗口只挂载 ~20 行，这条断言在 jsdom 里验证的是「机制存在且不丢行」，
    // 千行滚动行为由浏览器实测（护栏要求：性能结论必须真机佐证）。
    expect(rows.length).toBeGreaterThan(0)
    expect(rows.length).toBeLessThanOrEqual(3)
  })

  it('服务器行显示名称、状态和在线人数，行高与虚拟化常量一致', () => {
    // 先清空收藏：否则收藏行会被提到「置顶区」、从分组列表里剔除，这里就取不到行来断言。
    localStorage.removeItem(FAVORITES_KEY)
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const list = container.querySelector('[data-slot="sidebar-resource-list"]') as HTMLElement
    const rows = [...list.querySelectorAll('[data-testid="sidebar-resource-row"]')]
    expect(rows.length).toBeGreaterThan(0)

    // 【行高契约】`SERVER_ROW_HEIGHT` 与行盒高度必须严格一致，否则虚拟窗口逐行漂移。
    // 这里断言的是**渲染出来的类名**（jsdom 不套样式表，量不出 56px）：
    // 高度是 `h-[56px]` 这一个来源，改动 CSS 时这条会立刻失败，提醒同步常量。
    for (const row of rows) expect(row.className).toContain('h-[56px]')

    const first = rows[0]
    expect(first.querySelector('[data-slot="sidebar-row-name"]')).toHaveTextContent('lobby-01')
    expect(first.querySelector('[data-testid="sidebar-instance-status"]')).toHaveTextContent('运行中')

    // 在线人数与指标分别展示，状态标签不会挤占首行名称。
    const rightCol = first.querySelector('[data-slot="sidebar-row-players"]') as HTMLElement
    expect(rightCol).not.toBeNull()
    expect(rightCol.querySelectorAll('span.block')).toHaveLength(0)
    expect(rightCol.textContent ?? '').not.toMatch(/tps|%|G/)
  })

  it('服务器行第二行常驻类别徽标：有备注时接 `· 备注`，无备注时只剩徽标', () => {
    localStorage.removeItem(FAVORITES_KEY)
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const rows = [...container.querySelectorAll('[data-testid="sidebar-resource-row"]')]
    expect(rows.length).toBeGreaterThan(0)

    // mock 实例均无 `kind` 字段 → 走 role/type 回退推断：
    // 三台都是 minecraft_java + backend/universal，故都应显示「插件服」。
    for (const row of rows) {
      expect(row.textContent).toContain('插件服')
    }

    // 第二行结构：徽标常驻（备注为空时这一行也不空——这正是选它的理由）。
    const badge = rows[0].querySelector('span.rounded-\\[3px\\]') ?? [...rows[0].querySelectorAll('span')].find((s) => s.textContent === '插件服')
    expect(badge).toBeTruthy()
  })

  it('搜索经防抖落定后才下发服务端 q', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
      const input = screen.getByRole('textbox', { name: '搜索服务器' })
      const latestQuery = () => (searchCalls.at(-1)?.[0] as { q?: string } | undefined)?.q
      fireEvent.change(input, { target: { value: 'lob' } })
      act(() => { vi.advanceTimersByTime(200) })
      fireEvent.change(input, { target: { value: 'lobby' } })
      act(() => { vi.advanceTimersByTime(299) })
      expect(latestQuery()).toBeUndefined()
      act(() => { vi.advanceTimersByTime(1) })
      expect(latestQuery()).toBe('lobby')
    } finally {
      vi.useRealTimers()
    }
  })

  it('置顶：行内按钮写入收藏（置顶）并可取消', async () => {
    const user = userEvent.setup()
    renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })

    // 默认「按节点」分组下窗口实例直接成行，钉按钮就在行内。
    await user.click(screen.getByRole('button', { name: '置顶：lobby-01' }))
    expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toEqual([{ id: 7, name: 'lobby-01', status: 'RUNNING', nodeId: 1, uuid: 'u-7' }].map(({ id, name, status, nodeId }) => expect.objectContaining({ id, name, status, nodeId })))
    expect(screen.getByRole('button', { name: '取消置顶：lobby-01' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: '取消置顶：lobby-01' }))
    expect(JSON.parse(localStorage.getItem(FAVORITES_KEY) ?? '[]')).toEqual([])
  })

  it('普通服务器行进入实例时保留当前控制台 query 参数', async () => {
    const user = userEvent.setup()
    renderWithProviders(<WorkspaceSidebar />, { route: '/instances/1?tab=players&keep=1' })

    await user.click(screen.getAllByRole('button', { name: /lobby-01/ })[0])

    expect(window.location.pathname).toBe('/instances/7')
    expect(window.location.search).toBe('?tab=players&keep=1')
  })

  it('置顶服务器行与普通行使用同一套实例入口 query 规则', async () => {
    const user = userEvent.setup()
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([{ id: 7, uuid: 'i-lobby', nodeId: 1, name: 'lobby-01', status: 'RUNNING' }]))
    renderWithProviders(<WorkspaceSidebar />, { route: '/instances/1?tab=resource&seg=env&keep=1' })

    await user.click(screen.getAllByRole('button', { name: /lobby-01/ })[0])

    expect(window.location.pathname).toBe('/instances/7')
    expect(window.location.search).toBe('?tab=resource&seg=env&keep=1')
  })

  it('折叠态：资源区 grid 收起（不是瞬跳卸载），固定入口与工具轨仍在', () => {
    useConsoleStore.setState({ sidebarCollapsed: true })
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })
    const aside = container.querySelector('[data-slot="console-sidebar"]') as HTMLElement

    expect(aside).toHaveAttribute('data-state', 'collapsed')
    expect(aside).toHaveAttribute('data-collapsed', 'true')
    // 折叠态宽度由 data-state + CSS 高优先级变量规则控制（不再依赖固定宽度类），
    // 拖动把手在折叠态不渲染。
    expect(aside.querySelector('[data-testid="sidebar-resize-handle"]')).toBeNull()
    const resource = aside.querySelector('[data-slot="side-nav-resource"]') as HTMLElement
    // 资源区收起方式同头段：grid-rows 0fr + 淡出（`hidden` 不可过渡，会触发二次布局）。
    expect(resource).toHaveClass('grid-rows-[0fr]')
    expect(screen.getByRole('link', { name: '首页' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '服务器' })).toBeInTheDocument()
  })

  it('权限收敛：无 instance.read 时不展示实例或本地收藏快照', () => {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([
      { id: 88, name: 'old-private-server', uuid: 'i-88', status: 'RUNNING', nodeId: 1 },
    ]))
    loginAsGroupAdmin()
    usePermissionsStore.setState({ nodes: new Set(['network.read']), isPlatformAdmin: false, loaded: true })
    renderWithProviders(<WorkspaceSidebar />, { route: '/instances' })

    expect(screen.queryByText('lobby-01')).toBeNull()
    expect(screen.queryByText('old-private-server')).toBeNull()
    expect(screen.queryByTestId('sidebar-resource-panel')).toBeNull()
    // 权限裁剪与旧侧栏同语义：无 instance.read / node.read 时对应入口不出现；
    // 组内可读的入口照常保留（服务器运维域仍可进群组与工作台）。
    expect(screen.queryByRole('link', { name: '服务器' })).toBeNull()
    expect(screen.queryByRole('link', { name: /节点/ })).toBeNull()
    // 工具默认全部「已收纳」，底部只留「更多」入口——故这里断言入口在、链接不在。
    expect(screen.getByTestId('sidebar-tools-more')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /网络拓扑/ })).toBeNull()
  })

  it('平台设置工作区的底栏保留主题和语言切换', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/users' })

    const bottom = container.querySelector('[data-slot="side-nav-bottom"]') as HTMLElement
    const preferences = bottom.querySelector('[data-slot="console-sidebar-preferences"]') as HTMLElement
    expect(preferences).toBeInTheDocument()
    // 主题色与明暗切换当前只在侧栏底部（/settings 的「外观」明说不重复主题色）。
    expect(within(preferences).getByRole('button', { name: '切换主题' })).toBeInTheDocument()
    expect(within(preferences).getByTestId('sidebar-language')).toBeEnabled()
    expect(within(preferences).queryByText(/^v\d/)).toBeNull()
    expect(preferences.querySelector('a')).toBeNull()
  })

  it('平台管理按权限展示可展开的导航分组', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/users' })

    const groups = container.querySelector('[data-slot="console-sidebar-groups"]') as HTMLElement
    expect(groups).not.toBeNull()
    const identity=within(groups).getByRole('button',{name:'身份与权限'})
    expect(identity).toHaveAttribute('aria-expanded','true')
    fireEvent.click(identity)
    expect(within(groups).queryByRole('link',{name:'用户'})).toBeNull()
    fireEvent.click(identity)
    expect(within(groups).getByRole('button',{name:'系统维护'})).toBeInTheDocument()
    // 导航行是 link；`aria-current` 落在 `<a>` 上才被读屏当作「当前页」。
    expect(within(groups).getByRole('link', { name: '用户' })).toHaveAttribute('aria-current', 'page')
    expect(within(groups).getByRole('link', { name: '关于' })).toHaveAttribute('href', '/about')
    expect(groups.querySelector('a[href="/licenses"]')).toBeNull()
    expect(container.querySelector('[data-slot="sidebar-tool-rail"]')).toBeNull()
  })

  it('非服务器运维工作区折叠态：全部入口压成图标轨', () => {
    useConsoleStore.setState({ sidebarCollapsed: true })
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/users' })

    expect(container.querySelector('[data-slot="console-sidebar-groups"]')).toBeNull()
    const rail = container.querySelector('[data-slot="side-nav-shortcuts"]') as HTMLElement
    expect(within(rail).getByRole('link', { name: '用户' })).toBeInTheDocument()
    expect(within(rail).getByRole('link', { name: '关于' })).toHaveAttribute('href', '/about')
    expect(rail.querySelector('a[href="/licenses"]')).toBeNull()
  })

  it('侧栏宽度：挂载时把持久化宽度写入外壳 CSS 变量，拖动松手后提交并持久化', () => {
    useConsoleStore.setState({ sidebarWidth: 320 })
    const { container } = renderWithProviders(
      <div data-slot="console-shell">
        <WorkspaceSidebar />
      </div>,
      { route: '/instances' },
    )
    const shell = container.querySelector('[data-slot="console-shell"]') as HTMLElement
    expect(shell.style.getPropertyValue('--sidebar-expanded-width')).toBe('320px')

    const handle = container.querySelector('[data-testid="sidebar-resize-handle"]') as HTMLElement
    expect(handle).not.toBeNull()
    expect(handle).toHaveAttribute('aria-valuenow', '320')

    // 拖动：起点 100px → 松手 160px（+60）→ 提交 380 并持久化。
    fireEvent.pointerDown(handle, { clientX: 100, button: 0, pointerType: 'mouse' })
    expect(shell).toHaveAttribute('data-sidebar-resizing', 'true')
    fireEvent.pointerMove(window, { clientX: 160 })
    expect(shell.style.getPropertyValue('--sidebar-expanded-width')).toBe('380px')
    // 拖动过程中不写 store（只在松手时提交一次）。
    expect(useConsoleStore.getState().sidebarWidth).toBe(320)

    fireEvent.pointerUp(window, { clientX: 160 })
    expect(useConsoleStore.getState().sidebarWidth).toBe(380)
    expect(localStorage.getItem('sidebar.width')).toBe('380')
    expect(shell.style.getPropertyValue('--sidebar-expanded-width')).toBe('380px')
    expect(shell).not.toHaveAttribute('data-sidebar-resizing')
  })

  it('当前实例路由传入 activeInstanceId：对应行高亮，其他行不选中', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances/7' })
    const resource = container.querySelector('[data-slot="side-nav-resource"]') as HTMLElement
    const rows = [...resource.querySelectorAll('[data-testid="sidebar-resource-row"]')]
    const selected = rows.find((row) => row.textContent?.includes('lobby-01')) as HTMLElement
    const other = rows.find((row) => row.textContent?.includes('survival-01')) as HTMLElement
    expect(selected).toHaveAttribute('data-selected', 'true')
    expect(other).not.toHaveAttribute('data-selected')
  })

  it('非数字实例路由不传 activeInstanceId（无选中行）', () => {
    const { container } = renderWithProviders(<WorkspaceSidebar />, { route: '/instances/new' })
    const resource = container.querySelector('[data-slot="side-nav-resource"]') as HTMLElement
    expect(resource.querySelector('[data-selected="true"]')).toBeNull()
  })

  it('侧栏宽度：键盘方向键步进后经 store 持久化并同步到外壳', () => {
    useConsoleStore.setState({ sidebarWidth: 246 })
    const { container } = renderWithProviders(
      <div data-slot="console-shell">
        <WorkspaceSidebar />
      </div>,
      { route: '/instances' },
    )
    const shell = container.querySelector('[data-slot="console-shell"]') as HTMLElement
    const handle = container.querySelector('[data-testid="sidebar-resize-handle"]') as HTMLElement

    fireEvent.keyDown(handle, { key: 'ArrowRight' })
    expect(useConsoleStore.getState().sidebarWidth).toBe(262)
    expect(localStorage.getItem('sidebar.width')).toBe('262')
    expect(shell.style.getPropertyValue('--sidebar-expanded-width')).toBe('262px')

    fireEvent.keyDown(handle, { key: 'ArrowLeft' })
    expect(useConsoleStore.getState().sidebarWidth).toBe(246)
    expect(localStorage.getItem('sidebar.width')).toBe('246')
  })
})
