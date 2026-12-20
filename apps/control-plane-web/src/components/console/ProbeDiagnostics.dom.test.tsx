import { Activity, type ReactElement } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { BrowserRouter } from 'react-router'
import { http, HttpResponse } from 'msw'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { TooltipProvider } from '@jianmanager/ui/components/tooltip'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { mockInject } from '@jianmanager/devmock/inject'
import { loginMockUser } from '@/test/auth'
import { flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import i18n from '@/i18n'
import MetricsTabSegment from './MetricsTabSegment'
import InstanceConsolePage from './InstanceConsolePage'

const root = '/instances/1/probe/diagnostics'
const reply = (data: unknown, truncated = false) => HttpResponse.json({
  available: true, data, reasonCode: '', collectedAt: new Date().toISOString(), truncated,
})
const unavailable = (reasonCode: string) => HttpResponse.json({
  available: false, data: null, reasonCode, collectedAt: new Date().toISOString(), truncated: false,
})
let client: QueryClient
let paths: string[]
let bodies: Promise<unknown>[]
function track({ request }: { request: Request }) {
  const url = new URL(request.url)
  if (!url.pathname.includes('/probe/diagnostics')) return
  paths.push(`${request.method} ${url.pathname.slice('/api/v1'.length)}${url.search}`)
  if (request.method === 'POST') bodies.push(request.clone().json())
}

beforeEach(async () => {
  loginMockUser()
  await flushAuthDynamicImports()
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  paths = []
  bodies = []
  server.events.on('request:start', track)
})
afterEach(async () => {
  server.events.removeListener('request:start', track)
  client.clear()
  await i18n.changeLanguage('zh')
})

function mount(ui: ReactElement = <MetricsTabSegment instanceId={1} />) {
  return render(ui, {
    wrapper: ({ children }) => (
      <BrowserRouter>
        <QueryClientProvider client={client}><TooltipProvider>{children}</TooltipProvider></QueryClientProvider>
      </BrowserRouter>
    ),
  })
}
function restrict(...nodes: string[]) {
  act(() => usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, nodes: new Set(nodes), roleKey: 'member' }))
}
const click = (id: string) => fireEvent.click(screen.getByTestId(`probe-${id}`))
const input = (id: string, value: string) => fireEvent.change(screen.getByTestId(`probe-${id}`), { target: { value } })
const open = async () => fireEvent.click(await screen.findByTestId('probe-diagnostics-open'))
const result = () => screen.findByTestId('probe-diagnostics-result')
const problem = () => screen.findByTestId('probe-diagnostics-unavailable')
const close = () => fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: '关闭' }))

async function select(category: string) {
  await open()
  fireEvent.click(await screen.findByTestId(`probe-category-${category}`))
}

