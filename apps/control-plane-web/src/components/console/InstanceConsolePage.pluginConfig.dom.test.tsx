import { useState } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { queryClient } from '@/lib/shared/query-client'
import { flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'
import WorkspaceCardBody from './WorkspaceCardBody'

// 只替换编辑器，保留页签、插件列表、配置选择与请求缓存的实际接线。
vi.mock('@/components/config-explorer/ConfigFileEditor', () => ({
  default: ({ instanceId, path }: { instanceId: number; path: string }) => (
    <div data-testid="editor-target">{instanceId}:{path}</div>
  ),
}))

const pluginPath = 'plugins/EssentialsX/config.yml'
const discover = vi.fn(() => HttpResponse.json({
  files: ['server.properties', pluginPath, 'plugins/WorldEditExtra/config.yml'].map((path) => ({
    path, format: 'yaml', supported: false,
  })),
  truncated: false,
}))

function InstanceSwitcher() {
  const [id, setId] = useState(1)
  return (
    <>
      <button onClick={() => setId(2)}>切到第二台实例</button>
      <InstanceConsolePage instanceId={id} />
    </>
  )
}

describe('实例插件配置入口', () => {
  beforeEach(async () => {
    localStorage.clear()
    loginMockUser()
    // 先等登录后的权限刷新，避免其覆盖用例设置的只读范围。
    await flushAuthDynamicImports()
    discover.mockClear()
    server.use(http.get(API('/instances/:id/configs/discover'), () => discover()))
  })

  it('复用发现结果，仅精确匹配的插件跳转；保活后可再次打开相同路径，不向另一实例传递请求', async () => {
    const user = userEvent.setup()
    // 与应用使用相同的查询新鲜期，避免测试环境默认每次挂载都刷新。
    const client = new QueryClient({ defaultOptions: queryClient.getDefaultOptions() })
    renderWithProviders(
      <QueryClientProvider client={client}><InstanceSwitcher /></QueryClientProvider>,
      { route: '/instances/1?tab=plugins&keep=1' },
    )
    const open = await screen.findByRole('button', { name: '配置 EssentialsX.jar' })
    // 实例页面板自身已带边框，不应再套画布卡片或内边距。
    expect(open.closest('[data-slot="panel"]')?.parentElement).toHaveAttribute('id', 'instance-tabpanel-plugins')
    expect(screen.getByText('WorldEdit.jar')).toBeVisible()
    expect(screen.queryByRole('button', { name: '配置 WorldEdit.jar' })).toBeNull()
    await user.click(open)
    await waitFor(() => expect(screen.getByTestId('editor-target')).toHaveTextContent(`1:${pluginPath}`))
    expect(window.location.search).toBe('?tab=config&keep=1')

    await user.click(screen.getByRole('button', { name: 'server.properties' }))
    await waitFor(() => expect(screen.getByTestId('editor-target')).toHaveTextContent('1:server.properties'))
    // 普通切换不能重复消费上一次的定位请求，只有再次点击配置入口才重新定位。
    await user.click(screen.getByRole('tab', { name: '插件' }))
    await user.click(screen.getByRole('tab', { name: '配置' }))
    expect(screen.getByTestId('editor-target')).toHaveTextContent('1:server.properties')
    await user.click(screen.getByRole('tab', { name: '插件' }))
    await user.click(await screen.findByRole('button', { name: '配置 EssentialsX.jar' }))
    await waitFor(() => expect(screen.getByTestId('editor-target')).toHaveTextContent(`1:${pluginPath}`))
    expect(discover).toHaveBeenCalledTimes(1)

    await user.click(screen.getByRole('button', { name: '切到第二台实例' }))
    await waitFor(() => expect(screen.getByTestId('editor-target')).toHaveTextContent('2:server.properties'))
  })

  it('发现清单截断时不把局部唯一当作明确匹配', async () => {
    const client = new QueryClient({ defaultOptions: queryClient.getDefaultOptions() })
    client.setQueryData(['configs', 1, 'discover'], {
      files: [{ path: pluginPath, format: 'yaml', supported: false }], truncated: true,
    })
    renderWithProviders(
      <QueryClientProvider client={client}><InstanceConsolePage instanceId={1} /></QueryClientProvider>,
      { route: '/instances/1?tab=plugins' },
    )
    expect(await screen.findByText('EssentialsX.jar')).toBeVisible()
    expect(screen.queryByRole('button', { name: '配置 EssentialsX.jar' })).toBeNull()
  })

  it.each(['画布', '没有文件读取权限', '没有配置能力'])('%s 不额外递归发现配置', async (mode) => {
    if (mode === '没有文件读取权限') {
      usePermissionsStore.setState({ nodes: new Set(['instance.read']), isPlatformAdmin: false })
    }
    if (mode === '没有配置能力') {
      server.use(http.get(API('/instances/1'), () => HttpResponse.json({
        id: 1, name: 'test', status: 'RUNNING', type: 'minecraft_java', role: 'backend',
        capabilities: { capabilities: ['overview', 'plugins'], sources: {}, mcSemantics: true },
      })))
    }
    renderWithProviders(
      mode === '画布' ? <WorkspaceCardBody type="plugins" instanceId={1} /> : <InstanceConsolePage instanceId={1} />,
      { route: '/instances/1?tab=plugins' },
    )
    const plugin = await screen.findByText('EssentialsX.jar')
    expect(plugin).toBeVisible()
    if (mode === '画布') expect(plugin.closest('[data-slot="panel"]')?.parentElement).toHaveClass('overflow-y-auto', 'p-3')
    expect(screen.queryByRole('button', { name: '配置 EssentialsX.jar' })).toBeNull()
    expect(discover).not.toHaveBeenCalled()
  })
})
