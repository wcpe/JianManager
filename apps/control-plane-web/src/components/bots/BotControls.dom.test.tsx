import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { renderWithProviders } from '@/test/render'
import { loginMockUser, loginMockUserAs } from '@/test/auth'
import { ROLE_GROUP_VIEWER } from '@/lib/shared/roles'
import { BotConsole, SelectionControls } from './BotControls'

describe('独立 Bot 控制回执与权限', () => {
  it('HTTP 200 内单项失败不显示操作成功', async () => {
    loginMockUser()
    server.use(http.post(API('/bots/batch'), () => HttpResponse.json({
      action: 'set-behavior', requested: 1, succeeded: 0, failed: 1, skipped: 0,
      errors: [{ botId: 1, error: '节点不可用' }],
    })))
    renderWithProviders(<BotConsole id={1} onClose={vi.fn()} />)
    const desk = await screen.findByTestId('bot-control')
    await userEvent.click(within(desk).getByRole('button', { name: '应用行为' }))
    const receipt = await within(desk).findByRole('status')
    expect(receipt).toHaveTextContent('成功 0')
    expect(receipt).toHaveTextContent('节点不可用')
  })

  it('切换页签保留测试方案，多选提交逐项核对回执', async () => {
    loginMockUser()
    const info = { id: 1, uuid: 'a', name: 'Alpha', instanceId: 1, status: 'connected', behavior: 'idle', config: '{}', workerId: 'node', createdAt: '', updatedAt: '' }
    const calls: string[] = []
    server.use(
      http.get(API('/bots/:id/automation'), () => HttpResponse.json({ state: 'idle', steps: [] })),
      http.post(API('/bots/:id/automation'), async ({ params, request }) => {
        const { steps } = await request.json() as { steps: unknown[] }
        calls.push(params.id + '/' + steps.length)
        if (String(params.id) === '2') return HttpResponse.json({ message: '忙碌中' }, { status: 409 })
        return HttpResponse.json({ id: 'run-alpha', botId: 1, state: 'completed', steps: [] }, { status: 202 })
      }),
    )
    renderWithProviders(<SelectionControls onClose={vi.fn()} bots={[info, { ...info, id: 2, uuid: 'b', name: 'Beta' }]} />)
    const desk = within(await screen.findByTestId('bot-control'))
    const click = (name: string) => userEvent.click(desk.getByRole('button', { name }))
    await click('自动化测试')
    await click('添加步骤')
    await click('常规控制')
    await click('自动化测试')
    expect(desk.getAllByTestId('test-step')).toHaveLength(3)
    await click('开始测试')
    expect(calls).toHaveLength(0)
    const dialog = await screen.findByRole('dialog', { name: /为 2 个 Bot 运行/ })
    expect(dialog).toHaveTextContent('Alpha、Beta')
    await userEvent.click(within(dialog).getByRole('button', { name: '开始测试' }))
    expect(await desk.findByText(/Beta · 忙碌中/)).toBeInTheDocument()
    expect(calls.sort()).toEqual(['1/3', '2/3'])
    expect(desk.getByTestId('test-report')).toHaveTextContent('已完成')
  })

  it('只读身份无写入入口', async () => {
    server.use(http.get(API('/auth/me'), () => HttpResponse.json({
      userId: 1, username: 'viewer', role: ROLE_GROUP_VIEWER, roleKey: 'group_viewer',
      isPlatformAdmin: false, nodes: ['bot.read'],
    })))
    loginMockUserAs(ROLE_GROUP_VIEWER)
    renderWithProviders(<BotConsole id={1} onClose={vi.fn()} />)
    const desk = await screen.findByTestId('bot-control')
    expect(within(desk).queryAllByRole('button')).toHaveLength(0)
    expect(within(desk).queryByRole('textbox')).toBeNull()
  })

  it('混入压测成员时整个选择拒绝写入', async () => {
    loginMockUser()
    const info = { id: 1, uuid: 'a', name: 'TestBot', instanceId: 1, status: 'connected', behavior: 'idle', config: '{}', workerId: 'node', createdAt: '', updatedAt: '' }
    renderWithProviders(<SelectionControls onClose={vi.fn()} bots={[info, { ...info, id: 2, uuid: 'b', stressSessionId: 90 }]} />)
    const desk = await screen.findByTestId('bot-control')
    expect(desk).toHaveTextContent('由压测会话管理')
    expect(within(desk).queryAllByRole('button')).toHaveLength(0)
  })
})
