import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { loginMockUser, loginMockUserAs } from '@/test/auth'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { usePermissionsStore } from '@/stores/permissions'
import GitOpsDeliveriesPage from './GitOpsDeliveriesPage'

const batch = {
  id: 7,
  uuid: 'batch-uuid',
  manifestId: 'manifest-2026-12-24',
  mode: 'approval',
  state: 'paused',
  approvalId: 12,
  createdBy: 1,
  pauseReason: '健康指标异常',
  createdAt: '2026-12-24T08:00:00Z',
  updatedAt: '2026-12-24T08:10:00Z',
}
const targets = [
  { id: 1, batchId: 7, targetId: 31, state: 'failed', currentStep: 'apply', retryCount: 2, lastError: 'WORKER_UNAVAILABLE', createdAt: batch.createdAt, updatedAt: batch.updatedAt },
  { id: 2, batchId: 7, targetId: 32, state: 'activated', currentStep: '', servingConfirmed: true, expectedDigest: 'a'.repeat(64), appliedDigest: 'a'.repeat(64), retryCount: 0, createdAt: batch.createdAt, updatedAt: batch.updatedAt },
]

function allow(...nodes: string[]) {
  usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, roleKey: 'custom', nodes: new Set(nodes) })
}

function handlers() {
  server.use(
    http.get(API('/gitops/deliveries'), () => HttpResponse.json({ items: [batch], total: 1 })),
    http.get(API('/gitops/deliveries/7'), () => HttpResponse.json(batch)),
    http.get(API('/gitops/deliveries/7/targets'), () => HttpResponse.json({ items: targets, total: 2 })),
    http.get(API('/gitops/deliveries/7/steps'), () => HttpResponse.json({ items: [
      { id: 1, targetId: 1, name: 'apply', state: 'failed', attempt: 2, errorCode: 'WORKER_UNAVAILABLE', error: '节点离线', createdAt: batch.createdAt, updatedAt: batch.updatedAt },
    ] })),
    http.get(API('/gitops/deliveries/7/events'), () => HttpResponse.json({ items: [{ id: 1, type: 'delivery.paused', message: '健康指标异常', createdAt: batch.updatedAt }], nextCursor: null })),
    http.get(API('/approvals/12'), () => HttpResponse.json({ id: 12, status: 'pending', action: 'gitops.delivery.apply', createdAt: batch.createdAt })),
  )
}

