import { beforeEach, describe, expect, it } from 'vitest'
import userEvent from '@testing-library/user-event'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { useConsoleStore } from '@/stores/console'
import InstancesPage from './InstancesPage'

const records = ['alpha', 'birch', 'cedar'].map((name, i) => ({
  id: i + 1, uuid: `local-${i}`, nodeId: i === 1 ? 2 : 1, name,
  status: 'STOPPED', type: 'minecraft_java', role: 'backend', processType: 'daemon', tags: '[]',
}))

function results(items = records, total = items.length) {
  return HttpResponse.json({ items, total, page: 1, pageSize: 50 })
}

beforeEach(() => {
  loginMockUser()
  useConsoleStore.setState({ selectedNodeId: null })
  server.use(
    http.get(API('/nodes'), () => HttpResponse.json([{ id: 1, name: 'east' }, { id: 2, name: 'west' }])),
    http.get(API('/networks'), () => HttpResponse.json([])),
    http.get(API('/instances/search'), ({ request }) => {
      const q = new URL(request.url).searchParams.get('q') ?? ''
      return results(records.filter(item => item.name.includes(q)))
    }),
    http.get(API('/instances/aggregate'), () => HttpResponse.json({ total: 3, byStatus: { RUNNING: 1, STARTING: 1, STOPPED: 1 } })),
  )
})

describe('服务器列表的操作范围', () => {
  it('损毁实例支持取消和确认重建，不能直接启动，重建中禁用再次提交', async () => {
    const user = userEvent.setup()
    let calls = 0
    server.use(
      http.get(API('/instances/search'), () => HttpResponse.json({
        items: [{ ...records[0], status: 'DAMAGED', statusReason: calls ? '重建中：下载' : '搭建未完成：下载失败' }],
        total: 1, page: 1, pageSize: 50,
      })),
      http.post(API('/instances/1/rebuild'), () => {
        calls++
        return HttpResponse.json({ taskId: 'example' }, { status: 202 })
      }),
    )
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    const card = within(await screen.findByTestId('instance-worktable-card'))
    expect(card.queryByRole('button', { name: '启动' })).toBeNull()
    await user.click(card.getByRole('button', { name: '重建' }))
    await user.click(within(await screen.findByRole('dialog')).getByText('取消'))
    expect(calls).toBe(0)
    await user.click(card.getByRole('button', { name: '重建' }))
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: '重建' }))
    await waitFor(() => expect(card.getByRole('button', { name: '重建' })).toBeDisabled())
    expect(calls).toBe(1)
  })

  it('卡片勾选可以累加和取消，清空后不显示批量栏', async () => {
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    const first = await screen.findByRole('checkbox', { name: '选择 alpha' })
    const second = screen.getByRole('checkbox', { name: '选择 birch' })
    fireEvent.click(first)
    fireEvent.click(second)
    expect(first).toBeChecked()
    expect(second).toBeChecked()
    expect(screen.getByText('已选 2 个')).toBeVisible()
    fireEvent.click(first)
    expect(first).not.toBeChecked()
    expect(screen.getByText('已选 1 个')).toBeVisible()
    fireEvent.click(second)
    expect(screen.queryByText(/已选 \d+ 个/)).toBeNull()
  })

  it('选择动作替换结果工具行，退出选择后恢复且不重建卡片', async () => {
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    const first = await screen.findByRole('checkbox', { name: '选择 alpha' })
    const bar = document.querySelector('[data-slot="list-actions"]')
    expect(bar).toHaveAttribute('data-selected', 'false')
    fireEvent.click(first)
    expect(bar).toHaveAttribute('data-selected', 'true')
    expect(bar).toContainElement(screen.getByRole('button', { name: '更多批量操作' }))
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(bar).toHaveAttribute('data-selected', 'false')
    expect(first).toBeInTheDocument()
    expect(first).not.toBeChecked()
  })

  it('更换筛选后不会留下幽灵选择，清空搜索也不复选', async () => {
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    fireEvent.click(await screen.findByRole('checkbox', { name: '选择 birch' }))
    const search = screen.getByRole('searchbox')
    fireEvent.change(search, { target: { value: 'cedar' } })
    await waitFor(() => expect(screen.queryByText('birch')).toBeNull())
    expect(screen.queryByText(/已选 \d+ 个/)).toBeNull()
    fireEvent.change(search, { target: { value: '' } })
    expect(await screen.findByRole('checkbox', { name: '选择 birch' })).not.toBeChecked()
  })

  it('运行数与 RUNNING 筛选一致，切回全部状态不清空节点和搜索词', async () => {
    renderWithProviders(<InstancesPage />, { route: '/instances?q=alpha&nodeId=1&status=RUNNING' })
    await screen.findByText('alpha')
    const overview = within(screen.getByRole('group', { name: '实例状态概览' }))
    expect(overview.getByRole('button', { name: /运行/ })).toHaveTextContent('1')
    fireEvent.click(overview.getByRole('button', { name: /全部/ }))
    await waitFor(() => expect(window.location.search).not.toContain('status='))
    expect(window.location.search).toContain('q=alpha')
    expect(window.location.search).toContain('nodeId=1')
  })

  it('末页没有记录时按总数重查有效页，不困在空页面', async () => {
    const pages: string[] = []
    server.use(http.get(API('/instances/search'), ({ request }) => {
      const page = new URL(request.url).searchParams.get('page') ?? '1'
      pages.push(page)
      return results(page === '2' ? [] : records, 3)
    }))
    renderWithProviders(<InstancesPage />, { route: '/instances?page=2' })
    await waitFor(() => expect(pages).toEqual(['2', '1']))
    expect(await screen.findByText('alpha')).toBeVisible()
    expect(window.location.search).not.toContain('page=2')
  })

  it('请求错误可重试，不显示成空实例库', async () => {
    let fail = true
    server.use(http.get(API('/instances/search'), () =>
      fail ? HttpResponse.json({ message: '加载暂时不可用' }, { status: 503 }) : results(),
    ))
    renderWithProviders(<InstancesPage />, { route: '/instances' })
    const retry = await screen.findByRole('button', { name: '重试' })
    fail = false
    fireEvent.click(retry)
    expect(await screen.findByText('alpha')).toBeVisible()
  })
})
