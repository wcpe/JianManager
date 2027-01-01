import { describe, expect, it, beforeEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import ConsoleHeader from './ConsoleHeader'

const summary = { healthKnown: true, incidents: 1, pending: 3, urgent: 1, active: 2, preferences: {} }
const entry = { key: 'task-1', label: 'backup_create', kind: 'task', href: '/tasks?task=example', running: true,
  at: '2026-01-01T12:00:00Z', priority: 3, state: 'running', progress: 45 }

describe('页眉与消息抽屉', () => {
  beforeEach(() => loginMockUser())
  it('收起只取摘要，角标不包含成功消息，不对任务进度求平均', async () => {
    const calls: string[] = []
    server.use(http.get(API('/inbox'), ({ request }) => {
      const view = new URL(request.url).searchParams.get('view')!
      calls.push(view)
      return HttpResponse.json(view === 'summary' ? summary : { ...summary, total: 2, items: [entry] })
    }))
    const user = userEvent.setup()
    renderWithProviders(<ConsoleHeader />)
    const btn = screen.getByRole('button', { name: '任务中心' })
    expect(await within(btn).findByText('2')).toBeVisible()
    expect(btn).not.toHaveTextContent('%')
    expect(screen.getByText('3')).toBeVisible()
    expect(calls).toEqual(['summary'])
    await user.click(btn)
    const panel = within(await screen.findByRole('dialog'))
    expect(await panel.findByText('45%')).toBeVisible()
    expect(calls).toEqual(['summary', 'active'])
    await user.click(panel.getByText('查看详情'))
    expect(window.location.search).toBe('?task=example')
  })
  it('待办只显示三条，审批必须跳转详情', async () => {
    const user = userEvent.setup()
    server.use(http.get(API('/inbox'), () => HttpResponse.json({
      ...summary, total: 20, items: [1,2,3].map(id => ({ ...entry, key: 'approval-'+id, label: 'approval', kind: 'approval',
        running: false, state: 'pending', priority: 1, href: '/approvals?ticket='+id })),
    })))
    renderWithProviders(<ConsoleHeader />)
    await screen.findByText('3')
    await user.click(screen.getByRole('button',{ name: '通知' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByText(/另有 17/)).toBeVisible()
    expect(dialog.getAllByRole('link',{ name: '查看审批' })).toHaveLength(3)
    expect(dialog.queryByRole('button',{ name: '批准' })).toBeNull()
    await user.keyboard('{Escape}')
  })
  it('摘要查询失败时明确显示未知，不误报正常', async () => {
    server.use(http.get(API('/inbox'), () => new HttpResponse(null, {status:503})))
    renderWithProviders(<ConsoleHeader />)
    expect(await screen.findByText('状态未知')).toBeInTheDocument()
    expect(screen.queryByText('集群正常')).toBeNull()
  })
})
