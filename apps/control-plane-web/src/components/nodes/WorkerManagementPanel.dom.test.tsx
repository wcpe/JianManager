import { beforeEach, describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import api from '@/api/client'
import { renderWithProviders } from '@/test/render'
import { WorkerManagementPanel } from './WorkerManagementPanel'

vi.mock('@/api/client', () => ({ default: { post: vi.fn() } }))

const post = vi.mocked(api.post)

async function check(data: object) {
  post.mockResolvedValueOnce({ data })
  renderWithProviders(<WorkerManagementPanel nodeId={13} />)
  expect(post).not.toHaveBeenCalled()
  await userEvent.click(screen.getByRole('button', { name: '检查 Worker 托管' }))
  await screen.findByRole('status')
  expect(post).toHaveBeenCalledExactlyOnceWith('/nodes/13/ping?includeManagement=true', {})
}

describe('Worker 托管检查', () => {
  beforeEach(() => vi.clearAllMocks())

  it('在线与服务失败同时展示，并区分接管清单与实例进程漂移', async () => {
    await check({
      alive: true, lastHeartbeat: '2026-01-01T00:00:00Z',
      management: {
        expected: 'systemd', unit: 'example.service', source: 'session', check: 'mismatch',
        active: 'failed', sub: 'failed', autostart: 'enabled', restart: 'on-failure',
      },
    })
    expect(screen.getByRole('status')).toHaveTextContent('Worker 在线')
    expect(screen.getByRole('status')).toHaveTextContent(/上次心跳.*2026/)
    for (const text of [/手工启动/, /example.service/, 'failed', 'enabled', 'on-failure', /维护窗口/, /进程漂移/]) {
      expect(screen.getByText(text)).toBeInTheDocument()
    }
    expect(screen.getByRole('alert')).toHaveTextContent('不属于预期单元')
    expect(screen.getByRole('link')).toHaveAttribute('href', '/instances?nodeId=13')
    expect(screen.getAllByRole('button')).toHaveLength(1)
  })

  it.each([
    [{ expected: 'systemd-user', source: 'service', check: 'matched', unit: 'example.service' }, '属于预期单元'],
    [{ expected: 'manual', source: 'session', check: 'manual' }, '手工运行'],
    [{ expected: 'systemd', source: 'unknown', check: 'unavailable' }, '查询权限'],
    [{ expected: 'systemd', source: 'unknown', check: 'unverified', active: 'failed' }, '无法核实'],
    [{ expected: 'unconfigured', source: 'unknown', check: 'unconfigured' }, 'management.manager'],
    [undefined, '未返回托管信息'],
  ] as const)('在线时按实际托管证据显示说明 %j', async (management, hint) => {
    await check({ alive: true, management })
    expect(screen.getByRole('status')).toHaveTextContent('Worker 在线')
    expect(document.body).toHaveTextContent(hint)
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByText(/维护窗口/)).not.toBeInTheDocument()
  })

  it('探活失败保留上次心跳，不显示服务推断', async () => {
    await check({ alive: false, lastHeartbeat: '2026-01-01T00:00:00Z' })
    expect(screen.getByRole('status')).toHaveTextContent(/本次探活未连通.*2026/)
    expect(screen.queryByText(/未返回托管信息/)).not.toBeInTheDocument()
  })
})
