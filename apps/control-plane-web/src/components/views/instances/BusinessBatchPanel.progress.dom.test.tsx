import { afterEach, beforeEach, describe, it, expect, vi } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderWithProviders } from '@/test/render'
import { useAuthStore } from '@/stores/auth'
import BusinessBatchPanel from './BusinessBatchPanel'
import InstanceBatchBar from './InstanceBatchBar'
import {
  BusinessBatchStreamError,
  type BusinessBatchExecuteResponse,
  type BusinessBatchPreviewResponse,
} from '@/api/businessBatch'

/** 一份低风险预览；服务端未要求确认票据或操作原因。 */
function makePreview(): BusinessBatchPreviewResponse {
  return {
    resolved: { instanceCount: 2, online: 2, offline: 0, instanceIds: [1, 2] },
    risk: { level: 'low', requiresConfirmation: false, requiresReason: false, reasons: [] },
  }
}

const done: BusinessBatchExecuteResponse = {
  requestId: 'req-1',
  total: 2,
  succeeded: 2,
  failed: 0,
  offline: 0,
  results: [
    { instanceId: 1, status: 'ok', durationMs: 5 },
    { instanceId: 2, status: 'ok', durationMs: 6 },
  ],
}

const noop = () => {}

/** 填好 domain 与 action，让「预览与评估」可用。 */
async function fillRequiredFields(user: ReturnType<typeof userEvent.setup>) {
  const inputs = screen.getAllByRole('textbox')
  // 前两个可编辑输入分别是 domain 与 action（payload 在后）
  await user.type(inputs[0], 'serverops')
  await user.type(inputs[1], 'player.kick')
}

