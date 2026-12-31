import { describe, it, expect, vi } from 'vitest'
import { act, fireEvent, render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import type { ComponentProps, ReactNode } from 'react'
import { Activity, Boxes, LayoutDashboard, Server, ShieldCheck } from 'lucide-react'
import { MobileConsoleNav } from '@/components/views/console/MobileConsoleNav'
import type { WorkspaceDef } from '@/lib/console/workspace-navigation'
import type { SidebarLinkArgs } from '@/components/views/console/sidebar-link'

/** 
 * 手机端底部导航 · 受控视图测。
 *
 * 补的是**展示契约**（阶段 6）：底部格子一格一个**工作区**（≤5 个）、
 * 点击格子回到工作区落地页，顶栏请求打开面板，点击子项收起面板、工作区激活高亮。
 * 权限裁剪与路由联动由应用侧接线层承担。
 */
const testI18n = i18n.createInstance()
void testI18n.use(initReactI18next).init({
  lng: 'zh-CN',
  fallbackLng: 'zh-CN',
  resources: {
    'zh-CN': {
      translation: {
        header: { mobileNavigation: '导航' },
        nav: {
          overview: '总览',
          cluster: '服务器运维',
          monitoring: '监控',
          system: '系统',
          servers: '服务器',
          instances: '全部服务器',
          nodes: '节点',
          auditSettings: '账户与审计',
          settings: '平台设置',
        },
      },
    },
  },
  interpolation: { escapeValue: false },
})

/** 测试自备的链接渲染：朴素 `<a>`（无需路由库），支持函数式 className 并透传 onClick。 */
function renderLink({ to, className, onClick, children }: SidebarLinkArgs) {
  return (
    <a href={to} className={typeof className === 'function' ? className(false) : className} onClick={onClick}>
      {children}
    </a>
  )
}

const workspaces: WorkspaceDef[] = [
  {
    key: 'ops',
    labelKey: 'nav.overview',
    icon: LayoutDashboard,
    groups: [
      {
        key: 'cluster',
        labelKey: 'nav.cluster',
        icon: Boxes,
        children: [
          { to: '/instances', labelKey: 'nav.instances', icon: Server },
          { to: '/nodes', labelKey: 'nav.nodes', icon: Server },
        ],
      },
    ],
  },
  {
    key: 'platform',
    labelKey: 'nav.system',
    icon: ShieldCheck,
    groups: [
      {
        key: 'settings',
        labelKey: 'nav.auditSettings',
        icon: ShieldCheck,
        sections: [
          { labelKey: 'nav.auditSettings', children: [{ to: '/settings', labelKey: 'nav.settings', icon: ShieldCheck }] },
        ],
      },
    ],
  },
  {
    key: 'observability',
    labelKey: 'nav.cluster',
    icon: Activity,
    groups: [
      {
        key: 'monitoring',
        labelKey: 'nav.monitoring',
        icon: Activity,
        // 分组自身即链接（模拟「资源」组下的首页），用于验证叶子分组渲染
        to: '/monitor',
      },
    ],
  },
]

function renderNav(props: Partial<ComponentProps<typeof MobileConsoleNav>> = {}) {
  const merged = { workspaces, pathname: '/', renderLink, onWorkspaceChange: vi.fn(), ...props }
  const { container } = render(
    <I18nextProvider i18n={testI18n}>
      <MobileConsoleNav {...merged} />
    </I18nextProvider> as ReactNode,
  )
  return { ...merged, container }
}

describe('MobileConsoleNav（移动端底部导航受控视图）', () => {
  it('底部格子一格一个工作区，点击后切到对应工作区首页。', async () => {
    const rendered = renderNav()
    const nav = screen.getByRole('navigation', { name: '移动导航' })
    expect(within(nav).getByRole('button', { name: /总览/ })).toBeInTheDocument()
    expect(within(nav).getByRole('button', { name: /系统/ })).toBeInTheDocument()
    expect(within(nav).queryAllByRole('link')).toHaveLength(0)
    await userEvent.setup().click(within(nav).getByRole('button', { name: /系统/ }))
    expect(rendered.onWorkspaceChange).toHaveBeenCalledWith('platform')
    expect(nav.querySelector('[data-slot="mobile-nav-panel"]')).toBeNull()
  })

  it('许可详情不在菜单中，仍激活平台管理并打开对应导航', async () => {
    renderNav({ pathname: '/licenses', openRequest: 1 })
    const panel = await screen.findByRole('dialog', { name: '系统' })
    expect(within(panel).getByRole('link', { name: '平台设置' })).toBeVisible()
    expect(screen.getByRole('button', { name: '系统' })).toHaveAttribute('aria-current', 'page')
  })

  it('顶栏请求打开当前工作区面板。', async () => {
    renderNav({ openRequest: 1 })
    await waitFor(() => expect(screen.getByRole('dialog', { name: '总览' })).toBeInTheDocument())
    expect(screen.getByText('全部服务器')).toBeInTheDocument()
    expect(screen.getByText('节点')).toBeInTheDocument()
  })

  it('服务器页签仅在运维抽屉展示，重新打开后回到导航', async () => {
    const user = userEvent.setup()
    const view = (pathname: string, openRequest: number) => (
      <I18nextProvider i18n={testI18n}>
        <MobileConsoleNav
          workspaces={workspaces}
          pathname={pathname}
          renderLink={renderLink}
          openRequest={openRequest}
          renderResourcePanel={(close) => <button onClick={close}>打开测试服</button>}
        />
      </I18nextProvider>
    )
    const { rerender } = render(view('/instances', 1))
    await user.click(await screen.findByRole('tab', { name: '服务器' }))
    expect(screen.queryByRole('link', { name: '全部服务器' })).toBeNull()
    await user.click(screen.getByRole('button', { name: '打开测试服' }))
    expect(screen.getByRole('dialog')).toHaveAttribute('data-state', 'closed')
    rerender(view('/instances', 2))
    await waitFor(() => expect(screen.getByRole('dialog')).toHaveAttribute('data-state', 'open'))
    expect(screen.getByRole('tab', { name: '导航' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('link', { name: '全部服务器' })).toBeVisible()
    rerender(view('/settings', 2))
    expect(screen.queryByRole('tab', { name: '服务器' })).toBeNull()
    expect(screen.getByRole('link', { name: '平台设置' })).toBeVisible()
  })

  it('路由切换晚于打开请求时，已打开的面板随当前工作区切换且不会重新弹出', async () => {
    const view = (pathname: string) => (
      <I18nextProvider i18n={testI18n}>
        <MobileConsoleNav workspaces={workspaces} pathname={pathname} renderLink={renderLink} openRequest={1} />
      </I18nextProvider>
    )
    const { rerender } = render(view('/monitor'))
    const panel = await screen.findByRole('dialog')
    expect(within(panel).getByRole('link', { name: '监控' })).toBeInTheDocument()
    rerender(view('/instances'))
    expect(panel).toHaveAccessibleName('总览')
    expect(within(panel).getByRole('link', { name: '全部服务器' })).toBeInTheDocument()
    expect(within(panel).queryByRole('link', { name: '监控' })).toBeNull()
    await userEvent.setup().click(within(panel).getByRole('button', { name: '收起移动导航' }))
    rerender(view('/settings'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it.each([
    ['link', '全部服务器'],
    ['button', '收起移动导航'],
    ['button', '关闭移动导航'],
  ] as const)('点击 %s「%s」先收起面板，退场完成后卸载', (role, name) => {
    vi.useFakeTimers()
    try {
      renderNav({ openRequest: 1 })
      act(() => { vi.advanceTimersByTime(0) })
      const panel = screen.getByRole('dialog', { name: '总览' })
      expect(panel).toHaveAttribute('data-state', 'open')
      const trigger = screen.getByRole(role, { name })
      if (role === 'link') trigger.addEventListener('click', (event) => event.preventDefault(), { once: true })
      fireEvent.click(trigger)
      expect(panel).toBeInTheDocument()
      expect(panel).toHaveAttribute('data-state', 'closed')
      act(() => { vi.runOnlyPendingTimers() })
      expect(screen.queryByRole('dialog')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('面板内分节渲染小标题与子链接。', async () => {
    renderNav({ pathname: '/settings', openRequest: 1 })
    await screen.findByRole('dialog', { name: '系统' })
    expect(screen.getByText('账户与审计')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /平台设置/ })).toHaveAttribute('href', '/settings')
  })

  it('分组自身是链接时（无 children）仍渲染为可点链接。', async () => {
    renderNav({ pathname: '/monitor', openRequest: 1 })
    await screen.findByRole('dialog', { name: '服务器运维' })
    expect(screen.getByRole('link', { name: /监控/ })).toHaveAttribute('href', '/monitor')
  })

  it('工作区激活高亮按 pathname 命中任一子路由判定。', () => {
    renderNav({ pathname: '/nodes' })
    // 工作区含 /nodes 子路由 → 激活底色；系统工作区只有 /settings，不激活。
    // 用「激活分支专属的 bg-accent text-primary」判定，避开 hover:bg-accent/50 的子串误匹配。
    expect(screen.getByRole('button', { name: /总览/ }).className).toContain('bg-accent text-primary')
    expect(screen.getByRole('button', { name: /系统/ }).className).not.toContain('bg-accent text-primary')
  })

  it('当前工作区保持激活样式。', () => {
    renderNav({ pathname: '/settings' })
    expect(screen.getByRole('button', { name: /系统/ }).className).toContain('bg-accent text-primary')
  })

  it('退场时重新打开，先前的卸载任务不会移除新面板', () => {
    vi.useFakeTimers()
    const view = (openRequest: number) => (
      <I18nextProvider i18n={testI18n}>
        <MobileConsoleNav workspaces={workspaces} pathname="/" renderLink={renderLink} openRequest={openRequest} />
      </I18nextProvider>
    )
    try {
      const { rerender } = render(view(1))
      act(() => { vi.advanceTimersByTime(0) })
      fireEvent.click(screen.getByRole('button', { name: '收起移动导航' }))
      expect(screen.getByRole('dialog')).toHaveAttribute('data-state', 'closed')
      rerender(view(2))
      act(() => { vi.advanceTimersByTime(0) })
      act(() => { vi.runOnlyPendingTimers() })
      expect(screen.getByRole('dialog', { name: '总览' })).toHaveAttribute('data-state', 'open')
    } finally {
      vi.useRealTimers()
    }
  })

  it('工作区超过 5 个时只取前 5 个格子。', () => {
    const many: WorkspaceDef[] = Array.from({ length: 7 }, (_, i) => ({
      key: `w${i}`,
      labelKey: 'nav.overview',
      icon: LayoutDashboard,
      groups: [{ key: `g${i}`, labelKey: 'nav.overview', icon: LayoutDashboard, to: `/p${i}` }],
    }))
    const { container } = renderNav({ workspaces: many })
    expect(container.querySelectorAll('nav > div > button').length).toBe(5)
  })
})
