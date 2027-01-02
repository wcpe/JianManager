import zh from '@/i18n/zh.json'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { usePermissionsStore } from '@/stores/permissions'
import { useAuthStore } from '@/stores/auth'
import { diffLines } from './gitops/deskDiff'
import GitOpsDeskPage from './GitOpsDeskPage'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { loginMockUserAs } from '@/test/auth'

const order = {
  id: 3, ownerId: 1, instanceId: 22, instanceName: 'prod-sample', environment: 'prod',
  kind: 'emergency', reason: '修复展示人数', live: true, state: 'ready', digest: 'a'.repeat(64),
  reviewerId: 2, createdAt: '2027-01-01T00:00:00Z', expiresAt: new Date(Date.now() + 900_000).toISOString(),
  files: [{ path: 'velocity.toml', before: { text: 'max = 5', sha256: 'b' }, after: { text: 'max = 6', sha256: 'c' } }],
}
const root = (path: string) => API('/gitops/desk/' + path)
const show = () => renderWithProviders(<GitOpsDeskPage />, { route: '/gitops/workbench?target=22&order=3' })

describe('发布工作台', () => {
  beforeEach(() => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: true })
    server.use(
      http.get(API('/instances/22'), () => HttpResponse.json({ id: 22, name: 'prod-sample', tags: ['environment:prod', 'namespace:prod'], status: 'RUNNING' })),
      http.get(root('orders'), () => HttpResponse.json({ items: [order] })),
      http.get(root('orders/3'), () => HttpResponse.json(order)),
    )
  })

  it('演练路由不展示正式应急或维护入口', async () => {
    server.use(http.get(API('/instances/22'), () => HttpResponse.json({
      id: 22, name: 'sample', tags: ['environment:prod', 'namespace:prod'], status: 'RUNNING',
      labels: { deployment: 'development', purpose: 'simulation', environment: 'prod', namespace: 'prod', conflict: false },
    })))
    show()
    expect(await screen.findByText(/此实例用于模拟生产/)).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: /应急/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '重启' })).not.toBeInTheDocument()
  })

  it('只有申请人输入完整实例名才允许提交原摘要', async () => {
    const user = userEvent.setup()
    const write = vi.fn()
    server.use(http.post(root('orders/3/execute'), async ({ request }) => {
      write(await request.json())
      return HttpResponse.json({ ...order, state: 'pending_restart' })
    }))
    show()
    const dialog = within(await screen.findByRole('dialog', { name: /紧急修复/ }, { timeout: 6000 }))
    const confirm = dialog.getByRole('button', { name: '确认只写配置' })
    expect(confirm).toBeDisabled()
    const input = dialog.getByRole('textbox')
    fireEvent.change(input, { target: { value: 'prod' } })
    expect(confirm).toBeDisabled()
    expect(write).not.toHaveBeenCalled()
    fireEvent.change(input, { target: { value: order.instanceName } })
    await user.click(confirm)
    await waitFor(() => expect(write).toHaveBeenCalledExactlyOnceWith({ digest: order.digest, confirmation: order.instanceName }))
  })

  it('正式面板只在服务端准许时展示本人手动复核，批准不自动执行', async () => {
    const user = userEvent.setup()
    const vote = vi.fn(() => HttpResponse.json(order))
    const run = vi.fn(() => HttpResponse.json(order))
    server.use(
      http.get(root('orders/3'), () => HttpResponse.json({ ...order, state: 'review', reviewerId: 0, canSelfReview: true })),
      http.post(root('orders/3/approve'), vote),
      http.post(root('orders/3/execute'), run),
    )
    show()
    const dialog = within(await screen.findByRole('dialog', { name: /紧急修复/ }, { timeout: 6000 }))
    expect(dialog.getByText(/平台管理员身份复核自己的申请/)).toBeVisible()
    const button = dialog.getByRole('button', { name: '批准候选版本' })
    expect(button).toBeDisabled()
    expect(vote).not.toHaveBeenCalled()
    await user.click(dialog.getByRole('checkbox'))
    await user.click(button)
    await waitFor(() => expect(vote).toHaveBeenCalledTimes(1))
    expect(run).not.toHaveBeenCalled()
  })

  it('复核只有审批按钮，不能执行，也不会因打开详情自动复核', async () => {
    useAuthStore.setState({ claimsUserId: 2 })
    const vote = vi.fn(() => HttpResponse.json(order))
    server.use(
      http.get(root('orders/3'), () => HttpResponse.json({ ...order, state: 'review', reviewerId: 0 })),
      http.post(root('orders/3/approve'), vote),
    )
    show()
    const dialog = within(await screen.findByRole('dialog', { name: /紧急修复/ }))
    expect(dialog.queryByRole('button', { name: '确认只写配置' })).not.toBeInTheDocument()
    expect(dialog.getByRole('button', { name: '批准候选版本' })).toBeDisabled()
    expect(vote).not.toHaveBeenCalled()
  })

  it.each([
    { ...order, expiresAt: '2020-01-01T00:00:00Z' },
    { ...order, state: 'failed', failure: 'RECHECK_FILES_AND_PROCESS' },
    { ...order, state: 'review' },
    { ...order, instanceId: 99 },
  ])('过期、自审、越界或未确认状态无执行入口 $state', async row => {
    server.use(http.get(root('orders/3'), () => HttpResponse.json(row)))
    show()
    if (row.instanceId !== order.instanceId) await screen.findByRole('alert')
    else await screen.findByRole('dialog', { name: /紧急修复/ })
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.queryByRole('button', { name: '确认只写配置' })).not.toBeInTheDocument()
    expect(dialog.queryByRole('button', { name: '批准候选版本' })).not.toBeInTheDocument()
  })

  it('批次回退申请人可以核对 Git，不可绕开整批执行', async () => {
    const user = userEvent.setup()
    const row = { ...order,kind:'rollback',state:'verified',ownerId:useAuthStore.getState().claimsUserId,
      waveId: 5,needsSync:true,live:false }
    const saved=vi.fn()
    server.use(http.get(root('orders/3'),()=> HttpResponse.json(row)),http.post(root('orders/3/sync'),async ({request})=>{
      saved(await request.json())
      return HttpResponse.json({...row,needsSync:false})
    }))
    show()
    const dialog=within(await screen.findByRole('dialog'))
    expect(dialog.queryByRole('button',{name:'确认发布并启停实例'})).not.toBeInTheDocument()
    await user.click(await dialog.findByRole('button',{name:zh.desk.sync}))
    await waitFor(()=>expect(saved).toHaveBeenCalledExactlyOnceWith({digest:row.digest,confirmation:''}))
  })

  it('不把异常响应正文显示到候选区', async () => {
    server.use(http.get(root('orders/3'), () => HttpResponse.json({ error: 'UNKNOWN', message: 'private-detail' }, { status: 409 })))
    show()
    const dialog = within(await screen.findByRole('dialog'))
    await dialog.findByRole('alert')
    expect(screen.queryByText(/private-detail/)).not.toBeInTheDocument()
  })

  it('大文件只保留必要改动，能重建两侧原文', () => {
    for (const [before, after] of [['x\ny', 'x\nb\ny'], ['a\nb\nc\n', 'a\nc\n'], ['a\n'.repeat(1200), 'b\n'.repeat(1200)]]) {
      const diff = diffLines(before!, after!)
      expect(diff.filter(l => l.kind !== 'plus').map(l => l.text).join('\n')).toBe(before)
      expect(diff.filter(l => l.kind !== 'minus').map(l => l.text).join('\n')).toBe(after)
    }
  })
})
