import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { useEffect, useState } from 'react'
import { type QueryClient, useQueryClient } from '@tanstack/react-query'
import { flushAuthDynamicImports } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

import { toast } from 'sonner'

import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { db } from '@jianmanager/devmock/db'

import { MockWebSocket, resetTerminalHarness, wsSockets } from '@/test/xterm-ws-harness'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import TerminalPane from './TerminalPane'

beforeEach(() => {
  // Default seeds are prod. The generic writable-terminal contract is for
  // test instances; the dedicated production case below asserts read-only.
  for (const id of [1, 2]) db<{ id: number; tags: string }>('instances').update(id, { tags: '["environment:test","namespace:test"]' })
  resetTerminalHarness()
  vi.stubGlobal('WebSocket', MockWebSocket)
})

afterEach(() => {
  try { localStorage.removeItem('jm.console.toolbarLayout') } catch { /* ignore */ }
  vi.unstubAllGlobals()
})

/** 等控制台输出区挂载（起是 DOM 虚拟列表，不再是 xterm 画布）。 */
async function findOutput() {
  return screen.findByTestId('console-output')
}

async function findSocket() {
  await waitFor(() => expect(wsSockets.at(-1)?.readyState).toBe(MockWebSocket.OPEN))
  return wsSockets.at(-1)!
}

/** 当前搜索命中所在行的 seq（取代旧实现对 xterm `scrollToLine` 调用的断言）。 */
function currentMatchSeq() {
  const mark = document.querySelector('mark[data-terminal-search-current="true"]')
  return mark?.closest('[data-console-line-seq]')?.getAttribute('data-console-line-seq')
}

/** 
 * TerminalPane FIX-B回归：停机（STOPPED）实例打开控制台必须回放 DB 历史，
 * 不发起 WS（杜绝死循环刷断连）；运行中实例放行控制台。
 * seed：id=1 RUNNING、id=2 STOPPED（见 mocks/handlers/domains/instance.ts）。
 *
 *起控制台是「DOM 输出区 + 原生命令栏」，故本文件的断言从
 * 「xterm 实例/缓冲」平移到「输出区 DOM / 权威行缓冲」；xterm 渲染壳随后全站下线，
 * 已无 xterm 对象可断言（原「这条路径零 xterm」的守卫随之退场）。
 */
