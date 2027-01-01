import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { db } from '@jianmanager/devmock/db'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { selectValueLike } from '@/test/select-like'
import type { AssetInfo } from '@/api/runtimeAssets'
import ArtifactCatalogPage from './ArtifactCatalogPage'
import RuntimeAssetsPage from './RuntimeAssetsPage'

async function openRegistered() {
  loginMockUser()
  const user = userEvent.setup()
  const entry = { id: 37, type: 'plugin', packageKey: 'example', sourceKey: 'local', version: '5.0.1', assetId: 2,
    sha256: 'c'.repeat(64), createdAt: '2026-01-01T00:00:00Z' }
  db<typeof entry>('artifactCatalogVersions').insert(entry)
  renderWithProviders(<ArtifactCatalogPage />)
  await user.click(await screen.findByRole('button', { name: 'ViaVersion' }))
  const dialog = within(await screen.findByRole('dialog', { name: '制品详情' }))
  await dialog.findByText('本地手工登记')
  return { user, dialog }
}

describe('制品库详情与节点回执', () => {
  it('制品详情只显示文件摘要，版本入口保留类型和资产名', async () => {
    loginMockUser()
    const user = userEvent.setup()
    renderWithProviders(<RuntimeAssetsPage />)
    await user.click(await screen.findByRole('button', { name: 'ViaVersion' }))
    const detail = within(await screen.findByRole('dialog'))
    expect(detail.getByText('c'.repeat(64))).toBeVisible()
    expect(detail.getByRole('link', { name: '查看服务端版本' })).toHaveAttribute('href', '/runtime-assets/versions')
    await user.keyboard('{Escape}')
    await selectValueLike(user, screen.getByRole('combobox', { name: '筛选存储状态' }), 'lost')
    expect(screen.getByText('lost-client-pack')).toBeVisible()
    expect(screen.queryByText('ViaVersion')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '重置' }))
    expect(screen.getByText('ViaVersion')).toBeVisible()
  })

  it('分页后换筛选条件从首页查找，清空筛选恢复首屏', async () => {
    loginMockUser()
    const assets = db<AssetInfo>('assets')
    const source = assets.get(1)!
    for (let i = 0; i < 23; i++) assets.insert({ ...source, id: i + 100, name: 'Sample ' + i })
    const user = userEvent.setup()
    renderWithProviders(<RuntimeAssetsPage />)
    const table = within(await screen.findByRole('table', { name: '制品文件' }))
    expect(table.getAllByRole('row')).toHaveLength(21)
    await user.click(screen.getByRole('button', { name: '下一页' }))
    expect(table.getAllByRole('row').length).toBeLessThan(21)
    await user.click(screen.getByRole('button', { name: '插件' }))
    expect(table.getByText('ViaVersion')).toBeVisible()
    await user.click(screen.getByRole('button', { name: '重置' }))
    expect(table.getAllByRole('row')).toHaveLength(21)
  })

  it('只展示待整理核心的登记提示，不发起分发或运行查验', async () => {
    loginMockUser()
    const user = userEvent.setup()
    renderWithProviders(<ArtifactCatalogPage />)
    await user.click(await screen.findByRole('button', { name: 'paper-1.20.4' }))
    const dialog = within(await screen.findByRole('dialog'))
    await user.click(await dialog.findByRole('tab', { name: '节点缓存' }))
    expect(dialog.getByText(/请先登记可用版本/)).toBeVisible()
    expect(dialog.queryByRole('button', { name: '分发到缓存' })).not.toBeInTheDocument()
    expect(dialog.queryByRole('tab', { name: '运行查验' })).not.toBeInTheDocument()
  })

  it('已登记条目明确选择在线节点才分发，成功只代表缓存', async () => {
    const { user, dialog } = await openRegistered()
    expect(dialog.getByRole('link', { name: '查看发布清单' })).toHaveAttribute('href', '/gitops/manifests')
    await user.click(dialog.getByRole('tab', { name: '节点缓存' }))
    const send = dialog.getByRole('button', { name: '分发到缓存' })
    expect(send).toBeDisabled()
    const node = dialog.getByRole('combobox', { name: '选择节点' })
    await waitFor(() => expect(node).toBeEnabled())
    await selectValueLike(user, node, '1')
    await user.click(send)
    expect(await dialog.findByText('节点已确认缓存，摘要一致')).toBeVisible()
    expect(dialog.getByText(/仅更新节点缓存/)).toBeVisible()
    expect(send).toBeDisabled()
  })

  it('节点回执摘要不符时不报成功，隐藏后端原文', async () => {
    server.use(http.post(API('/artifact-catalog/versions/:id/distribute'), ({ params }) => HttpResponse.json({
      versionId: Number(params.id), nodeId: 1, size: 3211264, sha256: 'd'.repeat(64), message: 'do-not-display',
    })))
    const { user, dialog } = await openRegistered()
    await user.click(dialog.getByRole('tab', { name: '节点缓存' }))
    const node = dialog.getByRole('combobox', { name: '选择节点' })
    await waitFor(() => expect(node).toBeEnabled())
    await selectValueLike(user, node, '1')
    await user.click(dialog.getByRole('button', { name: '分发到缓存' }))
    expect(await dialog.findByRole('alert')).toHaveTextContent('未取得一致的缓存回执')
    expect(dialog.queryByText(/do-not-display/)).not.toBeInTheDocument()
  })

  it('按实例查询探针清单，识别禁用和版本差异，失败后清除旧结果', async () => {
    const { user, dialog } = await openRegistered()
    await user.click(dialog.getByRole('tab', { name: '运行查验' }))
    const check = dialog.getByRole('button', { name: '查询运行版本' })
    expect(check).toBeDisabled()
    await user.click(dialog.getByLabelText('选择实例'))
    const search = await screen.findByPlaceholderText('搜索或输入…')
    await user.type(search, 'survival-1')
    await user.click(await screen.findByRole('button', { name: 'survival-1' }))
    await user.click(check)
    expect(await dialog.findByText('已启用')).toBeVisible()
    expect(dialog.getByText(/版本文字相同/)).toBeVisible()
    expect(dialog.getByText(/还需核验实际加载文件/)).toBeVisible()
    await selectValueLike(user, dialog.getByLabelText('选择探针上报的插件'), 'ExampleTools')
    expect(dialog.getByText('未启用')).toBeVisible()
    expect(dialog.getByText(/版本文字不同/)).toBeVisible()
    server.use(http.get(API('/instances/:id/plugins/runtime'), () => HttpResponse.json({
      instanceId: 8, pid: 100, available: true, plugins: [{ name: 'other', version: 'private', enabled: true }],
    })))
    await user.click(check)
    expect(await dialog.findByRole('alert')).toHaveTextContent('未取得当前进程的插件清单')
    expect(dialog.queryByText('未启用')).not.toBeInTheDocument()
    expect(dialog.queryByText(/private/)).not.toBeInTheDocument()
  })
})
