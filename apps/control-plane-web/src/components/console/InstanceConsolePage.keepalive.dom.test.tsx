import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'

import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'

import { MockWebSocket, resetTerminalHarness, wsSockets } from '@/test/xterm-ws-harness'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import InstanceConsolePage from './InstanceConsolePage'

// MetricsSegment 图表（recharts）依赖 ResizeObserver 实测宽度，jsdom 无之 → 补桩。
beforeAll(() => {
  if (!('ResizeObserver' in globalThis)) {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  }
})

let capturedQueryClient: QueryClient | null = null
function CaptureQueryClient({ onClient }: { onClient: (qc: QueryClient) => void }) {
  const qc = useQueryClient()
  useEffect(() => onClient(qc), [qc, onClient])
  return null
}

async function findSocket() {
  // 实例详情与终端模块先后就绪，连接还要等待首次凭据请求。不把这些时间叠进默认的一秒。
  await screen.findByTestId('console-output', {}, { timeout: 5000 })
  await waitFor(() => expect(wsSockets.length).toBeGreaterThan(0), { timeout: 5000 })
  return wsSockets.at(-1)!
}

/** 
 *页签 keep-alive：访问过的页签切走不卸载（Activity 隐藏），
 * 终端 WS 不断、缓冲与本地状态保留，隐藏页签轮询暂停。
 * seed：实例 1 = survival-1 RUNNING（mocks/handlers/domains/instance.ts）。
 */
describe('InstanceConsolePage 页签 keep-alive', () => {
  beforeEach(() => {
    loginMockUser()
    resetTerminalHarness()
    capturedQueryClient = null
    vi.stubGlobal('WebSocket', MockWebSocket)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('终端页签往返 5 次：WS 连接数保持 1、行缓冲不重建、滚动缓冲保留', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=terminal' })

    // 终端首连：一条 WS + 一个常驻会话（起输出区是 DOM 虚拟列表，非 xterm）。
    const socket = await findSocket()
    await waitFor(() => expect(terminalSessionManager.hasSession(1)).toBe(true))
    act(() => socket.emitMessage({ type: 'stdout', data: 'keepalive-buffer-line\n' }))
    expect(screen.getByText('keepalive-buffer-line')).toBeInTheDocument()
    const bufferBefore = terminalSessionManager.getLines(1)

    // 终端 ↔ 玩家页签往返 5 次。
    for (let i = 0; i < 5; i++) {
      await user.click(screen.getByRole('tab', { name: '玩家' }))
      await user.click(screen.getByRole('tab', { name: '控制台' }))
    }

    // WS 未断未重连，缓冲仍在 DOM（Activity 隐藏保留）。
    expect(wsSockets).toHaveLength(1)
    expect(socket.closedByClient).toBe(false)
    // 原「xterm 未重建」的断言已退场：xterm 渲染壳全站下线，不再有可断言的 xterm 实例。
    // 保活语义改由这条更强的证据承担——往返期间没有新行，缓冲快照引用必须**完全相同**
    // （引用变了就说明缓冲对象被换过）。
    expect(terminalSessionManager.getLines(1)).toBe(bufferBefore)
    expect(screen.getByText('keepalive-buffer-line')).toBeInTheDocument()

    // 切走期间服务端继续推送，缓冲连续（WS 在管理器手里持续收数据）。
    await user.click(screen.getByRole('tab', { name: '玩家' }))
    act(() => socket.emitMessage({ type: 'stdout', data: 'pushed-while-hidden\n' }))
    await user.click(screen.getByRole('tab', { name: '控制台' }))
    expect(screen.getByText('pushed-while-hidden')).toBeInTheDocument()
  })

  it('页签本地状态保留：终端搜索词切走切回不丢', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=terminal' })

    await findSocket()
    await user.click(await screen.findByRole('button', { name: '搜索终端' }))
    await user.type(screen.getByRole('searchbox', { name: '搜索终端输入' }), 'stop')

    await user.click(screen.getByRole('tab', { name: '玩家' }))
    await user.click(screen.getByRole('tab', { name: '控制台' }))

    expect(screen.getByRole('searchbox', { name: '搜索终端输入' })).toHaveValue('stop')
  })

  it('隐藏页签停轮询：监控页签切走后 metricSeries 查询观察者归零（数据保留缓存）', async () => {
    const user = userEvent.setup()
    renderWithProviders(
      <>
        <CaptureQueryClient onClient={(qc) => { capturedQueryClient = qc }} />
        <InstanceConsolePage instanceId={1} />
      </>,
      { route: '/instances/1?tab=metrics' },
    )

    // 监控页签激活：metricSeries 查询有活跃观察者（30s 轮询由观察者驱动）。
    await waitFor(() => {
      const queries = capturedQueryClient!.getQueryCache().findAll({ queryKey: ['metricSeries'] })
      expect(queries.length).toBeGreaterThan(0)
      expect(queries.some((q) => q.getObserversCount() > 0)).toBe(true)
    })

    // 切到概览：监控页签 Activity 隐藏 → effects 卸载 → 其查询订阅暂停（轮询停止）。
    // 概览自身也用 metricSeries 画 TPS/MSPT 曲线（去 mock-api），概览可见时其查询活跃；
    // 它与监控页签的宽查询 queryKey 不同——queryKey 第 5 位是逗号合并的指标过滤串，
    // 概览为 'inst_tps,inst_mspt'，精确排除它来只校验监控页签查询归零。
    await user.click(screen.getByRole('tab', { name: '概览' }))
    await waitFor(() => {
      const queries = capturedQueryClient!.getQueryCache().findAll({ queryKey: ['metricSeries'] })
        .filter((q) => q.queryKey[4] !== 'inst_tps,inst_mspt')
      expect(queries.length).toBeGreaterThan(0)
      expect(queries.every((q) => q.getObserversCount() === 0)).toBe(true)
    })
    // 缓存数据未被清除：切回可瞬时呈现。
    const cached = capturedQueryClient!.getQueryCache().findAll({ queryKey: ['metricSeries'] })
    expect(cached.length).toBeGreaterThan(0)

    // 切回监控：订阅恢复。
    await user.click(screen.getByRole('tab', { name: '监控' }))
    await waitFor(() => {
      const queries = capturedQueryClient!.getQueryCache().findAll({ queryKey: ['metricSeries'] })
      expect(queries.some((q) => q.getObserversCount() > 0)).toBe(true)
    })
  })
})
