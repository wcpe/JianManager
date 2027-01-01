import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { toast } from 'sonner'
import { API } from '@jianmanager/devmock/api'
import { db } from '@jianmanager/devmock/db'
import { server } from '@jianmanager/devmock/server'
import Workspace from '@/components/console/Workspace'
import i18n from '@/i18n'
import type { AssetInfo } from '@/api/runtimeAssets'
import { ROLE_MEMBER } from '@/lib/shared/roles'
import { loginMockUser, loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'

vi.mock('@/pages/OverviewPage', () => ({ default: () => <h1>首页</h1> }))

const catalogPath = '/runtime-assets/versions'
const assets = db<AssetInfo>('assets')

function openCatalog() {
  loginMockUser()
  const user = userEvent.setup()
  renderWithProviders(<Workspace />, { route: catalogPath })
  return user
}

async function assetRow(name: string) {
  return within((await screen.findByText(name)).closest('tr') as HTMLElement)
}

async function chooseSelect(user: ReturnType<typeof userEvent.setup>, label: string, option: string) {
  await user.click(screen.getByRole('combobox', { name: label }))
  await user.click(await screen.findByRole('option', { name: option }))
}

async function startRegistration(user: ReturnType<typeof userEvent.setup>, name = 'ViaVersion') {
  await user.click((await assetRow(name)).getByRole('button', { name: '登记版本' }))
  const dialog = within(await screen.findByRole('dialog', { name: '登记版本' }))
  await user.type(dialog.getByLabelText('包键'), 'viaversion')
  await user.type(dialog.getByLabelText('来源键'), 'team.local')
  return dialog
}

afterEach(async () => {
  vi.restoreAllMocks()
  await i18n.changeLanguage('zh')
})

describe('服务端制品版本', () => {
  it('从制品库导航，可复制完整摘要，待整理详情保留原标签并区分四类引用', async () => {
    loginMockUser()
    const user = userEvent.setup()
    const references = { legacyRefCount: 7, currentBindings: 3, rollbackBindings: 2, catalogVersions: 0 }
    server.use(http.get(API('/artifact-catalog/assets/1'), () => HttpResponse.json({ assetId: 1, versions: [], references })))
    renderWithProviders(<Workspace />, { route: catalogPath })
    await screen.findByRole('button', { name: '导入制品' })
    expect(window.location.pathname).toBe(catalogPath)
    const row = await assetRow('paper-1.20.4')
    expect(row.getByText('待整理')).toBeVisible()
    expect(row.getByText('原标签 1.20.4-496')).toBeVisible()
    expect(screen.queryByText('lobby-client-config')).not.toBeInTheDocument()
    await user.click(row.getByRole('button', { name: '复制 SHA-256' }))
    expect(await navigator.clipboard.readText()).toBe('a'.repeat(64))
    await user.click(row.getByRole('button', { name: '详情' }))
    const dialog = within(await screen.findByRole('dialog', { name: '制品详情' }))
    expect(await dialog.findByText('尚未登记版本')).toBeVisible()
    expect(dialog.getByText('paper-1.20.4-496.jar')).toBeVisible()
    expect(dialog.getByText('a'.repeat(64))).toBeVisible()
    for (const [label, value] of [['原引用计数', 7], ['当前绑定', 3], ['回滚绑定', 2], ['登记版本数', 0]] as const) {
      expect(dialog.getByText(label).parentElement).toHaveTextContent(String(value))
    }
  })

  it('普通成员看不到入口，深链命中守卫且不请求目录', async () => {
    // 登录工具的默认用户在模拟库中是管理员，需要让随后的有效权限查询也返回普通成员。
    server.use(http.get(API('/auth/me'), () => HttpResponse.json({
      userId: 1, username: 'tester', role: ROLE_MEMBER, roleKey: 'member', isPlatformAdmin: false, nodes: ['node.read'],
    })))
    loginMockUserAs(ROLE_MEMBER)
    const requested = vi.fn()
    server.use(http.get(API('/artifact-catalog'), () => {
      requested()
      return HttpResponse.json({ items: [], total: 0, page: 1, pageSize: 20 })
    }))
    const page = renderWithProviders(<Workspace />, { route: '/runtime-assets' })
    await screen.findByText('paper-1.20.4')
    expect(screen.queryByRole('link', { name: '服务端制品版本' })).not.toBeInTheDocument()
    page.unmount()
    renderWithProviders(<Workspace />, { route: catalogPath })
    await waitFor(() => expect(window.location.pathname).toBe('/'))
    expect(requested).not.toHaveBeenCalled()
  })

  it('翻页和筛选走服务端，改变条件回首页，区分筛选无结果和空库', async () => {
    const core = assets.get(1)!
    for (let i = 1; i <= 22; i++) assets.insert({ ...core, id: i + 10, name: `demo-core-${i}` })
    const user = openCatalog()
    expect(await screen.findByText('共 24 条')).toBeVisible()
    expect(screen.getAllByRole('row')).toHaveLength(21)
    await user.click(screen.getByRole('button', { name: '下一页' }))
    expect(await screen.findByText('2 / 2')).toBeVisible()
    expect(screen.getAllByRole('row')).toHaveLength(5)
    await chooseSelect(user, '制品类型', '插件')
    expect(await screen.findByText('1 / 1')).toBeVisible()
    expect(screen.getByText('ViaVersion')).toBeVisible()
    await chooseSelect(user, '登记状态', '已登记')
    expect(await screen.findByText('没有匹配的制品')).toBeVisible()
    await chooseSelect(user, '登记状态', '待整理')
    await user.type(screen.getByRole('searchbox'), 'paper')
    await waitFor(() => expect(screen.queryByText('ViaVersion')).not.toBeInTheDocument())
    expect(await screen.findByText('没有匹配的制品')).toBeVisible()
    await user.click(screen.getByRole('button', { name: '重置' }))
    expect(await screen.findByText('共 24 条')).toBeVisible()
  })

  it('登记只提交约定字段，允许同一资产登记多个版本，重复登记幂等，按目录引用阻删', async () => {
    const user = openCatalog()
    const errorToast = vi.spyOn(toast, 'error')
    const submitted: unknown[] = []
    const track = async ({ request }: { request: Request }) => {
      if (request.method === 'POST' && new URL(request.url).pathname === '/api/v1/artifact-catalog') {
        submitted.push(await request.clone().json())
      }
    }
    server.events.on('request:start', track)
    try {
      const dialog = await startRegistration(user)
      const version = dialog.getByLabelText('版本')
      expect(version).toHaveValue('5.0.1')
      const submit = dialog.getByRole('button', { name: '确认登记' })
      for (const bad of [' 5', '5 ', '测试', '']) {
        fireEvent.change(version, { target: { value: bad } })
        expect(submit).toBeDisabled()
      }
      fireEvent.change(version, { target: { value: '5.0.1-RC' } })
      fireEvent.change(dialog.getByLabelText('包键'), { target: { value: 'x/y' } })
      expect(submit).toBeDisabled()
      fireEvent.change(dialog.getByLabelText('包键'), { target: { value: 'viaversion' } })
      await user.click(submit)
      expect((await assetRow('5.0.1-RC')).getByText('已登记')).toBeVisible()
      expect(submitted).toEqual([{
        assetId: 2, type: 'plugin', packageKey: 'viaversion', sourceKey: 'team.local', version: '5.0.1-RC', sha256: 'c'.repeat(64),
      }])
      for (const label of ['5.0.1-RC', '5.0.1-rc']) {
        await user.click((await assetRow('ViaVersion')).getByRole('button', { name: '登记版本' }))
        const next = within(await screen.findByRole('dialog'))
        expect(next.getByLabelText('包键')).toHaveValue('viaversion')
        fireEvent.change(next.getByLabelText('版本'), { target: { value: label } })
        await user.click(next.getByRole('button', { name: '确认登记' }))
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      }
      expect(await screen.findByText('5.0.1-rc')).toBeVisible()
      expect(within(screen.getByRole('table')).getAllByText('已登记')).toHaveLength(2)
      await user.click((await assetRow('5.0.1-rc')).getByRole('button', { name: '详情' }))
      const details = within(await screen.findByRole('dialog'))
      expect(await details.findByText('5.0.1-RC')).toBeVisible()
      expect(details.getByText('登记版本数').parentElement).toHaveTextContent('2')
      expect(details.getByText('本地手工登记')).toBeVisible()
      await user.keyboard('{Escape}')
      await user.click(screen.getByRole('link', { name: '返回制品库' }))
      await user.click((await assetRow('ViaVersion')).getByRole('button', { name: '删除' }))
      await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: '删除' }))
      await waitFor(() => expect(errorToast).toHaveBeenCalledWith('资产被 2 处引用，无法删除'))
      expect(assets.get(2)).toBeDefined()
    } finally {
      server.events.removeListener('request:start', track)
    }
  })

  it.each(['core', 'plugin'])('复用导入弹窗上传 %s，刷新待整理项并可登记', async (type) => {
    const user = openCatalog()
    await user.click(await screen.findByRole('button', { name: '导入制品' }))
    const dialog = within(await screen.findByRole('dialog'))
    const typeSelect = dialog.getByRole('combobox', { name: '类型' })
    await user.click(typeSelect)
    expect(await screen.findAllByRole('option')).toHaveLength(2)
    await user.click(screen.getByRole('option', { name: type === 'plugin' ? '插件' : '核心' }))
    await user.type(dialog.getByLabelText('名称（可选）'), 'Synthetic')
    await user.upload(dialog.getByLabelText('文件'), new File([`jar-${type}`], 'synthetic.jar'))
    await user.click(dialog.getByRole('button', { name: '导入制品' }))
    // 导入先按类型刷新，名称防抖生效后才只剩新制品。等最终结果，避免检查已卸载的中间行。
    expect(await screen.findByText('共 1 条')).toBeVisible()
    const row = await assetRow('Synthetic')
    expect(row.getByText('待整理')).toBeVisible()
    expect(row.getByRole('button', { name: '登记版本' })).toBeEnabled()
    // 按类型和摘要去重后只保留一份记录（不同内容各自入库）。文件名在真实浏览器链路
    // 由离线预览验证；jsdom 环境 xhr 序列化会退化文件名，这里按名称与真实摘要断言。
    expect(assets.list((a) => a.type === type).length).toBe(2)
    expect(assets.find((a) => a.name === 'Synthetic')).toMatchObject({ type, sha256: expect.stringMatching(/^[0-9a-f]{64}$/) })
  })

  it.each([
    [409, 'VERSION_CONFLICT', /同一来源下的这个版本已绑定其他内容/],
    [422, 'CHECKSUM_MISMATCH', /摘要不一致/],
    [422, 'ASSET_UNAVAILABLE', /本地文件缺失或存储异常/],
    [422, 'ASSET_TYPE_MISMATCH', /制品类型不匹配/],
    [404, 'ASSET_NOT_FOUND', /资产不存在/],
    [403, 'FORBIDDEN', /仅平台管理员/],
    [400, 'INVALID_REQUEST', /登记信息无效/],
    [500, 'INTERNAL_ERROR', /登记失败/],
  ] as const)('登记错误 %s %s 使用对应文案并保留草稿', async (status, error, message) => {
    server.use(http.post(API('/artifact-catalog'), () => HttpResponse.json({ error }, { status })))
    const user = openCatalog()
    const dialog = await startRegistration(user)
    await user.click(dialog.getByRole('button', { name: '确认登记' }))
    expect(await dialog.findByRole('alert')).toHaveTextContent(message)
    expect(dialog.getByLabelText('来源键')).toHaveValue('team.local')
    expect(dialog.getByLabelText('版本')).toHaveValue('5.0.1')
  })

  it('不可用资产禁用登记且可查看原因，详情报错可重试', async () => {
    assets.update(1, { storageState: 'lost' })
    server.use(http.get(API('/artifact-catalog/assets/1'), () => HttpResponse.json({ error: 'INTERNAL_ERROR' }, { status: 500 }), { once: true }))
    const user = openCatalog()
    const row = await assetRow('paper-1.20.4')
    expect(row.getByText('不可用')).toBeVisible()
    expect(row.getByRole('button', { name: '登记版本' })).toBeDisabled()
    await user.click(row.getByRole('button', { name: '详情' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(/本地文件缺失、存储异常或摘要不一致/)).toBeVisible()
    expect(await dialog.findByRole('alert')).toHaveTextContent('加载制品详情失败')
    await user.click(dialog.getByRole('button', { name: '重试' }))
    expect(await dialog.findByText('尚未登记版本')).toBeVisible()
  })

  it('英文加载失败可重试，空库仍有导入入口', async () => {
    await i18n.changeLanguage('en')
    assets.remove(1)
    assets.remove(2)
    server.use(http.get(API('/artifact-catalog'), () => HttpResponse.json({ error: 'INTERNAL_ERROR' }, { status: 500 }), { once: true }))
    const user = openCatalog()
    expect(await screen.findByRole('alert')).toHaveTextContent('Unable to load server artifacts')
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('No server artifacts')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Import asset' })).toBeEnabled()
  })
})
