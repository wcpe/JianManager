import { describe, expect, it, beforeEach } from 'vitest'
import { screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InboxPage from './InboxPage'

const entry = (id: number, instance: number) => ({
  key: 'task-' + id, version: 'v' + id, label: 'backup_create', kind: 'task', state: 'succeeded', running: false,
  at: '2026-01-01T12:00:00Z', started: '2026-01-01T11:59:00Z', priority: 3, read: false,
  href: '/tasks?task=example', targets: [instance], mine: true,
})
describe('个人消息操作', () => {
  beforeEach(() => loginMockUser())
  it('仅合并相同实例的任务，整组读取保留各自版本，偏好与地址一致', async () => {
    let marked: unknown
    server.use(http.get(API('/inbox'), () => HttpResponse.json({
      items: [entry(1, 1), entry(2, 1), entry(3, 2)], pending: 0, active: 0, total: 3, preferences: {},
    })), http.post(API('/inbox/batch'), async ({ request }) => {
      marked = await request.json()
      return new HttpResponse(null, { status: 204 })
    }))
    const user = userEvent.setup()
    renderWithProviders(<InboxPage />, { route: '/notifications' })
    const rows = await screen.findAllByRole('article')
    expect(rows).toHaveLength(2)
    expect(within(rows[1]!).getByRole('button', { name: '归档' })).toBeVisible()
    await user.click(within(rows[0]!).getByRole('button', { name: '标为已读' }))
    await waitFor(() => expect(marked).toEqual([1, 2].map(id => ({ key: 'task-' + id, version: 'v' + id, archived: false }))))
    await user.click(screen.getByRole('button', { name: '通知偏好' }))
    expect(window.location.search).toBe('?settings=1')
    await user.click(screen.getByRole('button', { name: '通知偏好' }))
    expect(window.location.search).toBe('')
  })
})
