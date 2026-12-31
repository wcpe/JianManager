import { describe, it, expect, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import { usePermissionsStore } from '@/stores/permissions'
import Workspace from './Workspace'

vi.mock('@/api/sidebarFreeLayout', () => ({
  useSidebarFreeLayout: () => ({ data: { version: 1, root: [] } }),
  useSaveSidebarFreeLayout: () => ({ mutateAsync: vi.fn(async (layout: unknown) => layout) }),
}))

vi.mock('@/pages/StatisticsPage', () => ({
  default: () => <h1>统计</h1>,
}))

vi.mock('@/pages/InstanceDetailPage', () => ({
  default: () => <h1>服务器控制台 / survival-1</h1>,
}))

vi.mock('@/pages/LogsPage', () => ({
  default: () => <h1>日志中心</h1>,
}))

vi.mock('@/pages/AboutPage', () => ({ default: () => <h1>关于</h1> }))
vi.mock('@/pages/LicensesPage', () => ({ default: () => <h1>开源许可</h1> }))
vi.mock('@/pages/OverviewPage', () => ({ default: () => <h1>首页</h1> }))

describe('关于与开源许可路由', () => {
  it('没有平台权限的登录用户也可直接进入关于', async () => {
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, nodes: new Set() })
    renderWithProviders(<Workspace />, { route: '/about' })
    expect(await screen.findByRole('heading', { name: '关于' })).toBeInTheDocument()
  })

  it('单独授予许可读取节点不会绕过原平台管理员守卫', async () => {
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, nodes: new Set(['license.read']) })
    renderWithProviders(<Workspace />, { route: '/licenses' })
    expect(await screen.findByRole('heading', { name: '首页' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/')
  })

  it('有效平台管理员仍可使用原许可详情链接', async () => {
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: true })
    renderWithProviders(<Workspace />, { route: '/licenses' })
    expect(await screen.findByRole('heading', { name: '开源许可' })).toBeInTheDocument()
  })
})

/** 
 * Workspace 路由（IA统计页）：观测·统计页 + 同义旧路径重定向兼容（不 404）。
 * 用 /statistics 系验证渲染与 /stats→/statistics 重定向。后统计页已是平台级聚合页，
 * 以稳定标题「统计」断言（非管理员态：节点/实例维度照常，分发区块降级，不依赖后端 seed）。
 */
describe('Workspace 观测路由与重定向', () => {
  it('/statistics 渲染统计页（平台聚合）', async () => {
    const { container } = renderWithProviders(<Workspace />, { route: '/statistics' })
    expect(await screen.findByRole('heading', { name: '统计' })).toBeInTheDocument()
    expect(container.querySelector('[data-slot="workspace-route-transition"]')).toBeInTheDocument()
  })

  it('/stats 重定向到 /statistics（旧链接不 404）', async () => {
    renderWithProviders(<Workspace />, { route: '/stats' })
    expect(await screen.findByRole('heading', { name: '统计' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/statistics')
  })

  it('实例深链直接渲染实例工作区，不依赖临时桥接状态', async () => {
    renderWithProviders(<Workspace />, { route: '/instances/1' })

    expect(await screen.findByText(/服务器控制台 \/ survival-1/)).toBeInTheDocument()
    expect(window.location.pathname).toBe('/instances/1')
  })

  it('实例详情使用自然高度整页滚动，固定视口只保留给列表等页面', async () => {
    const { container } = renderWithProviders(<Workspace />, { route: '/instances/1' })
    expect(await screen.findByText(/服务器控制台 \/ survival-1/)).toBeInTheDocument()
    const shell = container.querySelector('.jm-workspace-bg')
    const route = container.querySelector('[data-slot="workspace-route-transition"]')
    expect(shell?.className).toContain('overflow-auto')
    expect(shell?.className).not.toContain('overflow-hidden')
    expect(route?.className).toContain('min-h-full')
    expect(route?.className).not.toContain('flex-1')
  })

  it('实例终端使用固定视口骨架，滚动收口在终端输出区', async () => {
    const { container } = renderWithProviders(<Workspace />, { route: '/instances/1?tab=terminal' })
    expect(await screen.findByText(/服务器控制台 \/ survival-1/)).toBeInTheDocument()
    const shell = container.querySelector('.jm-workspace-bg')
    const route = container.querySelector('[data-slot="workspace-route-transition"]')
    expect(shell?.className).toContain('overflow-hidden')
    expect(route?.className).toContain('flex-1')
  })

  it('实例监控使用固定视口骨架，长监控内容不撑开外层页面', async () => {
    const { container } = renderWithProviders(<Workspace />, { route: '/instances/1?tab=monitor&section=server' })
    expect(await screen.findByText(/服务器控制台 \/ survival-1/)).toBeInTheDocument()
    const shell = container.querySelector('.jm-workspace-bg')
    const route = container.querySelector('[data-slot="workspace-route-transition"]')
    expect(shell?.className).toContain('overflow-hidden')
    expect(route?.className).toContain('flex-1')
  })

  it('/logs 走固定视口骨架，外层不滚动', async () => {
    const { container } = renderWithProviders(<Workspace />, { route: '/logs' })
    expect(await screen.findByRole('heading', { name: '日志中心' })).toBeInTheDocument()
    const shell = container.querySelector('.jm-workspace-bg')
    const route = container.querySelector('[data-slot="workspace-route-transition"]')
    expect(shell?.className).toContain('overflow-hidden')
    expect(route?.className).toContain('flex-1')
  })
})