describe('GitOps 发布看板', () => {
  beforeEach(() => {
    loginMockUser()
    allow('release.read', 'release.write', 'release.reclaim')
    handlers()
  })

  it('展示批次状态、审批入口和目标/步骤/事件详情', async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    expect(await screen.findByTestId('gitops-delivery-detail')).toBeVisible()
    expect(screen.getByText('manifest-2026-12-24')).toBeVisible()
    const approval = await screen.findByTestId('delivery-approval')
    expect(approval).toHaveTextContent('#12')
    expect(within(approval).getByRole('link')).toHaveAttribute('href', '/approvals?view=mine&ticket=12')
    expect(screen.getByTestId('delivery-pause-reason')).toHaveTextContent('健康指标异常')
    expect(screen.getByText('WORKER_UNAVAILABLE')).toBeVisible()
    expect(screen.getByText('节点离线')).toBeVisible()
    expect(screen.getByTestId('delivery-events')).toHaveTextContent('交付已暂停')
  })

  it('暂停后按 retry_failed 或 skip_failed 恢复，并传递明确语义', async () => {
    let pauseBody: unknown
    let resumeBody: unknown
    server.use(
      http.post(API('/gitops/deliveries/7/pause'), async ({ request }) => { pauseBody = await request.json(); return HttpResponse.json({ ...batch, state: 'paused' }) }),
      http.post(API('/gitops/deliveries/7/resume'), async ({ request }) => { resumeBody = await request.json(); return HttpResponse.json({ ...batch, state: 'applying' }) }),
    )
    const user = userEvent.setup()
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    await user.click(await screen.findByRole('button', { name: '继续发布' }))
    await waitFor(() => expect(resumeBody).toEqual({ mode: 'retry_failed', idempotencyKey: expect.any(String) }))
    // 已暂停状态不会重复显示暂停按钮；暂停动作由独立状态机分支覆盖，此处验证恢复请求语义。
    expect(pauseBody).toBeUndefined()
  })

  it.each([
    { kind: 'runtime_verified', title: '运行值已核验', detail: '代理实测展示上限 60 人' },
    { kind: 'historical_readback', title: '历史已核对', detail: '原任务取消记录保留' },
    { kind: 'superseded', title: '已被后续版本替代', detail: '不追认生效' },
  ])('交付详情展示核对结论 $kind 并保留原始事件', async ({ kind, title, detail }) => {
    const digest = 'a'.repeat(64)
    const verification = {
      kind, checkedAt: '2026-12-24T08:12:00Z', manifestDigest: digest, targetCount: 1, fileCount: 1,
      ...(kind === 'runtime_verified'
        ? { processStartedAt: '2026-12-24T08:11:00Z', generation: 'b'.repeat(64), observedMax: 60 }
        : { evidenceBatches: [9], generation: 'c'.repeat(64) }),
    }
    server.use(
      http.get(API('/gitops/deliveries/7'), () => HttpResponse.json({ ...batch, state: 'succeeded', manifestDigest: digest, verification })),
      http.get(API('/gitops/deliveries/7/targets'), () => HttpResponse.json({
        items: [{ ...targets[0], lastError: undefined, state: kind === 'historical_readback' ? 'activated' : 'readback_ok', currentStep: '', expectedDigest: digest, appliedDigest: digest }], total: 1,
      })),
      http.get(API('/gitops/deliveries/7/steps'), () => HttpResponse.json({ items: [
        { id: 1, targetId: 1, name: 'activate', state: 'skipped', attempt: 1, receipt: 'disk_written_pending_restart:1' },
      ] })),
    )
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    const summary = await screen.findByTestId('delivery-verification')
    expect(summary).toHaveTextContent(title)
    expect(summary).toHaveTextContent(detail)
    expect(await screen.findByTestId('delivery-events')).toBeVisible()
    expect(screen.queryByText(/已核验磁盘内容/)).not.toBeInTheDocument()
    expect(screen.queryByText('仅磁盘核验 1')).not.toBeInTheDocument()
  })

  it('旧激活事件没有运行凭据时不展示已生效', async () => {
    const digest = 'e'.repeat(64)
    server.use(
      http.get(API('/gitops/deliveries/7'), () => HttpResponse.json({ ...batch, state: 'succeeded' })),
      http.get(API('/gitops/deliveries/7/targets'), () => HttpResponse.json({
        items: [{ ...targets[1], servingConfirmed: false, currentStep: '', expectedDigest: digest, appliedDigest: digest }], total: 1,
      })),
      http.get(API('/gitops/deliveries/7/events'), () => HttpResponse.json({
        items: [{ id: 4, kind: 'delivery.target_activated', payload: JSON.stringify({ activation: 'disk_written_pending_restart' }) }],
      })),
    )
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    expect(await screen.findByText('已记录原始激活事件')).toBeVisible()
    expect(await screen.findByText('已确认生效 0')).toBeVisible()
    expect(screen.queryByText('已确认实例生效')).not.toBeInTheDocument()
  })

  it('缺少进程代次时显示结果待核验', async () => {
    const digest = 'd'.repeat(64)
    server.use(
      http.get(API('/gitops/deliveries/7'), () => HttpResponse.json({
        ...batch, state: 'succeeded', manifestDigest: digest,
        verification: { kind: 'runtime_verified', fileCount: 1, targetCount: 1, observedMax: 60, checkedAt: batch.updatedAt, manifestDigest: digest },
      })),
      http.get(API('/gitops/deliveries/7/targets'), () => HttpResponse.json({
        items: [{ ...targets[0], state: 'readback_ok', currentStep: '' }], total: 1,
      })),
    )
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    expect((await screen.findAllByText('结果待核验')).length).toBeGreaterThan(0)
    expect(screen.queryByTestId('delivery-verification')).not.toBeInTheDocument()
  })

  it('读回尚未生效、多文件都不提供单文件撤管入口', async () => {
    server.use(
      http.get(API('/gitops/deliveries/7/targets'), () => HttpResponse.json({ items: [
        { ...targets[0], state: 'readback_ok', currentStep: '', expectedDigest: 'a'.repeat(64), appliedDigest: 'a'.repeat(64) }, { ...targets[1], servingConfirmed: false },
      ], total: 2 })),
      http.get(API('/gitops/deliveries/7/steps'), () => HttpResponse.json({ items: [
        { id: 2, targetId: 2, name: 'activate', state: 'succeeded', attempt: 1, receipt: 'activated:2' },
      ] })),
    )
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    expect(await screen.findByText(/已核验磁盘内容/)).toBeVisible()
    expect(await screen.findByText('运行生效待核验')).toBeVisible()
    expect(screen.getByText('已确认生效 0')).toBeVisible()
    expect(screen.getByText('仅磁盘核验 1')).toBeVisible()
    expect(screen.queryByRole('button', { name: '撤管预览' })).not.toBeInTheDocument()
  })

  it('不符合条件的撤管回执只显示受控原因，不允许确认', async () => {
    server.use(http.post(API('/gitops/reclaims/preview'), () =>
      HttpResponse.json({ previewId: 'preview-x', manifestId: batch.manifestId, targetId: 32,
        eligible: false, reason: 'PRIVATE_DETAIL' }, { status: 422 })))
    const user = userEvent.setup()
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    await user.click(await screen.findByRole('button', { name: '撤管预览' }))
    expect(await screen.findByRole('dialog')).toHaveTextContent('目标不满足撤管条件')
    expect(screen.queryByText('PRIVATE_DETAIL')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '确认撤管' })).not.toBeInTheDocument()
  })

  it('撤管先预览再确认，并阻断不可撤管目标', async () => {
    let confirmed: unknown
    server.use(
      http.post(API('/gitops/reclaims/preview'), async ({ request }) => {
        const body = await request.json() as { targetId: number }
        if (body.targetId === 32) return HttpResponse.json({ previewId: 'preview-1', manifestId: batch.manifestId, targetId: 32, eligible: true })
        return HttpResponse.json({ previewId: 'preview-2', manifestId: batch.manifestId, targetId: 31, eligible: false, reason: '目标不满足撤管条件' }, { status: 422 })
      }),
      http.post(API('/gitops/reclaims'), async ({ request }) => { confirmed = await request.json(); return HttpResponse.json({ status: 'accepted' }, { status: 202 }) }),
    )
    const user = userEvent.setup()
    renderWithProviders(<GitOpsDeliveriesPage />, { route: '/gitops/deliveries?deliveryId=7' })
    const rows = await screen.findAllByRole('row')
    const row = rows.find((candidate) => within(candidate).queryByText('#32'))
    expect(row).toBeDefined()
    const reclaimableRow = row!
    expect(await within(reclaimableRow).findByRole('button', { name: '撤管预览' })).toBeEnabled()
    await user.click(within(reclaimableRow).getByRole('button', { name: '撤管预览' }))
    await user.click(screen.getByRole('button', { name: '确认撤管' }))
    await waitFor(() => expect(confirmed).toEqual({ previewId: 'preview-1', confirm: 'confirm', idempotencyKey: expect.any(String) }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    const failedRow = (await screen.findAllByRole('row')).find((candidate) => within(candidate).queryByText('#31'))
    expect(failedRow).toBeDefined()
    expect(within(failedRow!).queryByRole('button', { name: '撤管预览' })).not.toBeInTheDocument()
  })
})
