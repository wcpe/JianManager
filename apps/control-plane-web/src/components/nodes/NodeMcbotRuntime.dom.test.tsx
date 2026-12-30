import { beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import api from '@/api/client'
import type { NodeInfo } from '@/lib/nodes/node-types'
import { usePermissionsStore } from '@/stores/permissions'
import NodeMcbotRuntime from './NodeMcbotRuntime'

vi.mock('@/api/client', () => ({ default: { get: vi.fn(), post: vi.fn() } }))

const status = {
  currentVersion: 'v1.0.0', latestVersion: 'v1.1.0', updateAvailable: true,
  sha256: 'ab12'.repeat(16), platform: 'linux/amd64', busy: false, updated: false,
}
const node = { id: 7, name: 'node-a', status: 1 } as NodeInfo

describe('mcbot 运行时更新', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    usePermissionsStore.setState({ loaded: true, nodes: new Set(['node.manage']) })
  })

  it('检查后须显式确认，原样提交版本和摘要，替换成功后显示新版本', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockResolvedValueOnce({ data: status })
    vi.mocked(api.post).mockResolvedValueOnce({ data: { ...status, currentVersion: status.latestVersion, updated: true, updateAvailable: false } })
    renderWithProviders(<NodeMcbotRuntime node={node} />)
    expect(api.get).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: '检查更新' }))
    expect(await screen.findByText(status.currentVersion)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '更新 mcbot' }))
    expect(api.post).not.toHaveBeenCalled()
    await user.click(await screen.findByRole('button', { name: '确认更新' }))
    await waitFor(() => expect(api.post).toHaveBeenCalledWith('/nodes/7/mcbot', { version: status.latestVersion, sha256: status.sha256 }, expect.anything()))
    expect(await screen.findByText(/所有 Bot 分片均已就绪/)).toBeVisible()
    expect(screen.queryByText(status.currentVersion)).not.toBeInTheDocument()
  })

  it('繁忙时阻止切换并提供重新检查入口', async () => {
    const user = userEvent.setup()
    vi.mocked(api.get).mockResolvedValueOnce({ data: { ...status, busy: true } })
    renderWithProviders(<NodeMcbotRuntime node={node} />)
    await user.click(screen.getByRole('button', { name: '检查更新' }))
    expect(await screen.findByRole('button', { name: '更新 mcbot' })).toBeDisabled()
    expect(api.post).not.toHaveBeenCalled()
  })

  it('只读用户不发起检查', () => {
    usePermissionsStore.setState({ nodes: new Set(['node.read']) })
    renderWithProviders(<NodeMcbotRuntime node={node} />)
    expect(screen.getByRole('button', { name: '检查更新' })).toBeDisabled()
    expect(api.get).not.toHaveBeenCalled()
  })
})
