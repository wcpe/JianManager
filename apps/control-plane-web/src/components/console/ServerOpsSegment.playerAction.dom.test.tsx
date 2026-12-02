import { beforeEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import ServerOpsSegment from './ServerOpsSegment'

const mocks = vi.hoisted(() => ({
  dispatchBusiness: vi.fn(),
  previewBusinessBatch: vi.fn(),
  executeBusinessBatch: vi.fn(),
}))

vi.mock('@/api/business', () => ({
  dispatchBusiness: mocks.dispatchBusiness,
}))

vi.mock('@/api/businessBatch', () => ({
  previewBusinessBatch: mocks.previewBusinessBatch,
  executeBusinessBatch: mocks.executeBusinessBatch,
}))

function output(data: unknown) {
  return { available: true, output: data }
}

const status = {
  server: {
    version: 'Paper 1.21.1',
    bukkitVersion: '1.21.1-R0.1',
    motd: 'test',
    onlinePlayers: 1,
    maxPlayers: 20,
    onlineMode: true,
    whitelistEnabled: false,
    viewDistance: 10,
    uptimeMs: 1000,
  },
  tick: { tps1: 20, tps5: 20, tps15: 20, mspt: 5, available: true },
  jvm: { heapUsedMb: 512, heapMaxMb: 1024, threads: 40, pid: 1, javaVersion: '21' },
  worlds: [],
  plugins: { total: 1 },
}

describe('ServerOpsSegment 玩家治理确认路径', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.dispatchBusiness.mockImplementation((_id: number, _domain: string, action: string) => {
      if (action === 'status') return Promise.resolve(output(status))
      if (action === 'players') {
        return Promise.resolve(output({
          total: 1,
          max: 20,
          players: [{ name: 'Steve', world: 'world', gamemode: 'survival', op: false, health: 20, ping: 20, level: 1 }],
        }))
      }
      if (action === 'whitelist') return Promise.resolve(output({ enabled: false, players: [] }))
      if (action === 'settings.runtime') return Promise.resolve(output({ server: [], worlds: [] }))
      if (action === 'config.catalog') return Promise.resolve(output({ files: [] }))
      return Promise.resolve(output({}))
    })
    mocks.previewBusinessBatch.mockResolvedValue({
      resolved: { instanceCount: 1, online: 1, offline: 0, instanceIds: [1] },
      risk: { level: 'critical', requiresConfirmation: true, requiresReason: true, reasons: [] },
      confirmToken: 'ticket',
    })
    mocks.executeBusinessBatch.mockResolvedValue({
      requestId: 'req',
      total: 1,
      succeeded: 1,
      failed: 0,
      offline: 0,
      results: [{ instanceId: 1, status: 'success', durationMs: 1 }],
    })
  })

  it('踢出先输入原因确认，再经预览票据走批量确认通道执行', async () => {
    const user = userEvent.setup()
    renderWithProviders(<ServerOpsSegment instanceId={1} />)

    await user.click(await screen.findByRole('button', { name: '踢出' }))
    expect(await screen.findByText('确认玩家治理操作')).toBeInTheDocument()
    const confirm = screen.getByRole('button', { name: '确认执行' })
    expect(confirm).toBeDisabled()
    await user.type(screen.getByRole('textbox', { name: '操作原因（必填）' }), '玩家违规，已核对')
    await user.click(confirm)

    await waitFor(() => expect(mocks.previewBusinessBatch).toHaveBeenCalledWith({
      target: { instanceIds: [1], includeDescendants: false },
      domain: 'serverops',
      action: 'player.action',
    }))
    expect(mocks.executeBusinessBatch).toHaveBeenCalledWith(expect.objectContaining({
      target: { instanceIds: [1], includeDescendants: false },
      domain: 'serverops',
      action: 'player.action',
      payload: { action: 'kick', player: 'Steve' },
      confirmToken: 'ticket',
      reason: '玩家违规，已核对',
    }))
    expect(mocks.executeBusinessBatch.mock.calls[0][0].requestId).toMatch(/^[0-9a-f-]{36}$/)
  })
})
