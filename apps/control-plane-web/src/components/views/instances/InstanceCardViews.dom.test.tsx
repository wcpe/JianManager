import { expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import { BackendsInline } from './InstanceCardViews'

it('代理展开的后端摘要沿用卡片生命周期，损毁为故障、启停中为过渡态', () => {
  const registrations = ['DAMAGED', 'STARTING', 'STOPPING', 'STOPPED'].map((status, index) => {
    const id = index + 1
    return {
      id, proxyId: 9, backendId: id, alias: '', priority: index, forcedHost: '', restricted: false, enabled: true,
      backend: { id, name: `zone-${id}`, role: 'backend', nodeId: 1, serverPort: 25565 + id, status },
    }
  })
  renderWithProviders(<BackendsInline registrations={registrations} onOpenInstance={vi.fn()} />)
  expect(screen.getByText('损毁')).toHaveClass('text-danger-ink')
  expect(screen.getByText('启动中')).toHaveClass('text-warning-ink')
  expect(screen.getByText('停止中')).toHaveClass('text-warning-ink')
  expect(screen.getByText('停止')).toHaveClass('text-muted-foreground')
})
