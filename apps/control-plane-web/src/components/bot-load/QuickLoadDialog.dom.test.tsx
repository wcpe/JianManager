import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { QuickLoadDialog } from './QuickLoadDialog'

function mount() {
  loginMockUser()
  const onStarted = vi.fn()
  renderWithProviders(<QuickLoadDialog instanceId={1} onClose={() => {}} onStarted={onStarted} />)
  return onStarted
}

describe('实例快速压测', () => {
  it('创建失败保留参数，预检阻断、过期或失败时不启动，重试复用保存的快照', async () => {
    const user = userEvent.setup()
    let creates = 0
    let checks = 0
    let starts = 0
    const path = '/bots/stress-sessions'
    server.use(
      http.post(API(path), async ({ request }) => {
        const body = await request.json()
        expect(body).toMatchObject({
          count: 1, behavior: 'idle', instanceId: 1, namePrefix: 'ops',
          config: { auth: 'offline', port: 25565 },
          loadProfile: { targetBots: 1, type: 'stable', durationSeconds: 60 },
        })
        expect(body).not.toHaveProperty('commandSchedule')
        if (++creates === 1) return HttpResponse.json({ message: '保存受阻' }, { status: 422 })
        return HttpResponse.json({ id: 999 }, { status: 201 })
      }),
      http.post(API(path + '/999/preflight'), () => {
        ++checks
        if (checks === 1) return HttpResponse.json({ runId: 999, ready: false, blockers: [{ message: '节点没有容量' }] })
        if (checks === 2) return HttpResponse.json({ message: '节点不可用' }, { status: 409 })
        return HttpResponse.json({
          runId: 999, ready: true, allocations: [], planToken: 'checked-' + checks,
          expiresAt: new Date(Date.now() + (checks === 3 ? -5000 : 30000)).toISOString(),
        })
      }),
      http.post(API(path + '/999/start'), async ({ request }) => {
        starts++
        expect(await request.json()).toEqual({ planToken: 'checked-4' })
        return HttpResponse.json({ id: 999 }, { status: 202 })
      }),
    )
    const started = mount()
    const prefix = await screen.findByLabelText('命名前缀')
    await user.clear(prefix)
    expect(screen.getByTestId('quick-submit')).toBeDisabled()
    await user.type(prefix, 'ops')
    const button = screen.getByTestId('quick-submit')
    await waitFor(() => expect(button).toBeEnabled())
    await user.click(button)
    expect(await screen.findByText('保存受阻')).toBeVisible()
    expect(prefix).toHaveValue('ops')
    for (const message of ['节点没有容量', '节点不可用', '需要有效且未过期的预检结果']) {
      await user.click(button)
      expect(await screen.findByText(message)).toBeVisible()
      expect(screen.queryByText('确认启动')).toBeNull()
    }
    await user.click(button)
    expect(await screen.findByText('预检通过')).toBeVisible()
    expect(starts).toBe(0)
    await user.click(button)
    await waitFor(() => expect(started).toHaveBeenCalledWith(999))
    expect([creates, checks, starts]).toEqual([2, 4, 1])
  })

  it('预检退回编辑后即使数量不变也不能沿用旧的启动凭据', async () => {
    const user = userEvent.setup()
    const started = mount()
    const submit = await screen.findByTestId('quick-submit')
    await waitFor(() => expect(submit).toBeEnabled())
    await user.click(submit)
    expect(await screen.findByText('确认启动')).toBeVisible()
    await user.click(screen.getByRole('button', { name: '修改参数' }))
    expect(screen.queryByText('确认启动')).toBeNull()
    await user.click(screen.getByRole('button', { name: '24' }))
    expect(screen.getByLabelText('目标 Bot 数')).toHaveValue(24)
    await user.click(submit)
    expect(await screen.findByText('确认启动')).toBeVisible()
    expect(screen.getByText(/连接测试 · .*24 Bot/)).toBeVisible()
    expect(started).not.toHaveBeenCalled()
  })
})
