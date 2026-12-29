import { beforeEach, describe, expect, it, vi } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import ServerOpsSegment from './ServerOpsSegment'

const mocks = vi.hoisted(() => ({
  dispatchBusiness: vi.fn(),
  fetchBusinessManifest: vi.fn(),
  previewBusinessBatch: vi.fn(),
  executeBusinessBatch: vi.fn(),
}))

vi.mock('@/api/business', () => ({
  dispatchBusiness: mocks.dispatchBusiness,
  fetchBusinessManifest: mocks.fetchBusinessManifest,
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

function manifest(...names: string[]) {
  return output({ domains: { serverops: { specDeclared: true, actions: names.map((action) => ({ action })) } } })
}

function dispatched() {
  return mocks.dispatchBusiness.mock.calls.map((call) => call[2])
}

describe('ServerOpsSegment 运维能力与玩家治理', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.fetchBusinessManifest.mockResolvedValue(manifest(
      'status', 'players', 'player.action', 'whitelist', 'settings.runtime', 'config.catalog',
    ))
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
      if (action === 'config.catalog') {
        return Promise.resolve(output({ files: [{ file: 'paper', label: 'Paper', exists: true }] }))
      }
      if (action === 'config.read') {
        return Promise.resolve(output({ relative: 'paper.yml', total: 1, entries: [{ path: 'flag', value: 'true' }] }))
      }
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

  it('运维快照缺测时不标红 TPS，不给 MSPT 占位文案加单位', async () => {
    mocks.fetchBusinessManifest.mockResolvedValueOnce(manifest('status'))
    mocks.dispatchBusiness.mockResolvedValueOnce(output({
      ...status,
      tick: { ...status.tick, tps1: -1, mspt: -1, available: false },
    }))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    const tps = (await screen.findByText('TPS (1m)')).nextElementSibling
    expect(tps).toHaveTextContent('不可用')
    expect(tps).not.toHaveClass('text-destructive')
    expect(screen.getByText('MSPT').nextElementSibling?.textContent).toBe('不可用')
  })

  it('等待清单后只请求 Folia 支持的配置，读权限不显示写入操作', async () => {
    const user = userEvent.setup()
    let resolve!: (result: ReturnType<typeof manifest>) => void
    mocks.fetchBusinessManifest.mockReturnValueOnce(new Promise((done) => { resolve = done }))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(mocks.fetchBusinessManifest).toHaveBeenCalledWith(1)
    expect(mocks.dispatchBusiness).not.toHaveBeenCalled()
    resolve(manifest('config.catalog', 'config.read'))
    await user.click(await screen.findByText('配置文件（重启生效）'))
    await user.click(await screen.findByRole('button', { name: 'Paper' }))
    expect(await screen.findByLabelText('flag 的值')).toHaveAttribute('readonly')
    expect(screen.queryByRole('button', { name: /保存|删除/ })).not.toBeInTheDocument()
    expect(screen.queryByText('当前没有玩家在线')).not.toBeInTheDocument()
    expect(screen.queryByText('名单为空')).not.toBeInTheDocument()
    expect(dispatched()).toEqual(['config.catalog', 'config.read'])
  })

  it('仅声明配置写入时仍可保存，不能删除', async () => {
    const user = userEvent.setup()
    mocks.fetchBusinessManifest.mockResolvedValueOnce(manifest('config.catalog', 'config.read', 'config.set'))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    await user.click(await screen.findByText('配置文件（重启生效）'))
    await user.click(await screen.findByRole('button', { name: 'Paper' }))
    const input = await screen.findByLabelText('flag 的值')
    await user.clear(input)
    await user.type(input, 'false')
    expect(screen.queryByRole('button', { name: '删除' })).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(mocks.dispatchBusiness).toHaveBeenCalledWith(
      1, 'serverops', 'config.set', JSON.stringify({ file: 'paper', key: 'flag', value: 'false' }),
      expect.objectContaining({ write: true, operationId: expect.any(String), reason: expect.any(String) }),
    ))
  })

  it('不依赖概览就能显示玩家，未声明写动作时不允许治理', async () => {
    mocks.fetchBusinessManifest.mockResolvedValueOnce(manifest('players'))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(await screen.findByText('Steve')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '踢出' })).not.toBeInTheDocument()
    expect(dispatched()).toEqual(['players'])
  })

  it('未解析档案不会显示为白名单空列表', async () => {
    mocks.fetchBusinessManifest.mockResolvedValueOnce(manifest('whitelist'))
    mocks.dispatchBusiness.mockResolvedValueOnce(output({ enabled: true, players: [], unresolvedCount: 1 }))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(await screen.findByText(/1 个白名单档案无法解析姓名/)).toBeVisible()
    expect(screen.queryByText('名单为空')).toBeNull()
  })

  it('概览读取失败不阻止独立的白名单查询', async () => {
    mocks.fetchBusinessManifest.mockResolvedValueOnce(manifest('status', 'whitelist'))
    mocks.dispatchBusiness.mockResolvedValueOnce({ available: false, error: '概览暂缺' })
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(await screen.findByText('概览暂缺')).toBeInTheDocument()
    expect(await screen.findByText('名单为空')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '开启' })).not.toBeInTheDocument()
    expect(dispatched()).toEqual(['status', 'whitelist'])
  })

  it('清单暂不可用时不下发，重试得到显式空列表也不下发', async () => {
    const user = userEvent.setup()
    mocks.fetchBusinessManifest
      .mockResolvedValueOnce({ available: false, error: '探针离线' })
      .mockResolvedValueOnce(manifest())
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(await screen.findByText('探针离线')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '重试' }))
    expect(await screen.findByText(/当前探针不提供/)).toBeInTheDocument()
    expect(mocks.dispatchBusiness).not.toHaveBeenCalled()
  })

  it('清单整体可用但运维域取值失败时暂停派发，重试成功后恢复声明的能力', async () => {
    const user = userEvent.setup()
    mocks.fetchBusinessManifest
      .mockResolvedValueOnce(output({ domains: { serverops: { error: '运维域暂时不可用' } } }))
      .mockResolvedValueOnce(manifest('players'))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(await screen.findByText('运维域暂时不可用')).toBeInTheDocument()
    expect(mocks.dispatchBusiness).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: '重试' }))
    expect(await screen.findByText('Steve')).toBeInTheDocument()
    expect(dispatched()).toEqual(['players'])
  })

  it.each([
    { specDeclared: false, actions: [] },
    { specDeclared: true },
    { specDeclared: true, actions: [{ action: '' }] },
  ])('旧版或不完整清单保留原有查询 %j', async (serverops) => {
    mocks.fetchBusinessManifest.mockResolvedValueOnce(output({ domains: { serverops } }))
    renderWithProviders(<ServerOpsSegment instanceId={1} />)
    expect(await screen.findByText('Steve')).toBeInTheDocument()
    expect(dispatched()).toEqual(expect.arrayContaining(['status', 'players', 'whitelist', 'settings.runtime', 'config.catalog']))
  })

  it('清单暂时失效时暂停读写，恢复后仍保留已选文件和未保存草稿', async () => {
    vi.useFakeTimers()
    try {
      const config = manifest('config.catalog', 'config.read', 'config.set')
      mocks.fetchBusinessManifest
        .mockResolvedValueOnce(config)
        .mockResolvedValueOnce({ available: false, error: '暂时失联' })
        .mockResolvedValue(config)
      renderWithProviders(<ServerOpsSegment instanceId={1} />)
      const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
      await tick(10)
      await tick(10)
      fireEvent.click(screen.getByText('配置文件（重启生效）'))
      fireEvent.click(screen.getByText('Paper'))
      await tick(10)
      const field = screen.getByLabelText('flag 的值')
      fireEvent.change(field, { target: { value: 'draft' } })
      mocks.dispatchBusiness.mockClear()
      await tick(30_000)
      expect(screen.getByText('暂时失联')).toBeInTheDocument()
      expect(field).toBeDisabled()
      expect(mocks.dispatchBusiness).not.toHaveBeenCalled()
      fireEvent.click(screen.getByText('重试'))
      await tick(10)
      expect(screen.getByLabelText('flag 的值')).toHaveValue('draft')
      expect(screen.getByLabelText('flag 的值')).toBeEnabled()
    } finally {
      vi.useRealTimers()
    }
  })

  it.each([
    { label: '探针失联', next: { available: false, error: '暂时失联' }, keys: ['serverops-settings', 'serverops-config-catalog', 'serverops-config'] },
    { label: '仅撤回配置读取', next: manifest('settings.runtime', 'config.catalog'), keys: ['serverops-config'] },
  ])('$label 时取消已经排队的读取重试', async ({ next, keys }) => {
    vi.useFakeTimers()
    // 常规测试禁用了重试，此处显式模拟生产环境的一次延迟重试。
    const client = new QueryClient({ defaultOptions: { queries: { retry: 1, retryDelay: 1_000 } } })
    try {
      mocks.fetchBusinessManifest.mockResolvedValue(manifest('settings.runtime', 'config.catalog', 'config.read'))
      renderWithProviders(
        <QueryClientProvider client={client}>
          <ServerOpsSegment instanceId={1} />
        </QueryClientProvider>,
      )
      const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
      await tick(10)
      await tick(10)
      fireEvent.click(screen.getByText('配置文件（重启生效）'))
      fireEvent.click(screen.getByText('Paper'))
      await tick(10)
      expect(screen.getByLabelText('flag 的值')).toBeInTheDocument()
      mocks.dispatchBusiness.mockClear().mockRejectedValue(new Error('暂时不可用'))
      for (const key of keys) void client.refetchQueries({ queryKey: [key, 1] })
      await tick(100)
      expect(dispatched()).toHaveLength(keys.length)
      client.setQueryData(['business-manifest', 1], next)
      await tick(100)
      mocks.dispatchBusiness.mockClear()
      await tick(1_000)
      expect(mocks.dispatchBusiness).not.toHaveBeenCalled()
    } finally {
      client.clear()
      vi.useRealTimers()
    }
  })

  it('探针撤回能力后清除旧名单并停止后续轮询', async () => {
    vi.useFakeTimers()
    try {
      mocks.fetchBusinessManifest
        .mockResolvedValueOnce(manifest('status', 'players'))
        .mockResolvedValue(manifest('config.catalog'))
      renderWithProviders(<ServerOpsSegment instanceId={1} />)
      const tick = async (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
      await tick(10)
      await tick(10)
      expect(screen.getByText('Steve')).toBeInTheDocument()
      await tick(15_000)
      expect(dispatched().filter((a) => a === 'players')).toHaveLength(2)
      await tick(15_000)
      await tick(10)
      expect(screen.queryByText('Steve')).not.toBeInTheDocument()
      expect(dispatched()).toContain('config.catalog')
      mocks.dispatchBusiness.mockClear()
      await tick(16_000)
      expect(mocks.dispatchBusiness).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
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
