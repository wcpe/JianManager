import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import Workspace from '@/components/console/Workspace'
import { releasePreviewHandlers } from '@/components/devtools/gitOpsReleaseMock'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'

const order = {
  id: 4, createdBy: 2, targetManifestId: 3, targetRevision: 2, environment: 'test',
  state: 'awaiting_approval', approvalState: 'pending', targetIds: [7],
}
function renderPage(route: string) {
  renderWithProviders(<Workspace />, { route })
  return userEvent.setup()
}

function allow(...nodes: string[]) {
  usePermissionsStore.setState({ nodes: new Set(nodes), isPlatformAdmin: false, loaded: true })
}

describe('GitOps 导航与发布边界', () => {
  beforeEach(async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    server.use(...releasePreviewHandlers)
  })

  it('清单按环境筛选并保留详情深链，切换时不提交交付', async () => {
    const write = vi.fn(() => HttpResponse.json({}))
    server.use(http.post(API('/gitops/deliveries'), write))
    const user = renderPage('/gitops/manifests')
    expect(await screen.findByText('#1 · staging', {}, { timeout: 5000 })).toBeVisible()
    fireEvent.change(screen.getByLabelText('环境'), { target: { value: 'test' } })
    await user.click(screen.getByRole('button', { name: '筛选' }))
    await waitFor(() => expect(window.location.search).toContain('environment=test'))
    expect(await screen.findByText('#3 · test')).toBeVisible()
    expect(screen.queryByText('#1 · staging')).not.toBeInTheDocument()
    await user.click(screen.getByText('#3 · test'))
    expect(await screen.findByText('server.properties')).toBeVisible()
    expect(screen.getByRole('link', { name: '查看关联批次' })).toHaveAttribute('href', '/gitops/deliveries?manifestId=3')
    fireEvent.change(screen.getByLabelText('筛选实例编号、类型或路径'), { target: { value: 'paper' } })
    expect(screen.queryByText('server.properties')).not.toBeInTheDocument()
    expect(screen.getByText('config/paper-global.yml')).toBeVisible()
    await user.click(screen.getByRole('button', { name: '申请交付' }))
    expect(await screen.findByRole('dialog')).toHaveTextContent('全部目标 7')
    expect(write).not.toHaveBeenCalled()
  })

  it('候选清单尚未通过时不能申请交付，校验失败不显示上游原文', async () => {
    server.use(http.post(API('/gitops/manifests/2/verify'), () =>
      HttpResponse.json({ manifestId: 2, state: 'invalid', reasons: [{ code: 'INPUT_CHANGED', message: 'PRIVATE_DETAIL' }] })))
    const user = renderPage('/gitops/manifests/2')
    await user.click(await screen.findByRole('button', { name: '验证清单' }))
    expect(await screen.findByText(/验证未通过/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '申请交付' })).not.toBeInTheDocument()
    expect(screen.queryByText('PRIVATE_DETAIL')).not.toBeInTheDocument()
  })

  it('无权限直达不会读取实例或清单', async () => {
    allow('instance.read')
    const read = vi.fn(() => HttpResponse.json({}))
    server.use(http.get(API('/gitops/manifests'), read))
    renderPage('/gitops/manifests')
    expect(await screen.findByRole('alert')).toBeVisible()
    expect(read).not.toHaveBeenCalled()
  })

  it('创建回退单只提交显式勾选的实例', async () => {
    let body: unknown
    server.use(http.post(API('/gitops/rollbacks'), async ({ request }) => {
      body = await request.json()
      return HttpResponse.json(order)
    }))
    const user = renderPage('/gitops/rollback?environment=test')
    await user.click(await screen.findByRole('button', { name: '申请回退' }))
    const dialog = within(await screen.findByRole('dialog'))
    const submit = dialog.getByRole('button', { name: '提交申请' })
    expect(submit).toBeDisabled()
    await user.click(dialog.getByRole('checkbox'))
    expect(body).toBeUndefined()
    await user.click(submit)
    await waitFor(() => expect(body).toEqual({ environment: 'test', targetManifestId: 3, targetIds: [7], idempotencyKey: expect.any(String) }))
  })

  it('来源变化显示核对指引，保留选中的实例且不展示上游原文', async () => {
    server.use(http.post(API('/gitops/rollbacks'), () =>
      HttpResponse.json({ error: 'SOURCE_CHANGED', message: 'PRIVATE_DETAIL' }, { status: 409 })))
    const user = renderPage('/gitops/rollback?environment=test')
    await user.click(await screen.findByRole('button', { name: '申请回退' }))
    const dialog = within(await screen.findByRole('dialog'))
    await user.click(dialog.getByRole('checkbox'))
    await user.click(dialog.getByRole('button', { name: '提交申请' }))
    expect(await dialog.findByText(/请确认恢复提交已同步/)).toBeVisible()
    expect(dialog.getByRole('checkbox')).toBeChecked()
    expect(screen.queryByText('PRIVATE_DETAIL')).not.toBeInTheDocument()
  })

  it('复核人只使用回退单提供的修订，不越权查询申请人的清单', async () => {
    allow('release.rollback', 'release.read', 'release.write', 'instance.read')
    const read = vi.fn(() => HttpResponse.json({}))
    let body: unknown
    server.use(
      http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json(order)),
      http.get(API('/gitops/rollbacks/4/targets'), () => HttpResponse.json({ items: [], total: 0 })),
      http.get(API('/gitops/manifests/3'), read),
      http.post(API('/gitops/rollbacks/4/approve'), async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ ...order, state: 'approved', approvalState: 'approved' })
      }),
    )
    const user = renderPage('/gitops/rollback/4?environment=test')
    await user.click(await screen.findByRole('button', { name: '审批回退' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByRole('button', { name: '批准此回退' })).toBeDisabled()
    fireEvent.change(dialog.getByLabelText('操作说明'), { target: { value: '范围已核对' } })
    await user.click(dialog.getByRole('button', { name: '批准此回退' }))
    await waitFor(() => expect(body).toEqual({ revision: 2, comment: '范围已核对' }))
    expect(read).not.toHaveBeenCalled()
  })

  it('复核人缺少清单读取权限时隐藏审批', async () => {
    allow('release.rollback', 'release.write', 'instance.read')
    server.use(http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json(order)))
    renderPage('/gitops/rollback/4')
    expect(await screen.findByText(/申请人 #2/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '审批回退' })).not.toBeInTheDocument()
  })

  it('申请人不能审批自己的回退单', async () => {
    server.use(http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json({ ...order, createdBy: 1 })))
    renderPage('/gitops/rollback/4')
    expect(await screen.findByText(/等待其他授权人员/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '审批回退' })).not.toBeInTheDocument()
  })

  it('URL 的环境与回退单不符时隐藏操作', async () => {
    server.use(http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json(order)))
    renderPage('/gitops/rollback/4?environment=staging')
    expect(await screen.findByRole('alert')).toBeVisible()
    expect(screen.queryByRole('button', { name: '审批回退' })).not.toBeInTheDocument()
  })

  it('缺少发布写入权限时仍可查看回退记录，但不能创建回退', async () => {
    const candidate = { manifestId: 3, environment: 'test', revision: 2, sourceCommit: 'a'.repeat(40), available: true, targetIds: [7] }
    allow('workspace.write', 'release.rollback', 'instance.read')
    server.use(
      http.get(API('/gitops/rollback-candidates'), () => HttpResponse.json({ items: [candidate], total: 1 })),
      http.get(API('/gitops/rollbacks'), () => HttpResponse.json({ items: [], total: 0 })),
    )
    renderPage('/gitops/rollback?environment=test')
    expect(await screen.findByText(/test · 发布清单/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '申请回退' })).not.toBeInTheDocument()
  })

  it('提交新的清单审批固定所有清单目标，不把当前搜索作为执行范围', async () => {
    let body: unknown
    server.use(
      http.get(API('/gitops/manifests/3/items'), () => HttpResponse.json({
        total: 2, items: [7, 8].map(id => ({ id, targetId: id, kind: 'config', path: 'file-' + id, digest: 'a'.repeat(64) })),
      })),
      http.post(API('/gitops/deliveries'), async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ id: 6, manifestId: '3', state: 'awaiting_approval' })
      }),
    )
    const user = renderPage('/gitops/manifests/3')
    expect(await screen.findByText('file-7')).toBeVisible()
    fireEvent.change(screen.getByLabelText('筛选实例编号、类型或路径'), { target: { value: 'file-8' } })
    expect(screen.queryByText('file-7')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '申请交付' }))
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: '提交申请' }))
    await waitFor(() => expect(body).toEqual({ manifestId: '3', targetIds: [7, 8], mode: 'approval', idempotencyKey: expect.any(String) }))
  })

  it.each([
    ['DELIVERY_NOT_STARTED', '批次尚未执行', true],
    ['DELIVERY_INTERRUPTED', '交付中断', false],
    ['RECEIPT_UNCONFIRMED', '交付回执无法核验', false],
  ] as const)('回退批次中断 %s 仅在确认尚未执行时允许继续', async (failureCode, message, resumable) => {
    server.use(
      http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json({
        ...order, createdBy: 1, state: 'paused', approvalState: 'approved', deliveryId: 6, failureCode,
      })),
      http.get(API('/gitops/rollbacks/4/targets'), () => HttpResponse.json({ items: [], total: 0 })),
    )
    renderPage('/gitops/rollback/4')
    expect(await screen.findByText(new RegExp(message))).toBeVisible()
    expect(!!screen.queryByRole('button', { name: '继续核验与执行' })).toBe(resumable)
  })

  it('交付审批暂停不能显示为失败或让复核人重新提交', async () => {
    server.use(
      http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json({ ...order, state: 'paused', approvalState: 'approved', deliveryId: 6, failureCode: 'DELIVERY_APPROVAL_REQUIRED' })),
      http.get(API('/gitops/rollbacks/4/targets'), () => HttpResponse.json({ items: [], total: 0 })),
    )
    renderPage('/gitops/rollback/4')
    expect(await screen.findByText(/等待交付审批/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '继续核验与执行' })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: /交付批次 #6/ })).toHaveAttribute('href', '/gitops/deliveries/6')
  })

  it('回退详情区分磁盘核对与运行生效，并链接到对应实例', async () => {
    renderPage('/gitops/rollback/4')
    expect(await screen.findByText('磁盘已核验，待确认生效')).toBeVisible()
    expect(screen.queryByText('已生效')).not.toBeInTheDocument()
    expect(screen.getByText(/目标清单 #3/)).toBeVisible()
    expect(screen.getByText(/重建清单 #5/)).toBeVisible()
    expect(screen.getByRole('link', { name: '查看详情' })).toHaveAttribute('href', '/gitops/deliveries/6?instanceId=7')
    expect(screen.queryByRole('link', { name: /重建清单/ })).not.toBeInTheDocument()
  })

  it('交付成功后仍明确指示待重启步骤', async () => {
    renderPage('/gitops/deliveries/6')
    expect(await screen.findByText(/已核验磁盘内容，尚未确认运行生效/)).toBeVisible()
    expect(await screen.findByText('写入 0 个，未改写 2 个')).toBeVisible()
    expect(screen.getByText('已确认生效 0')).toBeVisible()
    expect(screen.queryByRole('button', { name: '撤管预览' })).not.toBeInTheDocument()
    expect(screen.getByText('发布清单')).toBeVisible()
    expect(screen.queryByText('Manifest')).not.toBeInTheDocument()
    expect(screen.getByText('5')).toBeVisible()
    expect(screen.queryByRole('link', { name: '5' })).not.toBeInTheDocument()
  })

  it('申请人可以从批次返回重建清单', async () => {
    server.use(http.get(API('/gitops/deliveries/6'), () => HttpResponse.json({
      id: 6, createdBy: 1, manifestId: '5', state: 'succeeded', mode: 'approval',
    })))
    renderPage('/gitops/deliveries/6')
    expect(await screen.findByRole('link', { name: '5' })).toHaveAttribute('href', '/gitops/manifests/5')
  })
})
