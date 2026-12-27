import { Activity, StrictMode, type ReactElement } from 'react'
import MonitorTabSegment from './MonitorTabSegment'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { BrowserRouter } from 'react-router'
import { http, HttpResponse } from 'msw'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { TooltipProvider } from '@jianmanager/ui/components/tooltip'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { loginMockUser } from '@/test/auth'
import { flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import i18n from '@/i18n'
import ProbeDiagnostics from './ProbeDiagnostics'

const root = '/instances/1/probe/diagnostics'
const reply = (data: unknown, truncated = false) => HttpResponse.json({
  available: true, data, reasonCode: '', collectedAt: new Date().toISOString(), truncated,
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

function renderWithProviders(ui: ReactElement) {
  return render(ui, {
    wrapper: ({ children }) => (
      <BrowserRouter>
        <QueryClientProvider client={client}><TooltipProvider>{children}</TooltipProvider></QueryClientProvider>
      </BrowserRouter>
    ),
  })
}
function mount(ui: ReactElement = <ProbeDiagnostics instanceId={1} />) {
  return renderWithProviders(ui)
}
function restrict(...nodes: string[]) {
  act(() => usePermissionsStore.setState({ loaded: true, isPlatformAdmin: false, nodes: new Set(nodes), roleKey: 'member' }))
}
const click = (id: string) => fireEvent.click(screen.getByTestId(`probe-${id}`))
const input = (id: string, value: string) => fireEvent.change(screen.getByTestId(`probe-${id}`), { target: { value } })
const result = () => screen.findByTestId('probe-diagnostics-result')
const problem = () => screen.findByTestId('probe-diagnostics-unavailable')
async function select(category: string) {
  fireEvent.click(await screen.findByTestId(`probe-category-${category}`))
}

describe('探针诊断内嵌工作台生命周期与权限', () => {
  it('诊断内嵌工作台直接渲染，不出现按钮入口和 dialog；挂载只读取一次目录且不自动查询', async () => {
    mount()
    expect(await screen.findByTestId('probe-diagnostics-workspace')).toBeVisible()
    expect(screen.getByText('探针深诊')).toBeVisible()
    expect(screen.queryByTestId('probe-diagnostics-open')).toBeNull()
    expect(screen.queryByRole('dialog')).toBeNull()
    await select('threads')
    expect(screen.getByTestId('probe-run')).toBeEnabled()
    expect(paths).toEqual([`GET ${root}`])
    expect(bodies).toEqual([])
  })

  it('权限门控保留 authenticated + loaded + instance.read + monitor.read，并按权限收窄类别', async () => {
    restrict('instance.read')
    const first = mount()
    await waitFor(() => expect(paths).toEqual([]))
    expect(screen.queryByTestId('probe-diagnostics-workspace')).toBeNull()
    first.unmount()

    restrict('monitor.read')
    const second = mount()
    await waitFor(() => expect(paths).toEqual([]))
    expect(screen.queryByTestId('probe-diagnostics-workspace')).toBeNull()
    second.unmount()

    restrict('instance.read', 'monitor.read', 'player.read')
    mount()
    await select('player')
    expect(screen.queryByTestId('probe-category-logs')).toBeNull()
    expect(screen.queryByTestId('probe-category-evidence')).toBeNull()
    expect(screen.getByTestId('probe-category-player')).toBeVisible()
    expect(paths).toEqual([`GET ${root}`])
  })

  it('仅展示目录内且已授权的类别', async () => {
    server.use(http.get(API(root), () => reply({ categories: ['logs', 'other'] })))
    mount()
    await select('logs')
    expect(screen.getByTestId('probe-category-logs')).toBeVisible()
    expect(screen.queryByTestId('probe-category-threads')).toBeNull()
    expect(screen.queryByTestId('probe-category-other')).toBeNull()
    expect(paths).toEqual([`GET ${root}`])
  })

  it('切换类别、模式、方向和输入不触发请求；只有提交才发 POST', async () => {
    mount()
    await select('threads')
    click('thread-deadlocks')
    click('thread-top')
    click('category-logs')
    input('log-query', 'WARN')
    click('log-mode')
    click('category-evidence')
    click('direction-INGRESS')
    click('direction-EGRESS')
    click('direction-all')
    expect(bodies).toEqual([])
    expect(paths).toEqual([`GET ${root}`])
  })

  it('隐藏、卸载和实例切换会撤销旧读取并清空结果，重新激活不自动重查', async () => {
    let finish!: () => void
    const pending = new Promise<void>((resolve) => { finish = resolve })
    server.use(http.post(API(`${root}/threads`), async () => {
      await pending
      return reply({ threads: [{ id: 41, name: 'Server thread', state: 'RUNNABLE', cpuTimeNanos: 100, stack: [] }] })
    }))
    const tree = (visible: boolean, id = 1) => (
      <Activity mode={visible ? 'visible' : 'hidden'}><ProbeDiagnostics instanceId={id} /></Activity>
    )
    const { rerender } = mount(tree(true))
    await select('threads')
    click('run')
    await waitFor(() => expect(bodies).toHaveLength(1))
    rerender(tree(false))
    rerender(tree(true))
    await act(async () => { finish(); await pending })
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(paths).toEqual([`GET ${root}`, `POST ${root}/threads`])
    rerender(tree(true, 2))
    expect(await screen.findByTestId('probe-diagnostics-workspace')).toBeVisible()
    await waitFor(() => expect(paths.at(-1)).toBe('GET /instances/2/probe/diagnostics'))
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
  })

  it('错误只显示标准化 PROBLEMS 文案，不暴露底层响应信息', async () => {
    const { unmount } = mount()
    server.use(http.get(API(root), () => HttpResponse.json({ message: 'not-a-result', reasonCode: 'RAW' }, { status: 403 })))
    unmount()
    mount()
    const alert = await problem()
    expect(alert).toHaveTextContent('无权查看此诊断项')
    expect(alert).not.toHaveTextContent('not-a-result')
  })
})

describe('探针诊断线程工作台', () => {
  it('线程榜单显示概览、按 CPU 降序排序，并在同区内查看栈帧和返回榜单', async () => {
    server.use(http.post(API(`${root}/threads`), async ({ request }) => {
      const body = await request.json() as { mode: string; threadId?: number }
      if (body.mode === 'dump') {
        return reply({ threads: [{ id: body.threadId, name: 'Worker pool', state: 'WAITING', cpuTimeNanos: null, stack: ['WorkerPool.await'] }] })
      }
      return reply({ threads: [
        { id: 41, name: 'No CPU', state: 'BLOCKED', cpuTimeNanos: null, stack: [] },
        { id: 52, name: 'Worker pool', state: 'WAITING', cpuTimeNanos: 34000000, stack: [] },
        { id: 53, name: 'Server thread', state: 'RUNNABLE', cpuTimeNanos: 1840000000, stack: [] },
      ] })
    }))
    mount()
    await select('threads')
    click('run')
    const section = await result()
    expect(section).toHaveTextContent('线程概览')
    expect(screen.getByTestId('probe-thread-count')).toHaveTextContent('3')
    expect(screen.getByTestId('probe-thread-cpu-total')).toHaveTextContent('1874.00 ms')
    const rows = within(section).getAllByTestId(/probe-thread-row-/)
    expect(rows[0]).toHaveTextContent('Server thread')
    expect(rows[1]).toHaveTextContent('Worker pool')
    expect(rows[2]).toHaveTextContent('No CPU')
    expect(within(rows[0]!).getByText(/98\.2%/)).toBeVisible()

    fireEvent.click(within(rows[1]!).getByTestId('probe-thread-detail'))
    const detail = await screen.findByTestId('probe-thread-detail-view')
    expect(detail).toHaveTextContent('Worker pool')
    expect(detail).toHaveTextContent('WorkerPool.await')
    expect(screen.getByTestId('probe-thread-stack')).toHaveTextContent('WorkerPool.await')
    fireEvent.click(screen.getByTestId('probe-thread-back'))
    expect(await screen.findByTestId('probe-thread-list')).toBeVisible()
    expect(await Promise.all(bodies)).toEqual([
      { mode: 'top' },
      { mode: 'dump', threadId: 52 },
    ])
    expect(client.getQueryCache().findAll().some((q) => JSON.stringify(q.state.data)?.includes('WorkerPool.await'))).toBe(false)
  })

  it('死锁模式无死锁展示成功态；有死锁展示告警与线程列表', async () => {
    server.use(http.post(API(`${root}/threads`), async ({ request }) => {
      const { mode } = await request.json() as { mode: string }
      if (mode === 'deadlocks') {
        return reply({ threads: [{ id: 9, name: 'Deadlocked A', state: 'BLOCKED', cpuTimeNanos: 1000000, stack: ['Lock.wait'] }] })
      }
      return reply({ threads: [] })
    }))
    const { unmount } = mount()
    await select('threads')
    click('thread-deadlocks')
    click('run')
    expect(await screen.findByTestId('probe-deadlock-alert')).toHaveTextContent('发现死锁线程')
    expect(screen.getByTestId('probe-deadlock-list')).toHaveTextContent('Deadlocked A')
    unmount()

    server.use(http.post(API(`${root}/threads`), () => reply({ threads: [] })))
    mount()
    await select('threads')
    click('thread-deadlocks')
    click('run')
    expect(await screen.findByTestId('probe-thread-no-deadlock')).toHaveTextContent('未发现死锁')
  })
})

describe('探针诊断玩家、日志与取证可视化', () => {
  it('玩家在线显示指标卡与进度条，null 显示缺测，离线显示明确提示', async () => {
    server.use(http.post(API(`${root}/player`), async ({ request }) => {
      const { name } = await request.json() as { name: string }
      if (name === 'offline') {
        return reply({ online: false, ping: null, health: null, foodLevel: null, xpLevel: null, gameMode: '', inventoryCount: null })
      }
      return reply({
        online: true, ping: 26, health: 10, foodLevel: 14, xpLevel: null, gameMode: 'SURVIVAL', inventoryCount: 3,
        name: 'not-a-result', uuid: 'not-a-result', ip: 'not-a-result', inventory: ['not-a-result'],
      })
    }))
    const { unmount } = mount()
    await select('player')
    input('player-name', 'only-in-dialog')
    click('run')
    const summary = await screen.findByTestId('probe-player-summary')
    expect(summary).toHaveTextContent('26 ms')
    expect(summary).toHaveTextContent('10 / 20')
    expect(summary).toHaveTextContent('14 / 20')
    expect(summary).toHaveTextContent('缺测')
    expect(within(summary).getAllByRole('progressbar')).toHaveLength(2)
    expect(summary).not.toHaveTextContent(/not-a-result|only-in-dialog/)
    await unmount()

    mount()
    await select('player')
    input('player-name', 'offline')
    click('run')
    expect(await screen.findByTestId('probe-player-summary')).toHaveTextContent('玩家不在线')
    expect(screen.queryByTestId('probe-diagnostics-unavailable')).toBeNull()
  })

  it('日志检索高亮命中词，显示精确/近似行号，按游标翻页；改变输入或模式清结果', async () => {
    server.use(http.post(API(`${root}/logs`), async ({ request }) => {
      const { mode, offset } = await request.json() as { mode: string; offset?: number }
      const search = mode === 'search'
      return reply({
        lines: search
          ? [{ lineNumber: null, offset: offset ?? 55, text: 'WARN tick delay', raw: 'not-a-result' }]
          : [{ lineNumber: 17, offset: null, text: '[REDACTED]' }, { lineNumber: 18, offset: null, text: 'WARN done' }],
        nextOffset: search && offset == null ? 8192 : null,
        lineNumbersExact: false,
      }, true)
    }))
    mount()
    await select('logs')
    expect(screen.getByTestId('probe-log-query')).toHaveAttribute('maxlength', '256')
    expect(screen.getByTestId('probe-run')).toBeDisabled()
    input('log-query', 'WARN')
    click('run')
    const summary = await result()
    expect(within(summary).getByTestId('probe-log-summary')).toHaveTextContent('返回行数')
    expect(within(summary).getByTestId('probe-log-summary')).toHaveTextContent('行号近似')
    expect(summary).toHaveTextContent('55')
    expect(within(summary).getAllByTestId('probe-log-highlight')[0]).toHaveTextContent('WARN')
    expect(summary).not.toHaveTextContent('not-a-result')
    click('log-next')
    expect(await screen.findByText('8192')).toBeVisible()
    expect(screen.queryByTestId('probe-log-next')).toBeNull()
    input('log-query', 'another')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    click('log-mode')
    click('run')
    const tail = await result()
    expect(within(tail).getByTestId('probe-log-summary')).toHaveTextContent('行号近似')
    expect(tail).toHaveTextContent('≈ 17')
    expect(tail).toHaveTextContent('敏感内容已隐藏')
    expect(tail).toHaveTextContent('已截断')
    expect(screen.queryByTestId('probe-log-next')).toBeNull()
    click('log-search')
    expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull()
    expect(await Promise.all(bodies)).toEqual([
      { mode: 'search', query: 'WARN' },
      { mode: 'search', query: 'WARN', offset: 8192 },
      { mode: 'tail' },
    ])
  })

  it('网络取证仅查询近 30 分钟摘要，支持方向筛选和类型聚合，并标明更多记录', async () => {
    server.use(http.post(API(`${root}/evidence`), () => reply({
      records: [
        { capturedAtMs: Date.now() - 1000, direction: 'INGRESS', packetType: 'KEEP_ALIVE', length: 32, payload: 'not-a-result' },
        { capturedAtMs: Date.now() - 2000, direction: 'INGRESS', packetType: 'KEEP_ALIVE', length: 32, payload: 'not-a-result' },
        { capturedAtMs: Date.now() - 3000, direction: 'EGRESS', packetType: 'PING', length: 8, payload: 'not-a-result' },
      ],
      hasNextPage: true,
    })))
    mount()
    await select('evidence')
    expect(screen.getByText(df('window')))
    click('direction-INGRESS')
    expect(bodies).toHaveLength(0)
    const before = Date.now()
    click('run')
    const section = await result()
    expect(within(section).getByTestId('probe-evidence-summary')).toBeVisible()
    expect(within(section).getByTestId('probe-evidence-record-count')).toHaveTextContent('3')
    expect(within(section).getByTestId('probe-evidence-ingress')).toHaveTextContent('2')
    expect(within(section).getByTestId('probe-evidence-egress')).toHaveTextContent('1')
    expect(within(section).getByTestId('probe-evidence-total-bytes')).toHaveTextContent('72 B')
    expect(within(section).getByTestId('probe-packet-KEEP_ALIVE')).toHaveTextContent('2')
    expect(within(section).getByTestId('probe-packet-PING')).toHaveTextContent('1')
    expect(section).toHaveTextContent('入站')
    expect(section).toHaveTextContent('KEEP_ALIVE')
    expect(section).toHaveTextContent('32 B')
    expect(within(section).getByTestId('probe-evidence-more')).toHaveTextContent('尚有更多记录')
    expect(section).not.toHaveTextContent(/not-a-result/)
    const body = await bodies[0] as { untilMs: number; sinceMs: number; direction: string }
    expect(body.untilMs).toBeGreaterThanOrEqual(before)
    expect(body.untilMs).toBeLessThanOrEqual(Date.now())
    expect(body.untilMs - body.sinceMs).toBe(30 * 60 * 1000)
    expect(body.direction).toBe('INGRESS')
  })
})

function df(key: string): string {
  return key === 'window' ? '仅查询近 30 分钟已有的报文摘要，不会启动采集。' : key
}

it('严格模式重新挂载后目录可用，不能自动执行诊断查询', async () => {
  render(
    <StrictMode>
      <BrowserRouter>
        <QueryClientProvider client={client}>
          <TooltipProvider><ProbeDiagnostics instanceId={1} /></TooltipProvider>
        </QueryClientProvider>
      </BrowserRouter>
    </StrictMode>,
  )
  expect(await screen.findByTestId('probe-category-threads')).toBeVisible()
  expect(bodies).toHaveLength(0)
})

it.each(['PID', '启动时间', 'JVM', '运行时长', '停机'])('同一实例的%s变化后清空上次诊断、查询词及游标', async (change) => {
  server.use(http.post(API(root + '/logs'), () => reply({
    lines: [{ lineNumber: 1, offset: 1, text: 'WARN 上次运行' }], nextOffset: 2, lineNumbersExact: true,
  })))
  client.setDefaultOptions({ queries: { retry: false, staleTime: Infinity } })
  const instance = {
    id: 1, status: 'RUNNING', pid: 552, startedAt: '2026-01-01T01:00:00Z',
    uuid: '', type: 'minecraft_java', role: 'backend',
  }
  const metrics = { memoryMb: 500, cpuPercent: 10, uptimeSeconds: 3600, probeAvailable: true }
  const snapshot = (startTimeMs: number) => ({ instanceId: 1, available: true, state: { jvm: { startTimeMs } } })
  client.setQueryData(['instances', 1], instance)
  client.setQueryData(['instanceMetrics', 1], metrics)
  client.setQueryData(['server-state', 1], snapshot(1000))
  mount(<MonitorTabSegment instanceId={1} sections={['metrics', 'server', 'diagnostics']}
    activeSection="diagnostics" onSectionChange={() => {}} />)
  await select('logs')
  input('log-query', 'WARN')
  click('run')
  expect(await result()).toHaveTextContent('WARN 上次运行')
  expect(screen.getByTestId('probe-log-next')).toBeVisible()
  await act(async () => {
    client.setQueryData(['instanceMetrics', 1], { ...metrics, cpuPercent: 22, uptimeSeconds: 3610 })
  })
  await waitFor(() => expect(screen.getByText('22%')).toBeVisible())
  expect(screen.getByTestId('probe-diagnostics-result')).toHaveTextContent('WARN 上次运行')
  await act(async () => {
    if (change === 'JVM') client.setQueryData(['server-state', 1], snapshot(2000))
    if (change === 'PID') client.setQueryData(['instances', 1], { ...instance, pid: 560 })
    if (change === '启动时间') client.setQueryData(['instances', 1], { ...instance, startedAt: '2026-01-01T02:00:00Z' })
    if (change === '运行时长') client.setQueryData(['instanceMetrics', 1], { ...metrics, uptimeSeconds: 1 })
    if (change === '停机') client.setQueryData(['instances', 1], { ...instance, status: 'STOPPED' })
  })
  await waitFor(() => expect(screen.queryByTestId('probe-diagnostics-result')).toBeNull())
  await select('logs')
  expect(screen.getByTestId('probe-log-query')).toHaveValue('')
  expect(screen.queryByTestId('probe-log-next')).toBeNull()
  expect(bodies).toHaveLength(1)
})
