import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import Workspace from '@/components/console/Workspace'
import { releasePreviewHandlers } from '@/components/devtools/gitOpsReleaseMock'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { flushAuthDynamicImports } from '@/stores/auth'
import { loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'

const lock = { jarLockId: 'a'.repeat(64), jarLockDigest: 'b'.repeat(64) }
const jar = { ...lock, targetId: 7, plugin: 'Example', version: '2.1', sha256: 'c'.repeat(64) }
const target = { id: 11, batchId: 6, targetId: 7, state: 'activated', expectedDigest: 'd'.repeat(64), appliedDigest: 'd'.repeat(64) }
const receipt = { ...jar, state: 'activated', generation: '1'.repeat(64), configDigest: target.expectedDigest }
const batch = { ...lock, id: 6, uuid: 'demo', createdBy: 2, state: 'succeeded', manifestId: '3', jarPlugin: jar.plugin,
  jarVersion: jar.version, jarSha256: jar.sha256, mode: 'approval', createdAt: '2030-01-01', updatedAt: '2030-01-01' }
const candidate = { ...lock, environment: 'test', manifestId: 3, historyDeliveryId: 6, targetIds: [7], available: true }

function render(route: string) {
  renderWithProviders(<Workspace />, { route })
  return userEvent.setup()
}

function velocity() {
  server.use(
    http.get(API('/gitops/manifests/3/items'), () => HttpResponse.json({
      items: [{ id: 1, kind: 'config', targetId: 7, path: 'velocity.toml', digest: target.expectedDigest }], total: 1,
    })),
    http.get(API('/gitops/manifests/3/jar-options'), () => HttpResponse.json({
      items: [jar, { ...jar, version: '3.0', jarLockId: 'e'.repeat(64) }, { ...jar, targetId: 11, version: 'other' }],
    })),
  )
}

describe('配置与 JAR 联动', () => {
  beforeEach(async () => {
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    await flushAuthDynamicImports()
    server.use(...releasePreviewHandlers)
  })

  it('单目标 Velocity 关联同一把锁，切换版本时重置启停确认', async () => {
    velocity()
    let body: unknown
    server.use(http.post(API('/gitops/deliveries'), async ({ request }) => {
      body = await request.json()
      return HttpResponse.json({ ...batch, state: 'awaiting_approval' })
    }))
    const user = render('/gitops/manifests/3')
    await user.click(await screen.findByRole('button', { name: '申请交付' }, { timeout: 6000 }))
    const dialog = within(await screen.findByRole('dialog'))
    const submit = dialog.getByRole('button', { name: '提交申请' })
    await user.click(dialog.getByTestId('delivery-jar-select'))
    expect(screen.queryByRole('option', { name: /other/ })).not.toBeInTheDocument()
    await user.click(await screen.findByRole('option', { name: /3\.0/ }))
    expect(submit).toBeDisabled()
    await user.click(dialog.getByTestId('delivery-restart-consent'))
    expect(submit).toBeEnabled()
    await user.click(dialog.getByTestId('delivery-jar-select'))
    await user.click(await screen.findByRole('option', { name: /2\.1/ }))
    expect(body).toBeUndefined()
    expect(submit).toBeDisabled()
    await user.click(dialog.getByTestId('delivery-restart-consent'))
    await user.click(submit)
    await waitFor(() => expect(body).toEqual({ ...lock, manifestId: '3', targetIds: [7], mode: 'approval', idempotencyKey: expect.any(String) }))
  })

  it('后端配置清单可选择插件，默认不勾选重启', async () => {
    server.use(http.get(API('/gitops/manifests/3/jar-options'), () => HttpResponse.json({ items: [jar] })))
    const user = render('/gitops/manifests/3')
    await user.click(await screen.findByRole('button', { name: '申请交付' }))
    const dialog = within(await screen.findByRole('dialog'))
    await user.click(await dialog.findByTestId('delivery-jar-select'))
    await user.click(await screen.findByRole('option', { name: /2\.1/ }))
    expect(dialog.getByRole('button', { name: '提交申请' })).toBeDisabled()
  })

  it('不支持的配置不请求制品锁', async () => {
    server.use(http.get(API('/gitops/manifests/3/items'), () => HttpResponse.json({
      items: [{ id: 1, kind: 'config', targetId: 7, path: 'config/other.yml', digest: target.expectedDigest }], total: 1,
    })))
    const load = vi.fn(() => HttpResponse.json({ items: [jar] }))
    server.use(http.get(API('/gitops/manifests/3/jar-options'), load))
    const user = render('/gitops/manifests/3')
    await user.click(await screen.findByRole('button', { name: '申请交付' }))
    expect(await screen.findByRole('dialog')).toBeVisible()
    expect(screen.queryByTestId('delivery-jar-select')).not.toBeInTheDocument()
    expect(load).not.toHaveBeenCalled()
  })

  it('联合回退只传历史批次与目标，不允许手填新锁', async () => {
    let body: unknown
    server.use(
      http.get(API('/gitops/rollback-candidates'), () => HttpResponse.json({ items: [candidate], total: 1 })),
      http.post(API('/gitops/rollbacks'), async ({ request }) => {
        body = await request.json()
        return HttpResponse.json({ id: 4 })
      }),
    )
    const user = render('/gitops/rollback?environment=test')
    await user.click(await screen.findByRole('button', { name: '申请回退' }))
    const dialog = within(await screen.findByRole('dialog'))
    const submit = dialog.getByRole('button', { name: '提交申请' })
    expect(dialog.getByText(/历史批次 #6/)).toBeVisible()
    await user.click(dialog.getByRole('checkbox', { name: /#7/ }))
    expect(submit).toBeDisabled()
    await user.click(dialog.getByTestId('delivery-restart-consent'))
    await user.click(submit)
    await waitFor(() => expect(body).toEqual({ environment: 'test', historyDeliveryId: 6,
      targetIds: [7], targetManifestId: 3, idempotencyKey: expect.any(String) }))
  })

  it('损坏的历史制品锁不能降级为配置回退', async () => {
    server.use(http.get(API('/gitops/rollback-candidates'), () =>
      HttpResponse.json({ items: [{ ...candidate, jarLockDigest: undefined }], total: 1 })))
    render('/gitops/rollback?environment=test')
    expect(await screen.findByText(/历史批次 #6/)).toBeVisible()
    expect(screen.queryByRole('button', { name: '申请回退' })).not.toBeInTheDocument()
  })

  it.each(['paper', 'folia', 'disabled', 'wrong-version', 'missing-start'])('后端运行回执 %s', async scenario => {
    const valid = scenario === 'paper' || scenario === 'folia'
    const runtime = { platform: valid ? scenario : 'paper', enabled: scenario !== 'disabled', plugin: 'Example',
      version: scenario === 'wrong-version' ? '2.0' : '2.1', observedMax: 24, motdVerified: true,
      processStartedAt: scenario === 'missing-start' ? undefined : '2030-01-01T01:00:00Z', checkedAt: '2030-01-01T01:01:00Z' }
    server.use(
      http.get(API('/gitops/deliveries/6'), () => HttpResponse.json({ ...batch, jarReceipt: JSON.stringify({ ...receipt, runtime }) })),
      http.get(API('/gitops/deliveries/6/targets'), () => HttpResponse.json({ items: [target], total: 1 })),
      http.get(API('/gitops/deliveries/6/steps'), () => HttpResponse.json({
        items: [{ id: 1, name: 'activate', state: 'succeeded', receipt: 'activated:2', targetId: 11, attempt: 1 }],
      })),
    )
    render('/gitops/deliveries/6')
    expect(await screen.findByText('已确认生效 ' + (valid ? 1 : 0))).toBeVisible()
    if (valid) {
      const proof = await screen.findByTestId('plugin-runtime')
      expect(proof).toHaveTextContent('探针确认插件已启用 · Example · 2.1')
      expect(proof).toHaveTextContent(scenario === 'paper' ? 'Paper 实测人数上限 24 人' : 'Folia 实测人数上限 24 人')
      expect(proof).toHaveTextContent('服务器公告已核对')
    } else expect(screen.queryByTestId('jar-activated')).not.toBeInTheDocument()
  })

  it.each([true, false])('生效要求独立配置读回和完整运行回执 %s', async valid => {
    server.use(
      http.get(API('/gitops/deliveries/6'), () => HttpResponse.json({ ...batch, jarReceipt: valid ? JSON.stringify(receipt) : 'invalid-private' })),
      http.get(API('/gitops/deliveries/6/targets'), () => HttpResponse.json({ items: [target], total: 1 })),
      http.get(API('/gitops/deliveries/6/steps'), () => HttpResponse.json({
        items: [{ id: 1, name: 'activate', state: 'succeeded', receipt: 'activated:2', targetId: 11, attempt: 1 }],
      })),
    )
    render('/gitops/deliveries/6')
    expect(await screen.findByText('已确认生效 ' + (valid ? 1 : 0))).toBeVisible()
    expect(!!screen.queryByTestId('jar-activated')).toBe(valid)
    expect(screen.queryByText('invalid-private')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '撤管预览' })).not.toBeInTheDocument()
    if (!valid) expect(screen.queryByText('已生效')).not.toBeInTheDocument()
  })

  it.each([true, false])('回退单复核实际交付批次的制品锁和运行回执 %s', async valid => {
    server.use(
      http.get(API('/gitops/rollbacks/4'), () => HttpResponse.json({
        ...lock, id: 4, createdBy: 2, approvedBy: 1, environment: 'test', state: 'succeeded', targetIds: [7],
        approvalState: 'approved', historyDeliveryId: 2, targetManifestId: 1, replayManifestId: 3, deliveryId: 6,
      })),
      http.get(API('/gitops/rollbacks/4/targets'), () => HttpResponse.json({
        items: [{ id: 2, instanceId: 7, state: 'succeeded', reason: 'activated' }], total: 1,
      })),
      http.get(API('/gitops/deliveries/6'), () => HttpResponse.json({
        ...batch, mode: 'auto', approvalId: 9, jarReceipt: JSON.stringify(valid ? receipt : { ...receipt, generation: '' }),
      })),
      http.get(API('/gitops/deliveries/6/targets'), () => HttpResponse.json({ items: [target], total: 1 })),
    )
    render('/gitops/rollback/4')
    expect(await screen.findByRole('link', { name: '核对历史运行回执' })).toHaveAttribute('href', '/gitops/deliveries/2')
    if (valid) {
      expect(await screen.findByTestId('jar-activated')).toBeVisible()
      expect(screen.getByText('已确认生效 1')).toBeVisible()
    } else {
      expect(await screen.findByText(/目标版本 · Example/)).toBeVisible()
      expect(screen.queryByText('已生效')).not.toBeInTheDocument()
      expect(screen.getByText('已确认生效 0')).toBeVisible()
    }
  })

  it.each([true, false])('本人交付申请保留撤回，按服务端复核能力展示批准 %s', async enabled => {
    const write = vi.fn(() => HttpResponse.json({}))
    server.use(
      http.get(API('/approvals/own/12'), () => HttpResponse.json({
        id: 12, applicantUserId: 1, action: 'gitops.delivery.apply', targetType: 'delivery_batch',
        targetId: '6', status: 'pending', createdAt: batch.createdAt, expiresAt: batch.createdAt,
        canSelfReview: enabled, delivery: { ...jar, targetIds: [7], manifestId: '3' },
      })),
      http.post(API('/approvals/12/approve'), write),
    )
    const user = render('/approvals?view=mine&ticket=12')
    expect(await screen.findByRole('button', { name: '撤回' })).toBeVisible()
    const approve = screen.queryByRole('button', { name: '批准' })
    expect(!!approve).toBe(enabled)
    if (!approve) return
    await user.click(approve)
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(/平台管理员身份复核自己的申请/)).toBeVisible()
    expect(write).not.toHaveBeenCalled()
    await user.click(dialog.getByRole('button', { name: '批准' }))
    await waitFor(() => expect(write).toHaveBeenCalledTimes(1))
  })

  it.each([true, false])('审批对话框展示交付范围并拦截缺少投影的交付单 %s', async valid => {
    const write = vi.fn(() => HttpResponse.json({}))
    server.use(
      http.get(API('/approvals/12'), () => HttpResponse.json({
        id: 12, applicantUserId: 2, action: 'gitops.delivery.apply', targetType: 'delivery_batch',
        targetId: '6', status: 'pending', createdAt: batch.createdAt, expiresAt: batch.createdAt,
        payloadFrozen: 'private-detail', evidence: 'private-detail',
        delivery: valid ? { ...jar, targetIds: [7], manifestId: '3' } : undefined,
      })),
      http.post(API('/approvals/12/approve'), write),
    )
    const user = render('/approvals?view=all&ticket=12')
    await user.click(await screen.findByRole('button', { name: '批准' }))
    const dialog = within(await screen.findByRole('dialog'))
    const submit = dialog.getByRole('button', { name: '批准' })
    expect(screen.queryByText('private-detail')).not.toBeInTheDocument()
    expect(write).not.toHaveBeenCalled()
    if (valid) {
      expect(dialog.getByText('交付批次 #6 · 发布清单 #3')).toBeVisible()
      expect(dialog.getByText('Example · 2.1')).toBeVisible()
      expect(dialog.getByText(/会停止所选 test 实例/)).toBeVisible()
      await user.click(submit)
      await waitFor(() => expect(write).toHaveBeenCalledTimes(1))
    } else expect(submit).toBeDisabled()
  })
})
