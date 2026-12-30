import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { useAuthStore } from '@/stores/auth'
import NodesPage from './NodesPage'

const nodes = ['east', 'west', 'idle'].map((name, index) => ({
  name, id: index + 1, uuid: 'example-' + name, host: name + '.example.com', status: index === 2 ? 0 : 1,
  tunnelConnected: index !== 2, maintenance: index === 1, os: 'linux', arch: 'amd64', cpuCores: 4, memoryMb: 8192,
  diskTotalMb: 102400, cpuUsage: 0.33, memoryUsage: 0.55, diskUsage: 0.6, loadAvg1: 1,
  networkBytesSent: 0, networkBytesRecv: 0, lastHeartbeat: null, createdAt: '2026-01-01T00:00:00Z',
}))
beforeEach(() => {
  const token = 'mock.' + btoa(JSON.stringify({ userId: 1, role: 10, exp: Math.floor(Date.now() / 1000) + 600 })) + '.sig'
  loginMockUser(token)
  useAuthStore.getState().login(token, 'test-refresh')
  localStorage.removeItem('jm.nodes.layout')
  server.use(
    http.get(API('/nodes'), () => HttpResponse.json(nodes)),
    http.get(API('/nodes/archived'), () => HttpResponse.json([{ ...nodes[2], name: 'old', deletedAt: '2026-01-02T00:00:00Z' }])),
    http.get(API('/instances/aggregate'), () => HttpResponse.json({ total: 2, byNode: [{ nodeId: 1, count: 2 }], byStatus: { RUNNING: 2 } })),
  )
})

