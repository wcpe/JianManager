import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import type { ProbeServerState, ServerStateResponse } from '@/api/serverState'
import '@/i18n'
import ServerStateSegment from './ServerStateSegment'

const world = {
  name: 'world', difficulty: 'EASY', environment: 'NORMAL',
  loadedChunks: null, entities: null, players: null, tileEntities: null,
}

function snapshot(instanceId: number, state: ProbeServerState): ServerStateResponse {
  return { instanceId, connected: true, available: true, state }
}

function mount(state?: ProbeServerState) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  if (state) client.setQueryData(['server-state', 1], snapshot(1, state))
  const view = (id?: number) => (
    <QueryClientProvider client={client}>
      {id && <ServerStateSegment instanceId={id} />}
    </QueryClientProvider>
  )
  const { rerender } = render(view(1))
  return (id?: number) => rerender(view(id))
}

describe('探针状态快照', () => {
  beforeEach(() => { loginMockUser() })

  it('启动时采集超时，重新进入后重试一次，手动模式复用同一实例的成功结果', async () => {
    let calls = 0
    server.use(http.get(API('/instances/1/server-state'), () => {
      calls++
      return HttpResponse.json(calls === 1
        ? { instanceId: 1, connected: true, available: false, error: '主线程执行超时', state: null }
        : snapshot(1, { server: { version: 'null (MC: 1.20.1)' } }))
    }))
    const show = mount()
    expect(await screen.findByText('主线程执行超时')).toBeVisible()
    show()
    show(1)
    expect(await screen.findByText('Minecraft 1.20.1')).toBeVisible()
    expect(screen.queryByText('主线程执行超时')).not.toBeInTheDocument()
    show()
    show(1)
    expect(screen.getByText('Minecraft 1.20.1')).toBeVisible()
    expect(calls).toBe(2)
  })

  it('切换服务器时不显示上一台的快照，且保留正常的版本字符串', async () => {
    server.use(http.get(API('/instances/3/server-state'), () =>
      HttpResponse.json(snapshot(3, { server: { version: 'Folia (MC: 1.20.1)' } }))))
    const show = mount({ server: { motd: 'sample-motd' } })
    expect(screen.getByText('sample-motd')).toBeVisible()
    show(3)
    expect(screen.queryByText('sample-motd')).not.toBeInTheDocument()
    expect(await screen.findByText('Folia (MC: 1.20.1)')).toBeVisible()
  })

  it('无区域样本时保留世界元数据，不展示空计数列', () => {
    mount({ worlds: { items: [world], total: 1, truncated: false } })
    expect(screen.getByText('NORMAL')).toBeVisible()
    expect(screen.getByText('EASY')).toBeVisible()
    expect(screen.getByText(/本次快照未提供世界统计/)).toBeVisible()
    expect(screen.queryByText('已加载区块')).not.toBeInTheDocument()
  })

  it('在同一个世界中区分零、旧的 -1 和未知统计', () => {
    mount({ worlds: { items: [{ ...world, loadedChunks: 0, entities: -1, players: 0 }], total: 1, truncated: false } })
    const row = within(screen.getByRole('row', { name: /^world\b/ }))
    expect(row.getAllByText('0')).toHaveLength(2)
    expect(row.getAllByText('—')).toHaveLength(2)
    expect(screen.getByText(/表示探针未提供该项统计/)).toBeVisible()
  })

  it('类加载器可在行内展开，保留完整类名和父链', () => {
    const loader = { plugin: 'ServerProbe', loaderClass: 'org.bukkit.plugin.java.PluginClassLoader', chain: ['parent.class.Name'] }
    mount({ classloader: { pluginLoaders: { items: [loader], total: 1, truncated: false } } })
    const summary = screen.getByText('PluginClassLoader')
    expect(screen.getByText(loader.loaderClass)).not.toBeVisible()
    fireEvent.click(summary)
    expect(screen.getByText(loader.loaderClass)).toBeVisible()
    expect(screen.getByText(loader.chain[0])).toBeVisible()
  })
})
