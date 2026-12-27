import { describe, it, expect, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { PluginManager as PluginView, type PluginManagerProps } from '@/components/views/plugins/PluginManager'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { mockInject } from '@jianmanager/devmock/inject'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { useAuthStore } from '@/stores/auth'
import PluginManager from './PluginManager'

/** 
 * PluginManager 强断言（插件域）：渲染 seed 插件 / 启用禁用切换联动 / 注入 500 显错误态。
 * seed 插件挂在 instanceId=1（见 mocks/handlers/domains/plugin.ts）。
 */
describe('PluginManager（mock 假后端）', () => {
  it('四个目录分别计数，只显示所选目录，标题统计与筛选结果独立', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<PluginManager instanceId={1} />)
    const plugins = await screen.findByRole('tab', { name: /插件\s*2/, selected: true })
    expect(screen.getAllByRole('tab')).toHaveLength(4)
    expect(screen.getByText('启用 2 · 禁用 0')).toBeInTheDocument()
    expect(screen.getByText('2 个文件 · 3.0 MB')).toBeInTheDocument()
    expect(screen.getByText('EssentialsX.jar')).toBeInTheDocument()
    expect(screen.getByText('EssentialsX.jar').closest('tr')).toHaveTextContent('2.21.0')
    expect(screen.getByText('EssentialsX')).toBeInTheDocument()
    expect(screen.queryByText('HighResPack.zip')).not.toBeInTheDocument()
    expect(screen.queryByText('插件市场')).not.toBeInTheDocument()
    expect(screen.queryByTestId('plugin-dropzone')).not.toBeInTheDocument()
    expect(screen.getByText('启禁、删除和覆盖类变更通常需要重启实例后生效。')).toBeInTheDocument()

    const search = screen.getByRole('searchbox')
    await user.type(search, 'enginehub')
    expect(screen.queryByText('EssentialsX.jar')).not.toBeInTheDocument()
    expect(screen.getByText('WorldEdit.jar')).toBeInTheDocument()
    expect(screen.getByText('1 个文件 · 2.0 MB')).toBeInTheDocument()
    expect(plugins).toHaveTextContent('2')
    await user.click(screen.getByRole('combobox', { name: '状态筛选' }))
    await user.click(await screen.findByRole('option', { name: '已禁用' }))
    expect(screen.getByText('没有匹配的文件')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '清除筛选' }))
    expect(screen.getByText('EssentialsX.jar')).toBeInTheDocument()
    await user.type(search, '2.21')
    await user.click(screen.getByRole('tab', { name: /模组\s*1/ }))
    expect(screen.getByRole('searchbox')).toHaveValue('')
    expect(screen.getByText('启用 0 · 禁用 1')).toBeInTheDocument()
    expect(screen.getByText('fabric-api')).toBeInTheDocument()
    await user.click(screen.getByRole('tab', { name: /资源包\s*1/ }))
    expect(screen.getByText('HighResPack.zip')).toBeInTheDocument()
    await user.click(screen.getByRole('tab', { name: /数据包\s*1/ }))
    expect(screen.getByText('SpawnTweaks.zip')).toBeInTheDocument()
  })

  it('禁用写操作 → 该行状态联动（已启用 → 已禁用）', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<PluginManager instanceId={1} />)

    const row = (await screen.findByText('EssentialsX.jar')).closest('tr') as HTMLElement
    expect(within(row).getByText('已启用')).toBeInTheDocument()

    await user.click(within(row).getByRole('button', { name: 'EssentialsX.jar 更多操作' }))
    await user.click(await screen.findByRole('menuitem', { name: '禁用' }))
    const confirm = await screen.findByRole('dialog', { name: '确认禁用文件？' })
    expect(confirm).toHaveTextContent('EssentialsX.jar')
    expect(within(row).getByText('已启用')).toBeInTheDocument()
    await user.click(within(confirm).getByRole('button', { name: '禁用' }))
    await waitFor(() => {
      const after = screen.getByText('EssentialsX.jar').closest('tr') as HTMLElement
      expect(within(after).getByText('已禁用')).toBeInTheDocument()
    })
  })

  it('只在插件目录为有明确匹配且有跳转回调的文件提供配置入口', async () => {
    const user = userEvent.setup()
    const onOpenConfig = vi.fn()
    const plugin = { name: 'Map.jar', dir: 'plugins', enabled: false, size: 128, modTime: 1 }
    const plugins = [plugin, { ...plugin, name: 'Other.jar' }, { ...plugin, dir: 'mods' }]
    const configPaths = new Map([['Map.jar', 'plugins/Map/settings.yml']])
    const props = { instanceId: 1, plugins, configPaths }
    const view = renderWithProviders(<PluginView {...props} />)
    expect(screen.queryByRole('button', { name: /^配置 / })).not.toBeInTheDocument()
    view.rerender(<PluginView {...props} onOpenConfig={onOpenConfig} />)
    expect(screen.getAllByRole('button', { name: /^配置 / })).toHaveLength(1)
    await user.click(screen.getByRole('button', { name: '配置 Map.jar' }))
    expect(onOpenConfig).toHaveBeenCalledWith('plugins/Map/settings.yml')
    await user.click(screen.getByRole('tab', { name: /模组/ }))
    expect(screen.queryByRole('button', { name: /^配置 / })).not.toBeInTheDocument()
  })

  it('取消启用无副作用；删除须输入完整文件名，提交正确目录', async () => {
    const user = userEvent.setup()
    loginMockUser()
    useAuthStore.setState({ role: 1, isAuthenticated: true })
    const onToggle = vi.fn()
    const onDelete = vi.fn()
    const plugin = { name: 'Off.jar', dir: 'mods', enabled: false, size: 128, modTime: 1 }
    renderWithProviders(<PluginView instanceId={1} plugins={[plugin]} onToggle={onToggle} onDelete={onDelete} />)
    await user.click(screen.getByRole('tab', { name: /模组/ }))
    const more = screen.getByRole('button', { name: 'Off.jar 更多操作' })
    await user.click(more)
    await user.click(await screen.findByRole('menuitem', { name: '启用' }))
    await user.click(within(await screen.findByRole('dialog', { name: '确认启用文件？' })).getByRole('button', { name: '取消' }))
    expect(onToggle).not.toHaveBeenCalled()
    await user.click(more)
    await user.click(await screen.findByRole('menuitem', { name: '删除' }))
    const dialog = await screen.findByRole('dialog', { name: '删除插件' })
    const remove = within(dialog).getByRole('button', { name: '删除' })
    expect(remove).toBeDisabled()
    await user.type(within(dialog).getByRole('textbox'), 'Off.jar')
    await user.click(remove)
    expect(onDelete).toHaveBeenCalledWith({ name: 'Off.jar', dir: 'mods' })
  })

  it('空目录可上传，目录决定格式，在途上传显示进度且不会重复提交', async () => {
    const user = userEvent.setup()
    const onUpload = vi.fn<NonNullable<PluginManagerProps['onUpload']>>()
    const onNotify = vi.fn()
    renderWithProviders(<PluginView instanceId={1} plugins={[]} onUpload={onUpload} onNotify={onNotify} />)
    await user.click(screen.getByRole('tab', { name: /资源包\s*0/ }))
    const panel = screen.getByRole('tabpanel')
    expect(panel).toHaveTextContent('该分区暂无文件')
    await user.click(within(panel).getByRole('button', { name: '上传资源包' }))
    const dialog = await screen.findByRole('dialog', { name: '上传文件' })
    expect(dialog).toHaveTextContent('拖入文件上传到资源包（允许 .zip）')
    const dropzone = within(dialog).getByTestId('plugin-dropzone')
    fireEvent.drop(dropzone, { dataTransfer: { files: [new File(['jar'], 'a.jar')] } })
    expect(onUpload).not.toHaveBeenCalled()
    expect(onNotify).toHaveBeenCalledWith('error', '文件类型不匹配，仅允许 .zip')
    await user.click(within(dialog).getByRole('combobox'))
    await user.click(await screen.findByRole('option', { name: /数据包/ }))
    const file = new File(['pack'], 'a.zip')
    await user.upload(dialog.querySelector('input[type=file]')!, file)
    const [request] = onUpload.mock.calls[0]
    expect(request).toMatchObject({ dir: 'datapacks', file, overwrite: false })
    act(() => request.onProgress(2, 4))
    expect(within(dialog).getByRole('status')).toHaveTextContent('上传中 a.zip · 50%')
    fireEvent.drop(dropzone, { dataTransfer: { files: [file] } })
    expect(onUpload).toHaveBeenCalledTimes(1)
    act(() => request.onSettled(false))
    expect(screen.queryByText(/上传中/)).not.toBeInTheDocument()
    expect(within(dialog).getByRole('combobox')).toHaveTextContent('datapacks/')
    await user.upload(dialog.querySelector('input[type=file]')!, file)
    expect(onUpload).toHaveBeenCalledTimes(2)
    act(() => onUpload.mock.calls[1][0].onSettled(true))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.getByRole('tab', { name: /数据包/, selected: true })).toBeInTheDocument()
  })

  it('从制品库批量部署插件到当前实例并显示汇总', async () => {
    const user = userEvent.setup()
    loginMockUser()
    useAuthStore.setState({ role: 1, isAuthenticated: true })
    renderWithProviders(<PluginManager instanceId={1} />)

    await user.click(await screen.findByRole('button', { name: '批量部署' }))
    const dialog = await screen.findByRole('dialog', { name: '插件批量部署' })
    await user.click(await within(dialog).findByRole('checkbox', { name: '选择插件制品 ViaVersion-5.0.1.jar' }))
    await user.type(within(dialog).getByPlaceholderText('搜索实例'), 'survival-1')
    expect(await within(dialog).findByRole('checkbox', { name: '选择目标实例 survival-1' })).toBeChecked()
    await user.click(within(dialog).getByRole('button', { name: '部署到实例' }))
    const confirm = (await screen.findByText('确认批量部署插件？')).closest('[role="dialog"]') as HTMLElement
    await user.click(within(confirm).getByRole('button', { name: '确认部署' }))

    expect(await within(dialog).findByText('成功 1 · 失败 0 · 跳过 0')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => {
      expect(screen.queryByRole('dialog', { name: '插件批量部署' })).not.toBeInTheDocument()
    })
    expect(await screen.findByText('ViaVersion-5.0.1.jar')).toBeInTheDocument()
  })

  it('支持拖拽上传并展示上传进度', async () => {
    let uploaded = false
    server.use(
      http.get(API('/instances/:id/plugins'), () =>
        HttpResponse.json([
          { name: 'EssentialsX.jar', dir: 'plugins', enabled: true, size: 1_048_576, modTime: 1_710_000_000 },
          ...(uploaded
            ? [{ name: 'DropTest.jar', dir: 'plugins', enabled: true, size: 3, modTime: 1_710_400_000 }]
            : []),
        ]),
      ),
      http.post(API('/instances/:id/plugins'), () => {
        uploaded = true
        return HttpResponse.json({ name: 'DropTest.jar', dir: 'plugins', deployed: true }, { status: 201 })
      }),
    )
    loginMockUser()
    renderWithProviders(<PluginManager instanceId={1} />)
    await screen.findByText('EssentialsX.jar')
    await userEvent.click(screen.getByRole('button', { name: '上传插件' }))
    const dropzone = await screen.findByTestId('plugin-dropzone')

    const dropFile = new File(['jar'], 'DropTest.jar', { type: 'application/java-archive' })
    fireEvent.drop(dropzone, {
      dataTransfer: {
        files: [dropFile],
        types: ['Files'],
      },
    })

    expect(await screen.findByText('DropTest.jar')).toBeInTheDocument()
    expect(screen.queryByText(/上传中/)).not.toBeInTheDocument()
  })

  it('同名文件拖拽上传前要求覆盖确认', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<PluginManager instanceId={1} />)
    await screen.findByText('EssentialsX.jar')
    await userEvent.click(screen.getByRole('button', { name: '上传插件' }))
    const dropzone = await screen.findByTestId('plugin-dropzone')

    fireEvent.drop(dropzone, {
      dataTransfer: {
        files: [new File(['jar'], 'EssentialsX.jar', { type: 'application/java-archive' })],
        types: ['Files'],
      },
    })

    const confirm = (await screen.findByText('同名文件已存在')).closest('[role="dialog"]') as HTMLElement
    expect(confirm).toHaveTextContent('EssentialsX.jar')
    await user.click(within(confirm).getByRole('button', { name: '覆盖上传' }))

    await waitFor(() => {
      expect(screen.queryByText('同名文件已存在')).not.toBeInTheDocument()
    })
  })

  it('mock 上传同名文件且未允许覆盖时返回 409', async () => {
    loginMockUser()
    const form = new FormData()
    form.append('dir', 'plugins')
    form.append('file', 'EssentialsX.jar')

    const resp = await fetch('/api/v1/instances/1/plugins', {
      method: 'POST',
      headers: { Authorization: 'Bearer test-access-token' },
      body: form,
    })
    expect(resp.status).toBe(409)
    await expect(resp.json()).resolves.toMatchObject({ error: 'FILE_EXISTS' })
  })

  it('批量部署未打开前不查询实例，输入关键字后只发一次服务端搜索', async () => {
    const user = userEvent.setup()
    loginMockUser()
    useAuthStore.setState({ role: 1, isAuthenticated: true })
    const calls: URL[] = []
    const listener = ({ request }: { request: Request }) => {
      const url = new URL(request.url)
      if (url.pathname === '/api/v1/instances/search') calls.push(url)
    }
    server.events.on('request:start', listener)
    try {
      renderWithProviders(<PluginManager instanceId={1} />)
      await screen.findByText('EssentialsX.jar')
      expect(calls).toHaveLength(0)

      await user.click(screen.getByRole('button', { name: '批量部署' }))
      const dialog = await screen.findByRole('dialog', { name: '插件批量部署' })
      await waitFor(() => expect(calls.some((url) => !url.searchParams.has('q'))).toBe(true))
      const beforeQuery = calls.length
      await user.type(within(dialog).getByPlaceholderText('搜索实例'), 'survival-1')
      await waitFor(() => expect(calls.filter((url) => url.searchParams.get('q') === 'survival-1')).toHaveLength(1), { timeout: 2000 })
      expect(calls.length).toBe(beforeQuery + 1)
    } finally {
      server.events.removeListener('request:start', listener)
    }
  })

  it('批量部署回执展示逐实例与逐插件失败明细', async () => {
    const user = userEvent.setup()
    const asset = { id: 11, filename: 'ViaVersion.jar', name: 'ViaVersion', type: 'plugin', size: 10, version: '1.0' } as never
    const result = {
      total: 2,
      succeeded: 0,
      failed: 2,
      skipped: 0,
      requestedInstances: 2,
      requestedAssets: 1,
      results: [{ id: 2, name: 'survival-1', skipped: false, error: '实例不可达' }],
      items: [{ instanceId: 2, assetId: 11, ok: false, error: 'ViaVersion.jar 已存在' }],
    }
    renderWithProviders(
      <PluginView
        instanceId={1}
        assets={[asset]}
        instances={[{ id: 2, name: 'survival-1', status: 'stopped', role: 'backend' } as never]}
        deployResult={result}
        onBatchDeploy={vi.fn()}
      />,
    )
    await user.click(screen.getByRole('button', { name: '批量部署' }))
    const dialog = await screen.findByRole('dialog', { name: '插件批量部署' })
    const resultPanel = within(dialog).getByTestId('plugin-batch-result')
    const details = within(resultPanel).getAllByRole('listitem')
    expect(details.some((item) => item.textContent?.includes('survival-1') && item.textContent.includes('实例不可达'))).toBe(true)
    expect(details.some((item) => item.textContent?.includes('ViaVersion.jar') && item.textContent.includes('已存在'))).toBe(true)
  })

  it('发现配置结果截断时给出明确提示，长元数据保留完整悬停值', async () => {
    const longAuthor = '作者'.repeat(80)
    const longPlugin = { name: 'Long.jar', dir: 'plugins', enabled: true, size: 1, modTime: 1, version: '1.0', author: longAuthor }
    renderWithProviders(<PluginView instanceId={1} plugins={[longPlugin]} />)
    const row = screen.getByText('Long.jar').closest('tr') as HTMLElement
    expect(within(row).getByTitle(new RegExp(longAuthor.slice(0, 4))).getAttribute('title')).toContain(longAuthor)

    loginMockUser()
    server.use(
      http.get(API('/instances/:id/configs/discover'), () => HttpResponse.json({
        files: [{ path: 'plugins/Essentials/config.yml', format: 'yaml', supported: true }],
        truncated: true,
      })),
    )
    renderWithProviders(<PluginManager instanceId={1} onOpenConfig={vi.fn()} />)
    expect(await screen.findByText('配置发现结果已截断，仅显示部分配置文件')).toBeInTheDocument()
  })

  it('注入 500 → 显示加载失败错误态', async () => {
    mockInject('get', '/instances/:id/plugins', { kind: 'status', status: 500, body: { message: '插件列表加载失败' } })
    loginMockUser()
    renderWithProviders(<PluginManager instanceId={1} />)
    expect(await screen.findByText(/插件列表加载失败|加载失败/)).toBeInTheDocument()
  })
})
