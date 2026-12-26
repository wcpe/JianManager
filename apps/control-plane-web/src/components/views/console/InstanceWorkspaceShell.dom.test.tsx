import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import { InstancePanelFrame } from './InstancePanelFrame'
import { InstanceWorkspaceTabs } from './InstanceWorkspaceTabs'
import type { TabKey } from '@/lib/instances/instance-console-tabs'

const visibleTabs: TabKey[] = ['overview', 'terminal', 'resource', 'monitor', 'players']

describe('实例工作区壳层', () => {
  it('统一轻量 panel frame 提供标题栏、内容区和测试钩子。', () => {
    renderWithProviders(
      <InstancePanelFrame title="测试面板" testId="workspace-panel">
        <p>面板内容</p>
      </InstancePanelFrame>,
    )

    const panel = screen.getByTestId('workspace-panel')
    expect(panel).toHaveAttribute('data-slot', 'instance-panel-frame')
    expect(screen.getByRole('heading', { name: '测试面板' })).toBeInTheDocument()
    expect(screen.getByText('面板内容')).toBeInTheDocument()
  })

  it('页签栏按分组渲染 ARIA tabs，并保留键盘激活契约。', () => {
    const onActiveTabChange = vi.fn()
    renderWithProviders(
      <InstanceWorkspaceTabs
        visibleTabs={visibleTabs}
        activeTab="overview"
        onActiveTabChange={onActiveTabChange}
      />,
    )

    const tablist = screen.getByRole('tablist', { name: '实例页签' })
    expect(tablist).toHaveAttribute('data-slot', 'instance-workspace-tabs')
    expect(screen.getByTestId('instance-tab-group-run')).toBeInTheDocument()
    expect(screen.getByTestId('instance-tab-group-config')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-controls', 'instance-tabpanel-overview')
    expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true')
  })
})
