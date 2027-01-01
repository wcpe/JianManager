import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { renderWithProviders } from '@/test/render'
import { usePermissionsStore } from '@/stores/permissions'
import { useAuthStore } from '@/stores/auth'
import { ROLE_PLATFORM_ADMIN } from '@/lib/shared/roles'
import { loginMockUserAs } from '@/test/auth'
import GitOpsGuidePage from './GitOpsGuidePage'
import GitOpsFleetPage from './GitOpsFleetPage'

const root = (path: string) => API('/gitops/desk/' + path)
const plane = { role: 'development', secureWorker: true, trusted: false }
const node = { id: 3, status: 1, name: 'Worker A', tunnelConnected: true, maintenance: false }
const target = { id: 22, name: 'test-b', nodeId: 3, tags: ['environment:test', 'namespace:test'], status: 'RUNNING' }
const facts = { instanceId: 22, nodeId: 3, environment: 'test', configured: true, inScope: true, source: 'a'.repeat(40), snapshotId: 9, managed: 2, checked: 1 }
const click = async (name: RegExp) => userEvent.click(await screen.findByRole('button', { name }))
describe('接入向导和分批发布', () => {
  beforeEach(() => {
    localStorage.clear()
    loginMockUserAs(ROLE_PLATFORM_ADMIN)
    usePermissionsStore.setState({ loaded: true, isPlatformAdmin: true })
    server.use(
      http.get(root('deployment'), () => HttpResponse.json(plane)),
      http.get(API('/nodes'), () => HttpResponse.json([node])),
      http.get(API('/instances/22'), () => HttpResponse.json(target)),
      http.get(API('/instances/search'), () => HttpResponse.json({ items: [target], total: 1 })),
      http.get(root('guide/22'), () => HttpResponse.json(facts)),
    )
  })
  it('TLS 引导只提供交互式注册命令，凭据不进入命令或页面正文', async () => {
    const user = userEvent.setup()
    const secret = crypto.randomUUID()
    server.use(
      http.post(API('/nodes/enroll-token'), () => HttpResponse.json({ workerTLS: true, token: secret,
        controlPlaneGrpc: 'panel.example.invalid', nodeName: 'edge', expiresAt: new Date(Date.now() + 60000).toISOString() }, {status: 201})),
      http.get(API('/nodes/enroll-tokens'), () => HttpResponse.json([])),
    )
    renderWithProviders(<GitOpsGuidePage />, { route: '/gitops/guide?mode=external' })
    await click(/添加节点并查看安装步骤/)
    await click(/生成一次性接入凭据/)
    const dialog = await screen.findByRole('dialog', {name: '安装并连接受信任的 Worker'})
    expect(dialog).toHaveTextContent('--grpc-tls')
    expect(dialog).not.toHaveTextContent('--token')
    expect(dialog).not.toHaveTextContent(secret)
    await user.click(screen.getByRole('checkbox', { name: /私有 CA/ }))
    expect(dialog).toHaveTextContent('--grpc-tls-ca-file panel-ca.pem')
    expect(dialog).not.toHaveTextContent(secret)
  })
  it('第二台主机必须另选节点，不能复用第一台的进度', async () => {
    const user = userEvent.setup()
    renderWithProviders(<GitOpsGuidePage />, { route: '/gitops/guide?mode=external' })
    await user.click(await screen.findByRole('combobox'))
    await user.click(await screen.findByRole('option', { name: /Worker A/ }))
    expect(await screen.findByRole('button', { name: /继续 · 选择/ })).toBeEnabled()
    await user.click(screen.getByRole('link', { name: '外部服务器 B' }))
    await user.click(await screen.findByRole('combobox'))
    expect(await screen.findByRole('option', { name: /Worker A/ })).toHaveAttribute('aria-disabled', 'true')
    await user.keyboard('{Escape}')
    expect(screen.getByRole('button', { name: /继续 · 选择/ })).toBeDisabled()
    expect(localStorage.getItem('jm-guide-v1-' + useAuthStore.getState().claimsUserId + '-development-a')).not.toContain('Worker A')
  })
  it('停服代理补齐平台时沿用当前环境，演练路由不显示正式接管', async () => {
    const owner = useAuthStore.getState().claimsUserId
    localStorage.setItem('jm-guide-v1-' + owner + '-development-start', JSON.stringify({ id: 22, node: 0, step: 0, batch: 0 }))
    server.use(
      http.get(API('/instances/22'), () => HttpResponse.json({ ...target, role: 'proxy', status: 'STOPPED', tags: ['environment:dev', 'namespace:dev'] })),
      http.get(root('guide/22'), () => HttpResponse.json({ ...facts, environment: 'dev', configured: false })),
    )
    renderWithProviders(<GitOpsGuidePage />, { route: '/gitops/guide' })
    const env = await screen.findByRole('combobox', { name: '环境' })
    expect(env).toBeDisabled()
    expect(env).toHaveTextContent('dev')
    expect(screen.getByRole('button', { name: /确认绑定/ })).toBeDisabled()
    server.use(http.get(root('guide/22'), () => HttpResponse.json({ ...facts, environment: 'prod', inScope: false, configured: false })))
    await click(/^重新检查$/)
    await waitFor(() => expect(screen.queryByRole('button', { name: /确认绑定/ })).not.toBeInTheDocument())
  })

  it('恢复向导时按服务端重新核对，漂移阻断后续步骤', async () => {
    const owner = useAuthStore.getState().claimsUserId
    localStorage.setItem('jm-guide-v1-' + owner + '-development-start', JSON.stringify({ id: 22, node: 0, step: 6, batch: 0 }))
    renderWithProviders(<GitOpsGuidePage />, { route: '/gitops/guide' })
    expect(await screen.findByText(/与当前来源一致 1/)).toBeVisible()
    expect(screen.getByRole('button', { name: /继续 · 发布到 test/ })).toBeDisabled()
    server.use(http.get(root('guide/22'), () => HttpResponse.json({ ...facts, checked: 2 })))
    await click(/^重新检查$/)
    expect(await screen.findByText('6. 发布到 test')).toBeVisible()
  })
  it('目标名称、批次摘要和已完成数量构成执行确认', async () => {
    const user = userEvent.setup()
    const write = vi.fn()
    const w = { id: 5, digest: 'c'.repeat(64), ownerId: useAuthStore.getState().claimsUserId, kind: 'test', environment: 'test', position: 1,
      state: 'paused', size: 2, confirmation: 'test-b', orders: [{ id: 1, instanceName: 'test-a', state: 'verified' }, { id: 2, instanceName: 'test-b', state: 'ready' }] }
    server.use(http.get(root('waves/5'), () => HttpResponse.json(w)), http.post(root('waves/5/next'), async ({ request }) => {
      write(await request.json())
      return HttpResponse.json({ ...w, position: 2, state: 'verified' })
    }))
    renderWithProviders(<GitOpsFleetPage />, { route: '/gitops/fleet?wave=5' })
    const execute = await screen.findByRole('button', { name: '确认继续下一批' })
    const input = screen.getAllByRole('textbox')[0]!
    await user.type(input, 'test-a')
    expect(execute).toBeDisabled()
    await user.clear(input)
    await user.type(input, 'test-b')
    await user.click(execute)
    await waitFor(() => expect(write).toHaveBeenCalledWith({ digest: w.digest, position: 1, confirmation: 'test-b' }))
  })
})
