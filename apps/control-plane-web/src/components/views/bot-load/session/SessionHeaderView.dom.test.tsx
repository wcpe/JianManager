import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import '@/i18n'
import { sampleRun } from '@/test/bot-load-fixture'
import { SessionHeaderView } from './SessionHeaderView'

function props() {
  return {
    run: sampleRun(),
    streamStatus: 'connected',
    reportReady: false,
    onNavigate: vi.fn(),
    onCancel: vi.fn(),
    onStop: vi.fn(),
    onDownload: vi.fn(),
    cancelPending: false,
    stopPending: false,
    downloadPending: false,
  }
}

it.each(['stopPending', 'cancelPending'] as const)('%s 时禁止另一条指令抢跑', (key) => {
  render(<SessionHeaderView {...props()} {...{ [key]: true }} />)
  expect(screen.getByRole('button', { name: '有序停止' })).toBeDisabled()
  expect(screen.getByRole('button', { name: '立即取消' })).toBeDisabled()
})

it.each(['pending', 'preflighting', 'ready', 'running', 'stopping'] as const)(
  '在 %s 确认取消只发送一次取消指令',
  async (runState) => {
    const actions = props()
    const user = userEvent.setup()
    render(<SessionHeaderView {...actions} run={sampleRun({ runState })} />)
    await user.click(screen.getByRole('button', { name: '立即取消' }))
    expect(actions.onCancel).not.toHaveBeenCalled()
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: '确认' }))
    expect(actions.onCancel).toHaveBeenCalledTimes(1)
    expect(actions.onStop).not.toHaveBeenCalled()
  },
)

it('弹窗打开后收到终态，旧确认失效；报告就绪后才允许导出', async () => {
  const actions = props()
  const user = userEvent.setup()
  const { rerender } = render(<SessionHeaderView {...actions} />)
  await user.click(screen.getByRole('button', { name: '立即取消' }))
  const done = sampleRun({ runState: 'completed' })
  rerender(<SessionHeaderView {...actions} run={done} />)
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByRole('button', { name: '确认' })).toBeDisabled()
  await user.click(dialog.getByRole('button', { name: '取消' }))
  expect(actions.onCancel).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'JSON' })).toBeDisabled()
  rerender(<SessionHeaderView {...actions} run={done} reportReady />)
  await user.click(screen.getByRole('button', { name: 'JSON' }))
  expect(actions.onDownload).toHaveBeenCalledWith('json')
})
