import { describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import InstanceResourceCard from './InstanceResourceCard'

vi.mock('@/components/file-browser/UnifiedExplorerShell', () => ({
  default: ({
    capability,
    instanceId,
    leading,
  }: {
    capability: { id: string; mode: string }
    instanceId: number
    leading?: ReactNode
  }) => (
    <div
      data-testid="unified-explorer-shell"
      data-cap={capability.id}
      data-mode={capability.mode}
      data-instance-id={instanceId}
    >
      Windows 文件资源管理器
      {leading}
    </div>
  ),
}))

describe('InstanceResourceCard 文件资源管理器入口', () => {
  it('直接渲染 instance-files 资源管理器，不再显示管理/文件/浏览分段导航', () => {
    renderWithProviders(<InstanceResourceCard instanceId={42} />)

    expect(screen.getByTestId('unified-explorer-shell')).toHaveAttribute('data-instance-id', '42')
    expect(screen.getByTestId('unified-explorer-shell')).toHaveAttribute('data-cap', 'instance-files')
    expect(screen.getByTestId('unified-explorer-shell')).toHaveAttribute('data-mode', 'instance-files')
    expect(screen.getByTestId('unified-explorer-shell')).toHaveTextContent('Windows 文件资源管理器')
    expect(screen.queryByRole('group', { name: '资源视图' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '管理' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '文件' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '浏览' })).not.toBeInTheDocument()
  })
})