describe('探针深诊入口与生命周期', () => {
  it('只在实例监控页投放，保留区域面板；打开只取一次目录，切走不保活弹窗', async () => {
    window.history.pushState({}, '', '/instances/11')
    mount(<InstanceConsolePage instanceId={11} />)
    const metrics = await screen.findByRole('tab', { name: '监控' })
    const overview = screen.getByRole('tab', { name: '概览' })
    expect(screen.queryByTestId('probe-diagnostics-open')).toBeNull()
    fireEvent.click(metrics)
    expect(await screen.findByTestId('observed-region-panel')).toBeVisible()
    expect(screen.getByTestId('probe-diagnostics-open')).toBeVisible()
    expect(paths).toEqual([])
    await select('logs')
    const dialog = screen.getByRole('dialog', { name: '探针深诊' })
    expect(dialog.querySelector('[data-slot="scrollable-dialog-body"]')).toBeInTheDocument()
    input('log-query', 'only-in-dialog')
    expect(paths).toEqual(['GET /instances/11/probe/diagnostics'])
    fireEvent.click(overview)
    fireEvent.click(metrics)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await select('logs')
    expect(screen.getByTestId('probe-log-query')).toHaveValue('')
    expect(paths).toHaveLength(2)
  })

  it('监控降级且实例已停仍允许读取目录，并明确局部不可用', async () => {
    mockInject('get', '/instances/:id/metrics', { kind: 'status', status: 200, body: { probeAvailable: false } })
    mount(<MetricsTabSegment instanceId={21} />)
    await open()
    expect(await problem()).toHaveTextContent('实例未运行')
    expect(paths).toEqual(['GET /instances/21/probe/diagnostics'])
    expect(screen.queryByTestId('probe-run')).toBeNull()
    close()
    expect(screen.getByTestId('process-panel')).toBeVisible()
  })

  it('按真实画像与两项基础权限投放；权限改变时关闭并丢弃上次目录', async () => {
    const { rerender } = mount(<MetricsTabSegment instanceId={10} />)
    await waitFor(() => expect(client.getQueryData(['instances', 10])).toBeDefined())
    expect(screen.queryByTestId('probe-diagnostics-open')).toBeNull()
    restrict('instance.read')
    rerender(<MetricsTabSegment instanceId={1} />)
    await screen.findByText('当前健康')
    expect(screen.queryByTestId('probe-diagnostics-open')).toBeNull()
    restrict('monitor.read')
    expect(screen.queryByTestId('probe-diagnostics-open')).toBeNull()
    expect(paths).toEqual([])
    restrict('instance.read', 'monitor.read', 'player.read')
    await select('player')
    input('player-name', 'only-in-dialog')
    expect(screen.queryByTestId('probe-category-logs')).toBeNull()
    expect(screen.queryByTestId('probe-category-evidence')).toBeNull()
    restrict('instance.read', 'monitor.read', 'log.read')
    expect(screen.queryByRole('dialog')).toBeNull()
    await select('evidence')
    expect(screen.queryByTestId('probe-category-player')).toBeNull()
    expect(paths).toEqual([`GET ${root}`, `GET ${root}`])
  })

  it('仅投放目录授权的类别，切服后不复用目录、结果或搜索词', async () => {
    server.use(http.get(API(root), () => reply({ categories: ['logs', 'other'] })))
    const { rerender } = mount()
    await select('logs')
    expect(screen.queryByTestId('probe-category-threads')).toBeNull()
    expect(screen.queryByTestId('probe-category-other')).toBeNull()
    input('log-query', 'only-in-dialog')
    click('run')
    await result()
    rerender(<MetricsTabSegment instanceId={11} />)
    expect(screen.queryByRole('dialog')).toBeNull()
    await select('logs')
    expect(screen.getByTestId('probe-log-query')).toHaveValue('')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(paths.at(-1)).toBe('GET /instances/11/probe/diagnostics')
  })

  it('同一实例运行时长回退视为重启，清除已打开的弹窗、查询词与结果，不自动重查', async () => {
    mount()
    await screen.findByText('当前健康')
    await select('logs')
    input('log-query', 'WARN')
    click('run')
    expect(await result()).toHaveTextContent('Tick delay')
    const key = ['instanceMetrics', 1, 'observedRegions']
    const metrics = client.getQueryData<{ uptimeSeconds: number }>(key)!
    expect(metrics.uptimeSeconds).toBeGreaterThan(1)
    await act(async () => { client.setQueryData(key, { ...metrics, uptimeSeconds: 1 }) })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    await select('logs')
    expect(screen.getByTestId('probe-log-query')).toHaveValue('')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(paths).toEqual([`GET ${root}`, `POST ${root}/logs`, `GET ${root}`])
  })

  it('实例热缓存隐藏再激活时丢弃诊断状态，不主动重取', async () => {
    const tree = (visible: boolean) => <Activity mode={visible ? 'visible' : 'hidden'}><MetricsTabSegment instanceId={1} /></Activity>
    const { rerender } = mount(tree(true))
    await select('threads')
    click('run')
    await result()
    rerender(tree(false))
    rerender(tree(true))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(paths).toEqual([`GET ${root}`, `POST ${root}/threads`])
  })
})

