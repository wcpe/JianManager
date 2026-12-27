import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, within } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import type { MonitorSectionKey } from '@/lib/instances/instance-monitor-sections'
import MonitorWorkspaceView from './MonitorWorkspaceView'

const ALL_SECTIONS: MonitorSectionKey[] = ['metrics', 'server', 'diagnostics']

function renderWorkspace(overrides: Partial<{
  sections: MonitorSectionKey[]
  activeSection: MonitorSectionKey
  onSectionChange: (section: MonitorSectionKey) => void
}> = {}) {
  const onSectionChange = overrides.onSectionChange ?? vi.fn()
  const renderSection = vi.fn((section: MonitorSectionKey) => (
    <div data-testid={`monitor-content-${section}`}>{section}-content</div>
  ))
  renderWithProviders(
    <MonitorWorkspaceView
      sections={overrides.sections ?? ALL_SECTIONS}
      activeSection={overrides.activeSection ?? 'metrics'}
      onSectionChange={onSectionChange}
      renderSection={renderSection}
    />,
  )
  return { onSectionChange, renderSection }
}

describe('MonitorWorkspaceView', () => {
  it('渲染标准 Tab 栏：无锚点 href、aria 选中与面板语义完整，且只渲染激活面板', () => {
    const { renderSection } = renderWorkspace({ activeSection: 'metrics' })

    expect(screen.getByTestId('monitor-workspace')).toBeInTheDocument()
    const tablist = screen.getByRole('tablist', { name: '监控视图' })
    const tabs = within(tablist).getAllByRole('tab')
    expect(tabs.map((tab) => tab.getAttribute('data-testid'))).toEqual([
      'monitor-subtab-metrics',
      'monitor-subtab-server',
      'monitor-subtab-diagnostics',
    ])
    expect(tabs.map((tab) => tab.textContent)).toEqual(['指标趋势', '服务端状态', '探针诊断'])
    expect(screen.queryAllByRole('link')).toHaveLength(0)

    const metricsTab = screen.getByTestId('monitor-subtab-metrics')
    const serverTab = screen.getByTestId('monitor-subtab-server')
    const diagnosticsTab = screen.getByTestId('monitor-subtab-diagnostics')
    for (const tab of [metricsTab, serverTab, diagnosticsTab]) {
      expect(tab).not.toHaveAttribute('href')
      expect(tab).toHaveAttribute('role', 'tab')
    }
    expect(metricsTab).toHaveAttribute('id', 'monitor-tab-metrics')
    expect(metricsTab).toHaveAttribute('aria-selected', 'true')
    expect(metricsTab).toHaveAttribute('aria-controls', 'monitor-tabpanel-metrics')
    expect(metricsTab).toHaveAttribute('data-active', 'true')
    expect(metricsTab).toHaveClass('bg-primary/10')
    expect(serverTab).toHaveAttribute('aria-selected', 'false')
    expect(serverTab).not.toHaveAttribute('data-active')
    expect(serverTab).not.toHaveClass('bg-primary/10')
    expect(diagnosticsTab).toHaveAttribute('aria-selected', 'false')

    const panel = screen.getByRole('tabpanel')
    expect(panel).toHaveAttribute('id', 'monitor-tabpanel-metrics')
    expect(panel).toHaveAttribute('aria-labelledby', 'monitor-tab-metrics')
    expect(panel).toHaveAttribute('data-testid', 'monitor-section-metrics')
    expect(screen.getByTestId('monitor-content-metrics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-content-server')).not.toBeInTheDocument()
    expect(screen.queryByTestId('monitor-content-diagnostics')).not.toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-server')).not.toBeInTheDocument()
    expect(renderSection).toHaveBeenCalledTimes(1)
    expect(renderSection).toHaveBeenCalledWith('metrics')
  })

  it('点击 Tab 仅上报切换回调，受控面板保持由 activeSection 决定', () => {
    const { onSectionChange } = renderWorkspace({ activeSection: 'metrics' })

    fireEvent.click(screen.getByTestId('monitor-subtab-server'))
    expect(onSectionChange).toHaveBeenCalledTimes(1)
    expect(onSectionChange).toHaveBeenCalledWith('server')
    expect(screen.getByTestId('monitor-section-metrics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-server')).not.toBeInTheDocument()
  })

  it('activeSection 指向服务端状态时只渲染该分区内容', () => {
    const { renderSection } = renderWorkspace({ activeSection: 'server' })

    expect(screen.getByTestId('monitor-subtab-metrics')).toHaveAttribute('aria-selected', 'false')
    expect(screen.getByTestId('monitor-subtab-server')).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByTestId('monitor-subtab-server')).toHaveAttribute('data-active', 'true')
    const panel = screen.getByRole('tabpanel')
    expect(panel).toHaveAttribute('id', 'monitor-tabpanel-server')
    expect(panel).toHaveAttribute('aria-labelledby', 'monitor-tab-server')
    expect(panel).toHaveAttribute('data-testid', 'monitor-section-server')
    expect(screen.getByTestId('monitor-content-server')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-content-metrics')).not.toBeInTheDocument()
    expect(screen.queryByTestId('monitor-content-diagnostics')).not.toBeInTheDocument()
    expect(renderSection).toHaveBeenCalledTimes(1)
    expect(renderSection).toHaveBeenCalledWith('server')
  })

  it('仅渲染传入 sections 中的 Tab 与面板，隐藏其余分区', () => {
    const { renderSection } = renderWorkspace({ sections: ['metrics', 'diagnostics'], activeSection: 'diagnostics' })

    expect(screen.getByTestId('monitor-subtab-metrics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-subtab-server')).not.toBeInTheDocument()
    expect(screen.getByTestId('monitor-subtab-diagnostics')).toBeInTheDocument()
    expect(screen.getByTestId('monitor-section-diagnostics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-metrics')).not.toBeInTheDocument()
    expect(screen.getByTestId('monitor-content-diagnostics')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-content-metrics')).not.toBeInTheDocument()
    expect(renderSection).toHaveBeenCalledTimes(1)
    expect(renderSection).toHaveBeenCalledWith('diagnostics')
  })

  it('proxy/generic 工作区展示 process/health 语义分区，不混入 metrics/server', () => {
    const { renderSection } = renderWorkspace({ sections: ['process', 'health'], activeSection: 'process' })

    const tablist = screen.getByRole('tablist', { name: '监控视图' })
    expect(within(tablist).getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['进程', '健康检查'])
    expect(screen.getByTestId('monitor-section-process')).toBeInTheDocument()
    expect(screen.getByTestId('monitor-content-process')).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-subtab-metrics')).not.toBeInTheDocument()
    expect(screen.queryByTestId('monitor-subtab-server')).not.toBeInTheDocument()
    expect(screen.queryByTestId('monitor-subtab-diagnostics')).not.toBeInTheDocument()
    expect(renderSection).toHaveBeenCalledWith('process')
  })

  it('sections 为空时保留工作区根节点，不渲染 Tab 栏与面板', () => {
    const { renderSection } = renderWorkspace({ sections: [], activeSection: 'metrics' })

    expect(screen.getByTestId('monitor-workspace')).toBeInTheDocument()
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument()
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
    expect(screen.queryByRole('tabpanel')).not.toBeInTheDocument()
    expect(screen.queryByTestId('monitor-section-metrics')).not.toBeInTheDocument()
    expect(renderSection).not.toHaveBeenCalled()
  })

  it('左右方向键在可见 Tab 间切换并移动焦点', () => {
    const { onSectionChange } = renderWorkspace({ activeSection: 'metrics' })
    const metricsTab = screen.getByTestId('monitor-subtab-metrics')

    fireEvent.keyDown(metricsTab, { key: 'ArrowRight' })
    expect(onSectionChange).toHaveBeenLastCalledWith('server')
    expect(screen.getByTestId('monitor-subtab-server')).toHaveFocus()

    fireEvent.keyDown(metricsTab, { key: 'ArrowLeft' })
    expect(onSectionChange).toHaveBeenLastCalledWith('diagnostics')
    expect(screen.getByTestId('monitor-subtab-diagnostics')).toHaveFocus()

    onSectionChange.mockClear()
    fireEvent.keyDown(metricsTab, { key: 'Enter' })
    expect(onSectionChange).not.toHaveBeenCalled()
  })
})