describe('BusinessBatchPanel 进度显示', () => {
  beforeEach(() => {
    useAuthStore.setState({ isAuthenticated: true, claimsUserId: 1, username: 'operator' })
  })
  afterEach(() => {
    act(() => useAuthStore.setState({ isAuthenticated: false, claimsUserId: null, username: null }))
  })

  it('收到进度帧时显示计数与百分比', async () => {
    const user = userEvent.setup()

    const onPreview = vi.fn().mockResolvedValue(makePreview())
    let finish = () => {}
    const terminal = new Promise<BusinessBatchExecuteResponse>((resolve) => {
      finish = () => resolve(done)
    })
    const onExecute = vi.fn().mockImplementation(
      (input: { onProgress?: (p: { done: number; total: number }) => void }) => {
        input.onProgress?.({ done: 1, total: 2 })
        return terminal
      },
    )

    renderWithProviders(
      <BusinessBatchPanel
        instanceIds={[1, 2]}
        onPreview={onPreview}
        onExecute={onExecute}
        notify={noop}
      />,
    )

    await fillRequiredFields(user)
    await user.click(screen.getByRole('button', { name: '预览与评估' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: '确认执行' })).toBeEnabled(),
    )
    await user.click(screen.getByRole('button', { name: '确认执行' }))

    await waitFor(() => {
      expect(screen.getByText(/已处理 1 \/ 2/)).toBeInTheDocument()
    })
    expect(screen.getByText('50%')).toBeInTheDocument()
    // 断开 ≠ 取消：这条语义必须出现在进度旁
    expect(screen.getByText(/不会取消已下发的命令/)).toBeInTheDocument()
    await act(async () => finish())
  })

  it('同步执行先预览选中的目标和动作，不显示进度条', async () => {
    const user = userEvent.setup()

    const onPreview = vi.fn().mockResolvedValue(makePreview())
    const onExecute = vi.fn().mockResolvedValue(done)

    renderWithProviders(
      <BusinessBatchPanel
        instanceIds={[1, 2]}
        onPreview={onPreview}
        onExecute={onExecute}
        notify={noop}
      />,
    )

    await fillRequiredFields(user)
    await user.click(screen.getByRole('button', { name: '预览与评估' }))
    expect(onPreview).toHaveBeenCalledWith({
      target: { instanceIds: [1, 2], includeDescendants: false },
      domain: 'serverops',
      action: 'player.kick',
    })
    await waitFor(() =>
      expect(screen.getByRole('button', { name: '确认执行' })).toBeEnabled(),
    )
    await user.click(screen.getByRole('button', { name: '确认执行' }))

    await waitFor(() => expect(onExecute).toHaveBeenCalled())
    // 同步模式全程无进度帧，界面不应残留任何进度条
    expect(screen.queryByText(/已处理/)).not.toBeInTheDocument()
  })

  it('遵守服务端的原因要求，失效票据必须重新预览', async () => {
    const user = userEvent.setup()
    const onPreview = vi.fn().mockResolvedValue({
      ...makePreview(),
      risk: { level: 'critical', requiresConfirmation: true, requiresReason: true, reasons: [] },
      confirmToken: 'ticket',
    } satisfies BusinessBatchPreviewResponse)
    const onExecute = vi.fn().mockRejectedValue(new BusinessBatchStreamError('TOKEN_EXPIRED', '确认令牌已失效', 409))

    renderWithProviders(
      <BusinessBatchPanel instanceIds={[1, 2]} onPreview={onPreview} onExecute={onExecute} notify={noop} />,
    )

    await fillRequiredFields(user)
    await user.click(screen.getByRole('button', { name: '预览与评估' }))
    expect(await screen.findByText('高危')).toBeInTheDocument()
    const confirm = screen.getByRole('button', { name: '确认执行' })
    await user.click(confirm)
    expect(onExecute).not.toHaveBeenCalled()
    await user.type(screen.getByRole('textbox', { name: '操作原因（必填）' }), '已核对影响范围')
    await user.click(confirm)
    expect(onExecute).toHaveBeenCalledWith(expect.objectContaining({
      confirmToken: 'ticket',
      reason: '已核对影响范围',
    }))
    expect(await screen.findByText('确认已失效，请重新预览后再执行。')).toBeInTheDocument()
    expect(confirm).toBeDisabled()
  })

  it('未收到终态不自动重派，手动重试复用同一执行请求', async () => {
    const user = userEvent.setup()
    const onPreview = vi.fn().mockResolvedValue(makePreview())
    const onExecute = vi.fn().mockRejectedValueOnce(new Error('连接已断开')).mockResolvedValueOnce(done)
    renderWithProviders(
      <BusinessBatchPanel instanceIds={[1, 2]} onPreview={onPreview} onExecute={onExecute} notify={noop} />,
    )

    await fillRequiredFields(user)
    await user.type(screen.getByRole('textbox', { name: /^载荷（payload）/ }), '{{"example":1}')
    const preview = screen.getByRole('button', { name: '预览与评估' })
    await user.click(preview)
    await user.click(screen.getByRole('button', { name: '确认执行' }))
    const retry = await screen.findByRole('button', { name: '重试原请求' })
    expect(onExecute).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ payload: '{"example":1}' }))
    expect(preview).toBeDisabled()
    expect(screen.getByRole('textbox', { name: /^载荷（payload）/ })).toBeDisabled()
    await user.click(retry)
    expect(onExecute).toHaveBeenCalledTimes(2)
    expect(onExecute.mock.calls[1][0]).toEqual(onExecute.mock.calls[0][0])
    expect(screen.getByRole('button', { name: '确认执行' })).toBeDisabled()
  })

  it('结果未知后的票据拒绝不清除待核验状态，也不允许换新票据重派', async () => {
    const user = userEvent.setup()
    const onPreview = vi.fn().mockResolvedValue({
      ...makePreview(),
      risk: { level: 'high', requiresConfirmation: true, reasons: [] },
      confirmToken: 'ticket',
      expiresAt: new Date(Date.now() + 60_000).toISOString(),
    } satisfies BusinessBatchPreviewResponse)
    const onExecute = vi.fn()
      .mockRejectedValueOnce(new Error('连接已断开'))
      .mockRejectedValueOnce(new BusinessBatchStreamError('TOKEN_EXPIRED', '确认令牌已失效', 409))
    renderWithProviders(
      <BusinessBatchPanel instanceIds={[1, 2]} onPreview={onPreview} onExecute={onExecute} notify={noop} />,
    )

    await fillRequiredFields(user)
    const preview = screen.getByRole('button', { name: '预览与评估' })
    await user.click(preview)
    await user.click(screen.getByRole('button', { name: '确认执行' }))
    const retry = await screen.findByRole('button', { name: '重试原请求' })
    await user.click(retry)
    expect(await screen.findByText(/执行结果待核验/)).toBeInTheDocument()
    expect(retry).toBeDisabled()
    expect(preview).toBeDisabled()
    expect(onPreview).toHaveBeenCalledTimes(1)
    expect(onExecute).toHaveBeenCalledTimes(2)
  })

  it('执行中关闭并重开弹窗，断流后只用冻结的原请求重试', async () => {
    const user = userEvent.setup()
    let disconnect = () => {}
    const first = new Promise<BusinessBatchExecuteResponse>((_, reject) => {
      disconnect = () => reject(new Error('连接已断开'))
    })
    const onPreview = vi.fn().mockResolvedValue({
      ...makePreview(),
      risk: { level: 'critical', requiresConfirmation: true, requiresReason: true, reasons: [] },
      confirmToken: 'ticket',
      expiresAt: new Date(Date.now() + 60_000).toISOString(),
    } satisfies BusinessBatchPreviewResponse)
    const onExecute = vi.fn().mockReturnValueOnce(first).mockResolvedValueOnce(done)
    renderWithProviders(
      <InstanceBatchBar
        selected={[{ id: 1, name: 's1', status: 'RUNNING' }, { id: 2, name: 's2', status: 'RUNNING' }]}
        onClear={noop}
        onRetainFailed={noop}
        onRun={vi.fn()}
        notify={noop}
        businessBatchDialog={() => (
          <BusinessBatchPanel instanceIds={[1, 2]} onPreview={onPreview} onExecute={onExecute} notify={noop} />
        )}
      />,
    )

    const open = async () => {
      await user.click(screen.getByRole('button', { name: '更多批量操作' }))
      await user.click(screen.getByRole('menuitem', { name: '业务批量命令' }))
    }
    await open()
    await fillRequiredFields(user)
    await user.type(screen.getByRole('textbox', { name: /^载荷（payload）/ }), '{{"example":1}')
    await user.click(screen.getByRole('button', { name: '预览与评估' }))
    await user.type(screen.getByRole('textbox', { name: '操作原因（必填）' }), '已核对影响范围')
    await user.click(screen.getByRole('button', { name: '确认执行' }))
    expect(onExecute).toHaveBeenCalledTimes(1)
    const original = onExecute.mock.calls[0][0]

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await open()
    expect(await screen.findByText(new RegExp(original.requestId))).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '预览与评估' })).toBeDisabled()
    expect(screen.getByRole('textbox', { name: '操作原因（必填）' })).toHaveValue('已核对影响范围')
    expect(onExecute).toHaveBeenCalledTimes(1)

    await act(async () => disconnect())
    await user.click(await screen.findByRole('button', { name: '重试原请求' }))
    expect(onExecute).toHaveBeenCalledTimes(2)
    expect(onExecute.mock.calls[1][0]).toEqual({ ...original, onProgress: expect.any(Function) })
    expect(onPreview).toHaveBeenCalledTimes(1)
  })

  it('切换账号释放冻结请求，旧账号的迟到回执不恢复状态', async () => {
    const user = userEvent.setup()
    let finish = () => {}
    const first = new Promise<BusinessBatchExecuteResponse>((resolve) => {
      finish = () => resolve(done)
    })
    const onPreview = vi.fn().mockResolvedValue(makePreview())
    const onExecute = vi.fn().mockReturnValue(first)
    const panel = <BusinessBatchPanel instanceIds={[1, 2]} onPreview={onPreview} onExecute={onExecute} notify={noop} />
    const oldPanel = renderWithProviders(panel)
    await fillRequiredFields(user)
    await user.click(screen.getByRole('button', { name: '预览与评估' }))
    await user.click(screen.getByRole('button', { name: '确认执行' }))
    const requestId = onExecute.mock.calls[0][0].requestId
    oldPanel.unmount()

    useAuthStore.setState({ claimsUserId: 2, username: 'another-operator' })
    renderWithProviders(panel)
    await act(async () => finish())
    expect(screen.queryByText(new RegExp(requestId))).not.toBeInTheDocument()
    expect(screen.queryByText(/执行完成：/)).not.toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: /^载荷（payload）/ })).toBeEnabled()
    expect(onExecute).toHaveBeenCalledTimes(1)
  })
  it('timeout 或 skipped 不算全部成功，保留结果且不清空选择', async () => {
    const user = userEvent.setup()
    const partial: BusinessBatchExecuteResponse = {
      ...done,
      succeeded: 1,
      timeout: 1,
      results: [
        { instanceId: 1, status: 'success', durationMs: 5 },
        { instanceId: 2, status: 'timeout', error: '等待回执超时', durationMs: 30000 },
      ],
    }
    const onPreview = vi.fn().mockResolvedValue(makePreview())
    const onExecute = vi.fn().mockResolvedValue(partial)
    const notices: Array<{ kind: string; message: string }> = []
    const onClear = vi.fn()

    renderWithProviders(
      <BusinessBatchPanel
        instanceIds={[1, 2]}
        onPreview={onPreview}
        onExecute={onExecute}
        notify={(kind, message) => notices.push({ kind, message })}
        onClear={onClear}
      />,
    )

    await fillRequiredFields(user)
    await user.click(screen.getByRole('button', { name: '预览与评估' }))
    await user.click(screen.getByRole('button', { name: '确认执行' }))

    expect(await screen.findByText(/超时 1/)).toBeInTheDocument()
    expect(onClear).not.toHaveBeenCalled()
    expect(notices.some((n) => n.kind === 'warning')).toBe(true)
    expect(notices.some((n) => n.kind === 'success')).toBe(false)
  })

})