describe('探针深诊手动查询', () => {
  it('线程榜单首列是名称，按行下钻只显示选中线程，死锁切换清理旧栈', async () => {
    mount()
    await select('threads')
    expect(paths).toEqual([`GET ${root}`])
    click('run')
    const table = within(await result())
    expect(table.getAllByRole('cell')[0]).toHaveTextContent('Server thread')
    const first = table.getAllByTestId('probe-thread-detail')[0]!
    fireEvent.click(first)
    const stack = await result()
    expect(stack).toHaveTextContent('ServerLoop.tick')
    expect(stack).not.toHaveTextContent('Worker pool')
    click('thread-deadlocks')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(bodies).toHaveLength(2)
    click('run')
    expect(await result()).toHaveTextContent('未发现死锁')
    expect(await Promise.all(bodies)).toEqual([{ mode: 'top' }, { mode: 'dump', threadId: 41 }, { mode: 'deadlocks' }])
    expect(client.getQueryCache().findAll().some((q) => JSON.stringify(q.state.data)?.includes('ServerLoop.tick'))).toBe(false)
  })

  it('玩家仅返回汇总，额外身份字段、错误和查询词不进入结果、地址、存储或全局缓存', async () => {
    server.use(http.post(API(`${root}/player`), () => reply({
      online: true, ping: 26, health: 0, foodLevel: 14, xpLevel: null, gameMode: 'SURVIVAL', inventoryCount: 3,
      name: 'not-a-result', uuid: 'not-a-result', ip: 'not-a-result', coordinates: 'not-a-result', inventory: ['not-a-result'],
    })))
    mount()
    await select('player')
    const field = screen.getByTestId('probe-player-name')
    expect(field).toHaveAttribute('autocomplete', 'off')
    expect(field).toHaveAttribute('maxlength', '64')
    input('player-name', '   ')
    expect(screen.getByTestId('probe-run')).toBeDisabled()
    input('player-name', ' only-in-dialog ')
    click('run')
    const summary = await result()
    expect(summary).toHaveTextContent('26 ms')
    expect(summary).not.toHaveTextContent(/not-a-result|only-in-dialog/)
    expect(within(summary).getByText('0')).toBeVisible()
    expect(await Promise.all(bodies)).toEqual([{ name: 'only-in-dialog' }])
    expect(paths).toEqual([`GET ${root}`, `POST ${root}/player`])
    close()
    await select('player')
    expect(screen.getByTestId('probe-player-name')).toHaveValue('')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    const caches = [...client.getQueryCache().getAll(), ...client.getMutationCache().getAll()].map((entry) => entry.state)
    expect(JSON.stringify([location.href, localStorage, sessionStorage, caches])).not.toMatch(/only-in-dialog|not-a-result/)
  })

  it('日志只按字节游标翻页，修改关键字和切换尾部均清除旧结果及游标', async () => {
    server.use(http.post(API(`${root}/logs`), async ({ request }) => {
      const { mode, offset } = await request.json() as { mode: string; offset?: number }
      const search = mode === 'search'
      return reply({
        lines: [{ lineNumber: search ? null : 17, offset: search ? offset ?? 55 : null, text: '[REDACTED]', raw: 'not-a-result' }],
        nextOffset: search && offset == null ? 8192 : null, lineNumbersExact: false,
      }, true)
    }))
    mount()
    await select('logs')
    expect(screen.getByTestId('probe-log-query')).toHaveAttribute('maxlength', '256')
    expect(screen.getByTestId('probe-run')).toBeDisabled()
    input('log-query', 'only-in-dialog')
    click('run')
    const logs = await result()
    expect(logs).toHaveTextContent('已隐藏')
    expect(logs).toHaveTextContent('已截断')
    expect(logs).not.toHaveTextContent(/not-a-result|only-in-dialog/)
    expect(within(logs).getByText('55')).toBeVisible()
    click('log-next')
    expect(within(await result()).getByText('8192')).toBeVisible()
    expect(screen.queryByTestId('probe-log-next')).toBeNull()
    input('log-query', 'another-term')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    click('log-mode')
    expect(screen.queryByTestId('probe-log-query')).toBeNull()
    click('run')
    expect(within(await result()).getByText('≈ 17')).toBeVisible()
    expect(screen.queryByTestId('probe-log-next')).toBeNull()
    click('log-search')
    expect(screen.getByTestId('probe-log-query')).toHaveValue('')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(paths.slice(1)).toEqual(Array(3).fill(`POST ${root}/logs`))
    expect(await Promise.all(bodies)).toEqual([
      { mode: 'search', query: 'only-in-dialog' }, { mode: 'search', query: 'only-in-dialog', offset: 8192 }, { mode: 'tail' },
    ])
  })

  it('取证查询近 30 分钟，只展示时间、方向、类型与大小，正确标注尚有更多记录', async () => {
    server.use(http.post(API(`${root}/evidence`), () => reply({
      records: [{ capturedAtMs: Date.now(), direction: 'INGRESS', packetType: 'KEEP_ALIVE', length: 32, payload: 'not-a-result', address: 'not-a-result' }],
      hasNextPage: true,
    })))
    mount()
    await select('evidence')
    click('direction-INGRESS')
    expect(bodies).toHaveLength(0)
    const before = Date.now()
    click('run')
    const records = await result()
    expect(records).toHaveTextContent('入站')
    expect(records).toHaveTextContent('KEEP_ALIVE')
    expect(records).toHaveTextContent('32 B')
    expect(records).toHaveTextContent('已截断')
    expect(records).not.toHaveTextContent('not-a-result')
    const body = await bodies[0] as { untilMs: number; sinceMs: number; direction: string }
    expect(body.untilMs).toBeGreaterThanOrEqual(before)
    expect(body.untilMs).toBeLessThanOrEqual(Date.now())
    expect(body.untilMs - body.sinceMs).toBe(30 * 60 * 1000)
    expect(body.direction).toBe('INGRESS')
  })

  it('不把玩家离线或空日志视作故障；零偏移未推进时不再显示下一页', async () => {
    server.use(http.post(API(`${root}/logs`), () => reply({ lines: [], lineNumbersExact: true, nextOffset: 0 })))
    mount()
    await select('player')
    input('player-name', 'offline')
    click('run')
    expect(await result()).toHaveTextContent('玩家不在线')
    expect(screen.getByTestId('probe-player-name')).toHaveValue('')
    click('category-logs')
    input('log-query', 'only-in-dialog')
    click('run')
    expect(await result()).toHaveTextContent('没有匹配的记录')
    expect(screen.queryByTestId('probe-log-next')).toBeNull()
    expect(screen.queryByTestId('probe-diagnostics-unavailable')).toBeNull()
  })

  it('关闭尚未加载的目录，重开后只接受本次响应，目录拒绝不显示底层原因', async () => {
    let finish!: () => void
    const pending = new Promise<void>((resolve) => { finish = resolve })
    server.use(http.get(API(root), async () => {
      await pending
      return reply({ categories: ['player'] })
    }))
    mount()
    await open()
    await waitFor(() => expect(paths).toHaveLength(1))
    expect(within(screen.getByRole('dialog')).getByRole('status')).toHaveTextContent('正在获取诊断目录')
    close()
    server.use(http.get(API(root), () => HttpResponse.json({ message: 'not-a-result' }, { status: 403 })))
    await open()
    expect(await problem()).toHaveTextContent('无权')
    await act(async () => { finish(); await pending })
    expect(screen.getByRole('dialog')).not.toHaveTextContent('not-a-result')
    expect(screen.queryByTestId('probe-category-player')).toBeNull()
    expect(paths).toEqual([`GET ${root}`, `GET ${root}`])
  })

  it('切换类别后晚到请求不能覆盖新结果，且加载时不重复提交', async () => {
    let finish!: () => void
    const pending = new Promise<void>((resolve) => { finish = resolve })
    server.use(http.post(API(`${root}/threads`), async () => {
      await pending
      return unavailable('TIMEOUT')
    }))
    mount()
    await select('threads')
    click('run')
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(screen.getByTestId('probe-run')).toBeDisabled()
    expect(within(screen.getByRole('dialog')).getByRole('status')).toHaveTextContent('查询中')
    click('category-player')
    input('player-name', 'only-in-dialog')
    click('run')
    const summary = await result()
    await act(async () => { finish(); await pending })
    expect(summary).toBeVisible()
    expect(screen.queryByTestId('probe-diagnostics-unavailable')).toBeNull()
    click('category-threads')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
  })

  it('空目录、超时、旧探针、拒绝和不合规响应分别给出局部提示，不展示底层错误', async () => {
    mount()
    server.use(http.get(API(root), () => reply({ categories: [] })))
    await open()
    expect(await problem()).toHaveTextContent('没有可用的诊断项')
    close()
    server.use(http.get(API(root), () => reply({ categories: ['threads'] })))
    await select('threads')
    for (const [makeReply, label] of [
      [() => unavailable('TIMEOUT'), '超时'],
      [() => unavailable('UNSUPPORTED_TOOL'), '不支持'],
      [() => unavailable('PROBE_DISCONNECTED'), '未连接'],
      [() => HttpResponse.json({ error: 'not-a-result' }, { status: 403 }), '无权'],
      [() => HttpResponse.json({ message: 'not-a-result' }, { status: 500 }), '不可用'],
      [() => reply({ threads: 'not-a-result' }), '不可用'],
    ] as const) {
      server.use(http.post(API(`${root}/threads`), makeReply))
      click('run')
      expect(await problem()).toHaveTextContent(label)
      expect(screen.getByRole('dialog')).not.toHaveTextContent('not-a-result')
    }
    await act(async () => { await i18n.changeLanguage('en') })
    expect(screen.getByRole('dialog', { name: 'Probe diagnostics' })).toBeVisible()
    expect(await problem()).toHaveTextContent(/unavailable/i)
  })
})