describe('TerminalPane（mock 假后端）', () => {
  it('专注终端断线后状态一致，在原面板重新连接即可恢复输入', async () => {
    const user = userEvent.setup()
    loginMockUser()
    const { container } = renderWithProviders(<TerminalPane instanceId={1} hideHeader />)
    const socket = await findSocket()
    fireEvent.keyDown(container.firstElementChild!, { key: 'F11', bubbles: true })
    const pane = within(await screen.findByLabelText('专注终端工作台'))
    const footer = pane.getByTestId('console-immersive-status-bar')
    const input = pane.getByRole('textbox', { name: '控制台命令输入' })
    expect(input).toBeEnabled()
    expect(footer).toHaveTextContent('已连接')

    act(() => socket.close())
    expect(input).toBeDisabled()
    expect(pane.getByTestId('terminal-connection-state')).toHaveAccessibleName('终端已断开')
    expect(footer).toHaveTextContent('终端已断开')

    await user.click(pane.getByTestId('console-reconnect-from-command-bar'))
    await waitFor(() => expect(input).toBeEnabled())
    expect(wsSockets).toHaveLength(2)
    expect(footer).toHaveTextContent('已连接')
    expect(pane.queryByTestId('console-reconnect-from-command-bar')).toBeNull()
    expect(pane.getByTestId('terminal-connection-state')).toHaveAccessibleName('终端已连接')
  })

  it('F11 进入沉浸模式，覆盖实例详情外壳而不改当前路由', async () => {
    loginMockUser()
    const { container } = renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    fireEvent.keyDown(container.firstElementChild!, { key: 'F11', bubbles: true })

    const immersive = await screen.findByLabelText('专注终端工作台')
    expect(immersive).toHaveAttribute('data-terminal-theme', 'midnight')
    expect(immersive).toHaveStyle({ '--terminal-bg': '#000000' })
    expect(within(immersive).getByRole('textbox', { name: '控制台命令输入' })).toHaveClass(
      'bg-[var(--terminal-input)]',
      'text-[var(--terminal-fg-strong)]',
    )
  })

  it('实例专注终端使用当前名称和已缓存指标，隐藏只适用于多实例工作台的按钮', async () => {
    loginMockUser()
    const { container, queryClient } = renderWithProviders(<TerminalPane instanceId={1} hideHeader />)
    queryClient.setQueryData(['instanceMetrics', 1], {
      cpuAvailable: true, cpuPercent: 37, probeAvailable: false, playersAvailable: false,
    })
    const socket = await findSocket()
    fireEvent.keyDown(container.firstElementChild!, { key: 'F11', bubbles: true })
    const root = await screen.findByTestId('console-immersive-mode')
    const header = root.querySelector('header')!
    const current = queryClient.getQueryData<{ name: string }>(['instances', 1])
    expect(current?.name).toBeTruthy()
    expect(header).toHaveTextContent(current!.name)
    expect(header).toHaveTextContent('运行')
    expect(root).toHaveTextContent('37%')
    expect(root).not.toHaveTextContent('LOADING')
    expect(header).not.toHaveTextContent('不可用')
    const focused = within(root)
    expect(focused.queryByRole('button', { name: /添加控制台|左右分屏|上下分屏|切换实例/ })).toBeNull()
    fireEvent.click(focused.getByRole('button', { name: '退出专注终端' }))
    expect(screen.queryByTestId('console-immersive-mode')).toBeNull()
    expect(wsSockets).toEqual([socket])
    expect(socket.readyState).toBe(MockWebSocket.OPEN)
  })

  it('停机实例：按旧→新回放历史正文，重新挂载仍持久且不发起 WS', async () => {
    loginMockUser()
    let logReads = 0
    // 2026-10-29：数据源已从 CP `logs` 表改为 VL 联邦（`GET /logs/federation`）。
    // 仍 mock 旧的 `/logs` 会让用例靠一个已 404 的接口假绿——这里跟着改盯真实请求。
    server.use(
      http.get('*/api/v1/logs/federation', ({ request }) => {
        const url = new URL(request.url)
        if (url.searchParams.get('instanceId') !== '2') {
          return HttpResponse.json({ sourceTag: 'federated', items: [], coverage: { complete: true, targets: [] } })
        }
        logReads += 1
        // 后端契约为 time DESC（新→旧），StoppedLogsView 必须反转为终端阅读顺序（旧→新）。
        return HttpResponse.json({
          sourceTag: 'federated',
          coverage: { complete: true, targets: [] },
          items: [
            { event_id: 'e2', message: '[Server thread/INFO]: ThreadedAnvilChunkStorage: All dimensions are saved', event_time_utc: '2026-07-18T12:00:02Z', level: 'INFO' },
            { event_id: 'e1', message: '[Server thread/INFO]: Saving chunks for level minecraft:overworld', event_time_utc: '2026-07-18T12:00:01Z', level: 'INFO' },
          ],
        })
      }),
    )

    const firstMount = renderWithProviders(<TerminalPane instanceId={2} hideHeader />)

    expect(await screen.findByText('实例未运行（STOPPED），显示历史日志')).toBeInTheDocument()
    const oldLine = await screen.findByText('[Server thread/INFO]: Saving chunks for level minecraft:overworld')
    const newLine = screen.getByText('[Server thread/INFO]: ThreadedAnvilChunkStorage: All dimensions are saved')
    expect(oldLine.compareDocumentPosition(newLine) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(screen.getByRole('link', { name: '查看完整历史' })).toHaveAttribute('href', '/logs?instanceId=2')
    expect(wsSockets).toHaveLength(0)

    firstMount.unmount()
    renderWithProviders(<TerminalPane instanceId={2} hideHeader />)
    expect(await screen.findByText('[Server thread/INFO]: Saving chunks for level minecraft:overworld')).toBeInTheDocument()
    await waitFor(() => expect(logReads).toBeGreaterThanOrEqual(2))
    expect(wsSockets).toHaveLength(0)
  })

  /** spec §2.3：停机态输入禁用 + 一行原因 + 「启动实例」直达动作。 */
  it('停机实例：命令栏禁用并给出原因与「启动实例」直达动作', async () => {
    loginMockUser()
    server.use(
      http.get('*/api/v1/logs/federation', () => HttpResponse.json({ sourceTag: 'federated', items: [], coverage: { complete: true, targets: [] } })),
    )
    renderWithProviders(<TerminalPane instanceId={2} hideHeader />)

    const input = await screen.findByRole('textbox', { name: '控制台命令输入' })
    expect(input).toBeDisabled()
    // 输入框从加载阶段起就常驻，等到实例请求返回后再核对停机原因。
    expect(await screen.findByText('实例未运行（STOPPED），命令输入已禁用')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '启动实例' })).toBeEnabled()
  })

  async function openStartDialog() {
    let cache!: QueryClient
    function Panel() {
      const client = useQueryClient()
      useEffect(() => { cache = client }, [client])
      return <TerminalPane instanceId={2} hideHeader />
    }
    renderWithProviders(<Panel />)
    const start = await screen.findByTestId('instance-operate-start-from-terminal')
    fireEvent.click(start)
    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: '启动' })
    return { cache, start, confirm }
  }

  it('终端启动确认与克隆状态更新在同一轮执行时，不发起启动请求', async () => {
    loginMockUser()
    const { cache, confirm } = await openStartDialog()
    const before = cache.getMutationCache().getAll().length
    act(() => {
      cache.setQueryData(['instances', 2], (previous: object | undefined) => ({
        ...previous, statusReason: '克隆中：正在复制',
      }))
      expect(confirm).toBeInTheDocument()
      fireEvent.click(confirm)
    })
    expect(cache.getMutationCache().getAll()).toHaveLength(before)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it.each([
    ['搭建中', { statusReason: '搭建中：正在准备' }],
    ['导入中', { statusReason: '导入中：正在搬迁' }],
    ['克隆中', { statusReason: '克隆中：正在复制' }],
    ['等待复核', { lifecycle: { pendingReason: '等待进程核对' } }],
    ['旧版待确认提示', { statusReason: '操作结果待确认，等待状态收敛' }],
    ['已有请求', { lifecycle: { inFlight: true } }],
    ['工作节点离线', { lifecycle: { workerOffline: true } }],
    ['节点列表显示离线', { nodeId: 2, lifecycle: { business: 'unknown' } }],
  ] as const)('终端启动时遇到%s，入口禁用且已打开的确认框失效', async (_, change) => {
    loginMockUser()
    const submit = vi.fn()
    server.use(http.post('*/api/v1/instances/2/start', () => {
      submit()
      return HttpResponse.json({ taskId: 'sample' }, { status: 202 })
    }))
    const { cache, start } = await openStartDialog()
    act(() => {
      cache.setQueryData(['nodes'], [{ id: 1, status: 1 }, { id: 2, status: 0 }])
      cache.setQueryData(['instances', 2], (previous: object | undefined) => ({ ...previous, ...change }))
    })
    await waitFor(() => expect(start).toBeDisabled())
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    fireEvent.click(start)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(submit).not.toHaveBeenCalled()
  })

  it('仅有终端访问权限不能启动，移除操作权限也会取消待确认的启动', async () => {
    loginMockUser()
    await flushAuthDynamicImports()
    renderWithProviders(<TerminalPane instanceId={2} hideHeader />)
    const start = await screen.findByTestId('instance-operate-start-from-terminal')
    fireEvent.click(start)
    expect(await screen.findByRole('dialog')).toBeVisible()
    act(() => usePermissionsStore.setState({
      loaded: true, isPlatformAdmin: false, roleKey: 'member', nodes: new Set(['instance.read', 'terminal.access']),
    }))
    expect(start).toBeDisabled()
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('切换实例时原来的启动确认不会转给新实例', async () => {
    loginMockUser()
    function Switcher() {
      const [id, setId] = useState(2)
      return (
        <>
          <button data-testid="change-instance" onClick={() => setId(3)}>切换实例</button>
          <TerminalPane instanceId={id} hideHeader />
        </>
      )
    }
    renderWithProviders(<Switcher />)
    fireEvent.click(await screen.findByTestId('instance-operate-start-from-terminal'))
    expect(await screen.findByRole('dialog')).toBeVisible()
    fireEvent.click(screen.getByTestId('change-instance'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('停机实例点击「启动实例」先弹二次确认，确认后才 POST 启动请求', async () => {
    const user = userEvent.setup()
    loginMockUser()
    const startRequests: string[] = []
    server.use(
      http.get('*/api/v1/logs/federation', () => HttpResponse.json({ sourceTag: 'federated', items: [], coverage: { complete: true, targets: [] } })),
      http.post('*/api/v1/instances/2/start', ({ request }) => {
        startRequests.push(new URL(request.url).pathname)
        return HttpResponse.json({ taskId: 'task-start-2' }, { status: 202 })
      }),
    )
    renderWithProviders(<TerminalPane instanceId={2} hideHeader />)

    const startButton = await screen.findByRole('button', { name: '启动实例' })
    expect(startButton).toBeEnabled()
    await user.click(startButton)

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('启动实例「lobby-proxy」？')).toBeInTheDocument()
    expect(within(dialog).getByText('启动会占用该实例配置的 CPU/内存，并立即对玩家开放连接。')).toBeInTheDocument()
    expect(startRequests).toEqual([])

    await user.click(within(dialog).getByRole('button', { name: '启动' }))
    await waitFor(() => expect(startRequests).toEqual(['/api/v1/instances/2/start']))
  })

  it('运行中实例：挂载控制台（不显示停机占位）', async () => {
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    // 状态拉到 RUNNING 后挂载控制台。
    await findOutput()
    await findSocket()
    await waitFor(() => {
      expect(screen.queryByText(/实例未运行/)).not.toBeInTheDocument()
    })
    // 原「这条路径零 xterm」的守卫已退场：xterm 渲染壳全站下线，无 xterm 对象可断言；
    // 挂载成功的证据即上面的 findOutput()（DOM 输出区已就位）。
  })

  it('运行中实例：不显示读写徽标，重连为纯图标按钮；字号可在工具侧栏「排版」调整', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    // 字号落在输出区的行内 style 上（DOM 输出区的字号是纯 CSS，不再是 xterm option）。
    expect(await findOutput()).toHaveStyle({ fontSize: '14px' })
    expect(screen.queryByText('可写')).not.toBeInTheDocument()
    const reconnect = screen.getByRole('button', { name: '重新连接' })
    expect(reconnect).toBeInTheDocument()
    expect(reconnect).not.toHaveTextContent('重新连接')
    expect(reconnect.querySelector('svg')).not.toBeNull()

    // 打开工具侧栏，切到「排版」页签，用滑块调整字号。
    await user.click(screen.getByRole('button', { name: '终端工具' }))
    await user.click(await screen.findByRole('tab', { name: /排版/ }))
    fireEvent.change(screen.getByTestId('console-tool-font-size'), { target: { value: '15' } })
    expect((await screen.findAllByText('15px')).length).toBeGreaterThan(0)
    expect(await findOutput()).toHaveStyle({ fontSize: '15px' })
  })

  it('运行中实例：全屏按钮可切换并保留可访问状态', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    const fullscreen = screen.getByRole('button', { name: '全屏' })
    await user.click(fullscreen)

    expect(screen.getByRole('button', { name: '退出全屏' })).toHaveAttribute('aria-pressed', 'true')

    await user.click(screen.getByRole('button', { name: '退出全屏' }))
    expect(screen.getByRole('button', { name: '全屏' })).toHaveAttribute('aria-pressed', 'false')
  })

  it('运行中实例：搜索按钮和 Ctrl+F 打开控制台搜索，输入后显示匹配反馈', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    const ws = await findSocket()
    act(() => ws.emitMessage({ type: 'stdout', data: 'stop\nsay hello\nstop again\n' }))
    await user.click(screen.getByRole('button', { name: '搜索终端' }))

    const input = screen.getByRole('searchbox', { name: '搜索终端输入' })
    await user.type(input, 'stop')
    expect(within(screen.getByRole('search')).getByRole('status')).toHaveTextContent('第 1 / 2 项')

    await user.keyboard('{Escape}')
    expect(screen.queryByRole('searchbox', { name: '搜索终端输入' })).not.toBeInTheDocument()

    // Ctrl+F 由 TerminalPane 的 keydown 承接（原实现挂在 xterm 的自定义键处理上）。
    await user.click(screen.getByRole('textbox', { name: '控制台命令输入' }))
    await user.keyboard('{Control>}f{/Control}')
    expect(screen.getByRole('searchbox', { name: '搜索终端输入' })).toBeInTheDocument()
  })

  it('运行中实例：搜索高亮当前项，并支持上一条/下一条定位切换', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    const ws = await findSocket()
    act(() => {
      ws.emitMessage({ type: 'stdout', data: 'alpha stop\nbeta stop\nstop gamma\n' })
    })

    await user.click(screen.getByRole('button', { name: '搜索终端' }))
    await user.type(screen.getByRole('searchbox', { name: '搜索终端输入' }), 'stop')

    expect(within(screen.getByRole('search')).getByRole('status')).toHaveTextContent('第 1 / 3 项')
    expect(document.querySelectorAll('mark[data-terminal-search-match="true"]')).toHaveLength(3)
    expect(document.querySelector('mark[data-terminal-search-current="true"]')).toHaveTextContent('stop')
    // 当前项落在第 1 行（seq 0），取代旧实现对 scrollToLine(0) 的断言。
    expect(currentMatchSeq()).toBe('0')

    await user.click(screen.getByRole('button', { name: '下一条匹配' }))
    expect(within(screen.getByRole('search')).getByRole('status')).toHaveTextContent('第 2 / 3 项')
    expect(document.querySelectorAll('mark[data-terminal-search-current="true"]')).toHaveLength(1)
    expect(currentMatchSeq()).toBe('1')

    await user.click(screen.getByRole('button', { name: '上一条匹配' }))
    expect(within(screen.getByRole('search')).getByRole('status')).toHaveTextContent('第 1 / 3 项')
    expect(currentMatchSeq()).toBe('0')
  })

  it('WORKER_TOKEN_REJECTED 错误显示密钥不一致定向诊断，而非裸 [状态: error]', async () => {
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    const ws = await findSocket()
    act(() => {
      ws.emitMessage({
        type: 'state',
        state: 'error',
        code: 'WORKER_TOKEN_REJECTED',
        data: '终端令牌被 Worker 拒绝（HTTP 401）：该节点的 WS 令牌密钥与平台不一致。',
      })
    })

    // 断言渲染出的 DOM 而非缓冲字符串：诊断必须真的出现在用户眼前。
    expect(await screen.findByText('[终端令牌被节点拒绝]')).toBeInTheDocument()
    expect(screen.getByText(/WS 令牌密钥与平台不一致/)).toBeInTheDocument()
  })

  it('一般错误态带出 data 原因；无 data 维持原 [状态: xxx] 行为', async () => {
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    const ws = await findSocket()
    act(() => {
      ws.emitMessage({ type: 'state', state: 'error', data: '连接 Worker 失败: dial tcp: refused' })
      ws.emitMessage({ type: 'state', state: 'running' })
    })

    expect(await screen.findByText('[状态: error] 连接 Worker 失败: dial tcp: refused')).toBeInTheDocument()
    expect(screen.getByText('[状态: running]')).toBeInTheDocument()
    expect(screen.queryByText('[终端令牌被节点拒绝]')).not.toBeInTheDocument()
  })

  /** spec §2.2：Enter 提交整行 + 本地回显 kind:'command'；data 不补行尾（Worker 侧补）。 */
  it('运行中实例：命令栏 Enter 提交整行并本地回显', async () => {
    const user = userEvent.setup()
    loginMockUser()
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    await findOutput()
    const ws = await findSocket()
    await waitFor(() => expect(terminalSessionManager.getState(1)).toBe('connected'))

    await user.type(screen.getByRole('textbox', { name: '控制台命令输入' }), 'say 大家好{Enter}')

    // 本地回显：不等服务端就出现在输出区。
    expect(await screen.findByText('say 大家好')).toBeInTheDocument()
    expect(terminalSessionManager.getLines(1).at(-1)).toMatchObject({ kind: 'command', body: 'say 大家好' })
    // 整行下发一次，且不含额外换行（Worker 的 SendCommand 自己补 \n）。
    expect(ws.sent.map((raw) => JSON.parse(raw))).toEqual([
      { type: 'stdin', instanceId: '1', data: 'say 大家好' },
    ])
    // 提交后输入框清空。
    expect(screen.getByRole('textbox', { name: '控制台命令输入' })).toHaveValue('')
  })

  /** 回归：一次性 token 首连即被消费，重连必须重取。 */
  it('点重新连接必须重新拉取一次性 token，不复用已消费的旧 token', async () => {
    const user = userEvent.setup()
    loginMockUser()

    // 每次拉取返回递增的唯一 token，用于识别「是否重取 / 是否复用」。
    let tokenFetches = 0
    server.use(
      http.get('*/api/v1/instances/:id/terminal-token', () => {
        tokenFetches += 1
        return HttpResponse.json({
          token: `once-token-${tokenFetches}`,
          wsUrl: 'ws://localhost/_mock/terminal',
          expiresIn: 30,
        })
      }),
    )

    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    const firstSocket = await findSocket()
    const firstToken = new URL(firstSocket.url).searchParams.get('token')
    const fetchesBeforeReconnect = tokenFetches

    await user.click(screen.getByRole('button', { name: '重新连接' }))

    // 重连应新建一条 WS 连接。
    await waitFor(() => expect(wsSockets.length).toBeGreaterThan(1))
    const secondSocket = wsSockets.at(-1)!
    const secondToken = new URL(secondSocket.url).searchParams.get('token')

    // 重连必须重新拉取 token（bug 表现为 0 次重取）。
    expect(tokenFetches).toBeGreaterThan(fetchesBeforeReconnect)
    // 新连接携带的是新签发的一次性 token，而非复用首连已消费的旧 token。
    expect(secondToken).not.toBe(firstToken)
  })
})

/** 
 * 活路径接线守卫：`onlinePlayers`（补全的权威名册）与 `onNotify`（复制/跳转回执）
 * 在受控视图里都是**可选**的——缺省即静默降级（补全只剩控制台输出解析出的名册，回执直接丢弃）。
 * 这两处注入原挂在 `components/console/InstanceConsoleView` 上，而它已不在活路径里；
 * 本组用例把「活接线层必须注入这两者」钉在端到端行为上，避免再次无声退化。
 */
describe('TerminalPane 活路径接线（名册与提示通道必须注入）', () => {
  it('命令栏补全用得上 /players 的本实例名册', async () => {
    const user = userEvent.setup()
    loginMockUser()
    const { queryClient } = renderWithProviders(<TerminalPane instanceId={1} hideHeader />)
    const input = await screen.findByRole('textbox', { name: '控制台命令输入' })
    // 等待名册和终端分别就绪。只触发一次补全，避免在等待断言中反复改写输入。
    await waitFor(() => expect(queryClient.getQueryState(['players', 'online'])?.status).toBe('success'))
    await waitFor(() => expect(input).toBeEnabled())
    await user.type(input, 'kick Al')
    await user.keyboard('{Tab}')
    expect(input).toHaveValue('kick Alice ')
  })

  it('复制回执：输出区复制结果接回 toast，而不是静默丢弃', async () => {
    loginMockUser()
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn(async () => undefined) },
    })
    renderWithProviders(<TerminalPane instanceId={1} hideHeader />)

    const output = await findOutput()
    const ws = await findSocket()
    act(() => ws.emitMessage({ type: 'stdout', data: 'hello console\n' }))
    await screen.findByText('hello console')

    // Ctrl+A 全选缓冲 → 工具条「复制」：回执必须经 onNotify 变成 toast。
    // 限定在选区工具条内点：控制台头部另有一个同名「复制」菜单按钮。
    fireEvent.keyDown(output, { key: 'a', ctrlKey: true })
    const toolbar = await screen.findByTestId('console-selection-toolbar')
    fireEvent.click(within(toolbar).getByRole('button', { name: '复制' }))

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('已复制'))
  })
})


it('正式服终端保留输出，不开放原始命令输入和停机启动快捷方式', async () => {
  loginMockUser()
  db<{ id: number; tags: string }>('instances').update(1, { tags: '["environment:prod","namespace:prod"]' })
  renderWithProviders(<TerminalPane instanceId={1} hideHeader />)
  await findSocket()
  expect(await screen.findByTestId('console-command-input')).toBeDisabled()
  expect(screen.queryByTestId('instance-operate-start-from-terminal')).not.toBeInTheDocument()
})