describe('节点操作的可见范围和回执', () => {
  it('卡片反选仅覆盖当前页，Esc 取消选择并恢复翻页操作', async () => {
    const user = userEvent.setup()
    renderWithProviders(<NodesPage />, { route: '/nodes?layout=card&size=2' })
    const next = await screen.findByRole('button', { name: '快速翻到下一页' })
    const first = screen.getByTestId('node-card-select-1')
    const second = screen.getByTestId('node-card-select-2')
    await user.click(first)
    expect(next).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '反选' }))
    expect(first).not.toBeChecked()
    expect(second).toBeChecked()
    await user.keyboard('{Escape}')
    expect(second).not.toBeChecked()
    expect(screen.getByRole('button', { name: '快速翻到下一页' })).toBeEnabled()
  })

  it.each(['/nodes?node=999', '/nodes?view=archive&node=999'])('过期链接 %s 不能打开无关节点', async (route) => {
    const user = userEvent.setup()
    renderWithProviders(<NodesPage />, { route })
    const back = await screen.findByRole('button', { name: '返回节点列表' })
    expect(screen.queryByRole('button', { name: '操作' })).toBeNull()
    expect(screen.queryByRole('button', { name: '清理' })).toBeNull()
    await user.click(back)
    await waitFor(() => expect(new URLSearchParams(window.location.search).has('node')).toBe(false))
  })

  it('从归档列表可直接打开清理确认，必须输入正确名称', async () => {
    const user = userEvent.setup()
    renderWithProviders(<NodesPage />, { route: '/nodes?view=archive' })
    await user.click(await screen.findByRole('button', { name: '清理' }))
    const box = within(await screen.findByRole('dialog'))
    const confirm = box.getByRole('button', { name: '清理' })
    expect(confirm).toBeDisabled()
    await user.type(box.getByRole('textbox'), 'old')
    expect(confirm).toBeEnabled()
  })

  it('切换视图保留当前页选择，搜索、翻页和切换归档清除隐藏目标', async () => {
    const user = userEvent.setup()
    renderWithProviders(<NodesPage />, { route: '/nodes?size=1' })
    await user.click(await screen.findByTestId('node-card-select-1'))
    await user.click(screen.getByRole('tab', { name: '列表' }))
    expect(await screen.findByTestId('node-select-1')).toBeChecked()
    await user.click(screen.getByRole('button', { name: '下一页' }))
    expect(await screen.findByTestId('node-select-2')).not.toBeChecked()
    expect(screen.queryByTestId('nodes-batch-bar')).toBeNull()
    await user.click(screen.getByTestId('node-select-2'))
    fireEvent.change(screen.getByPlaceholderText('搜索名称 / host'), { target: { value: 'east' } })
    expect(await screen.findByTestId('node-select-1')).not.toBeChecked()
    expect(screen.queryByTestId('nodes-batch-bar')).toBeNull()
    await user.click(screen.getByTestId('node-select-1'))
    await user.click(screen.getByRole('tab', { name: '归档' }))
    expect(await screen.findByText('old')).toBeVisible()
    expect(screen.queryByTestId('nodes-batch-bar')).toBeNull()
  })

  it('在线筛选与计数一致，包括处于维护状态的在线节点', async () => {
    renderWithProviders(<NodesPage />, { route: '/nodes?status=online&layout=card' })
    expect(await screen.findByTestId('node-card-1')).toBeVisible()
    expect(screen.getByTestId('node-card-2')).toBeVisible()
    expect(screen.getByTestId('nodes-kpi-online')).toHaveTextContent('2')
  })

  it('节点即使不再匹配之前的列表过滤，也不能被自动替换', async () => {
    renderWithProviders(<NodesPage />, { route: '/nodes?node=3&status=online' })
    expect(await screen.findByRole('heading', { name: 'idle' })).toBeInTheDocument()
  })

  it('排空接口部分失败时必须显示原因并保留失败项', async () => {
    const user = userEvent.setup()
    server.use(http.post(API('/nodes/1/drain'), () => HttpResponse.json({
      stoppedCount: 1, stopped: [1], failed: [2], errors: ['实例 2 保存失败'],
    })))
    renderWithProviders(<NodesPage />, { route: '/nodes' })
    await user.click(await screen.findByTestId('node-card-select-1'))
    await user.click(screen.getByRole('button', { name: '批量排空' }))
    const confirm = within(await screen.findByRole('dialog'))
    expect(confirm.getByText(/east/)).toBeInTheDocument()
    await user.click(confirm.getByRole('button', { name: '排空' }))
    expect(await screen.findByText(/实例 2 保存失败/)).toBeInTheDocument()
    expect(screen.getByTestId('node-card-select-1')).toBeChecked()
  })

  it('签发前严格校验有效期，支持取消或确认吊销未使用的凭据', async () => {
    let revoked = 0
    server.use(
      http.get(API('/nodes/enroll-tokens'), () => HttpResponse.json([
        { id: 3, nodeName: 'eligible', expiresAt: '2090-01-01T00:00:00Z', revoked: !!revoked },
        { id: 4, nodeName: 'enrolled', used: true, expiresAt: '2090-01-01T00:00:00Z' },
        { id: 5, nodeName: 'expired', expiresAt: '2000-01-01T00:00:00Z' },
      ])),
      http.delete(API('/nodes/enroll-tokens/3'), () => {
        revoked += 1
        return HttpResponse.json({})
      }),
    )
    const user = userEvent.setup()
    renderWithProviders(<NodesPage />, { route: '/nodes' })
    await user.click(await screen.findByRole('button', { name: '添加节点' }))
    const ttl = await screen.findByRole('spinbutton')
    const submit = screen.getByRole('button', { name: '生成一键命令' })
    for (const value of ['', '0', '1441', '1.5']) {
      fireEvent.change(ttl, { target: { value } })
      expect(submit).toBeDisabled()
    }
    fireEvent.change(ttl, { target: { value: '10' } })
    expect(submit).toBeEnabled()
    await user.click(await screen.findByText(/待接入凭据/))
    expect(screen.queryByText('enrolled')).toBeNull()
    expect(screen.queryByText('expired')).toBeNull()
    const pending = within(screen.getByTestId('pending-node-3'))
    await user.click(pending.getByText('吊销'))
    await user.click(pending.getByText('取消'))
    expect(revoked).toBe(0)
    await user.click(pending.getByText('吊销'))
    await user.click(pending.getByText('确认吊销'))
    await waitFor(() => expect(screen.queryByTestId('pending-node-3')).toBeNull())
    expect(revoked).toBe(1)
  })

  it('兼容旧面板的空进程树，处置成功后关闭弹窗，不再查询已退出 PID', async () => {
    const process = { name: 'worker', pid: 234, instanceId: 11, instanceUuid: 'example-process', nodeUuid: 'example-east',
      parentPid: 1, uptimeSeconds: 20, threadCount: 2, isRoot: true, cpuPercent: 2, rssBytes: 1024,
      user: 'example', readBytesPerSec: 0, writeBytesPerSec: 0, commandSummary: 'sample', sampledAt: '2026-01-01T00:00:00Z' }
    const user = userEvent.setup()
    let requests = 0
    let ended = false
    server.use(
      http.get(API('/metrics/processes/top'), () => HttpResponse.json(ended ? [] : [process])),
      http.get(API('/instances/11/processes/234'), () => {
        requests++
        return HttpResponse.json({
          target: process, rootPid: 234, instance: { id: 11, name: 'process-test', nodeName: 'east', uuid: 'example-process' },
          ancestors: null, children: null, diagnostics: null,
          history: { windowSeconds: 60, sampleCount: 1, rssDeltaBytes: 0, avgCpuPercent: 2, avgWriteBytesPerSec: 0 },
        })
      }),
      http.post(API('/instances/11/processes/234/actions'), () => {
        ended = true
        return HttpResponse.json({ success: true, pid: 234, affectedPids: [234] })
      }),
    )
    renderWithProviders(<NodesPage />, { route: '/nodes?node=1&tab=process' })
    await user.click(within(await screen.findByTestId('node-process-row')).getByText('详情'))
    const detail = within(await screen.findByRole('dialog'))
    expect(await detail.findByText('根进程')).toBeVisible()
    await user.click(detail.getByRole('button', { name: '温和终止' }))
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: '温和终止' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(ended).toBe(true)
    expect(requests).toBe(1)
  })
})
