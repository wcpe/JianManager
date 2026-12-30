import { act, fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import type { BusinessResult } from '@/lib/console/business'
import BusinessSegment from './BusinessSegment'

const domains = { demo: { actions: [
  { action: 'about', readOnly: true },
  { action: 'publish', readOnly: false, args: ['message'] },
] } }

describe('业务清单与操作面板', () => {
  it('选中目标可返回原动作，读取中锁定目标，完成后显示对应结果', async () => {
    loginMockUser()
    let complete!: (data: BusinessResult) => void
    const response = new Promise<BusinessResult>((resolve) => { complete = resolve })
    renderWithProviders(
      <BusinessSegment available domains={domains} onDispatch={() => response} onRefreshManifest={vi.fn()} />,
    )
    const action = screen.getByRole('button', { name: /about/ })
    fireEvent.click(action)
    expect(action).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(screen.getByRole('button', { name: '下发' }))
    expect(screen.getByRole('button', { name: 'publish' })).toBeDisabled()
    await act(async () => complete({ instanceId: 1, available: true, action: 'about', domain: 'demo', output: { count: 2 } }))
    expect(screen.getByRole('status')).toHaveTextContent('"count": 2')
    fireEvent.click(screen.getByRole('button', { name: '返回能力清单' }))
    expect(action).toHaveFocus()
    fireEvent.click(screen.getByRole('button', { name: 'publish' }))
    expect(screen.queryByText(/"count": 2/)).not.toBeInTheDocument()
  })

  it('风险预览中禁用重复下发、改参和切换，取消后原表单可继续操作', async () => {
    loginMockUser()
    let complete!: (data: { level: string }) => void
    const response = new Promise<{ level: string }>((resolve) => { complete = resolve })
    const onPreview = vi.fn(() => response)
    const onDispatch = vi.fn()
    renderWithProviders(
      <BusinessSegment available domains={domains} onDispatch={onDispatch} onRefreshManifest={vi.fn()} onPreviewWrite={onPreview} />,
    )
    fireEvent.click(screen.getByRole('button', { name: 'publish' }))
    const dispatch = screen.getByRole('button', { name: '下发' })
    fireEvent.click(dispatch)
    expect(dispatch).toBeDisabled()
    expect(screen.getByLabelText('message')).toBeDisabled()
    expect(screen.getByRole('button', { name: /about/ })).toBeDisabled()
    fireEvent.click(dispatch)
    expect(onPreview).toHaveBeenCalledTimes(1)
    await act(async () => complete({ level: 'high' }))
    expect(screen.getByRole('dialog')).toHaveTextContent('demo.publish')
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    expect(dispatch).toBeEnabled()
    expect(onDispatch).not.toHaveBeenCalled()
  })
})
