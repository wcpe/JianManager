import { beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'

import { mockInject } from '@jianmanager/devmock/inject'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import MetricsSegment from './MetricsSegment'

beforeAll(() => {
  if (!('ResizeObserver' in globalThis)) {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  }
})

/** MetricsSegment 详情页监控增强：探针版本选择、安装指引与当前指标阈值色条。 */
describe('MetricsSegment（mock 假后端）', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('展示 ServerProbe 当前版本与实例继承选择', async () => {
    renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('ServerProbe 探针更新')).toBeInTheDocument()
    expect(screen.getByText('探针已连接')).toBeInTheDocument()
    expect(screen.getByText(/当前版本: 0\.2\.0 · 全局默认/)).toBeInTheDocument()
    // Radix trigger 无 value 属性：断言选中项文本（继承全局版本）。
    expect(screen.getByRole('combobox', { name: '实例版本' })).toHaveTextContent('继承')
  })

  it('探针未连接时显示可操作安装指引', async () => {
    mockInject('get', '/instances/:id/probe/update', {
      kind: 'status',
      status: 200,
      body: {
        instanceId: 1,
        instanceUuid: 'inst-1',
        probeConnected: false,
        versionId: 1,
        version: '0.2.0',
        versionOrigin: 'global',
        lastPushedAt: null,
      },
    })
    // 指标通道也不可用时才标「未连接」（避免 metrics.probeAvailable 默认真把状态盖住）。
    mockInject('get', '/instances/:id/metrics', {
      kind: 'status',
      status: 200,
      body: {
        tps: 20,
        onlinePlayers: 0,
        memoryMb: 512,
        msptMillis: 2,
        threads: 40,
        cpuPercent: 5,
        heapMaxMb: 1024,
        uptimeSeconds: 60,
        worlds: [],
        probeAvailable: false,
      },
    })
    renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('探针未连接')).toBeInTheDocument()
    expect(screen.getByText(/可先下发当前版本/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '更新并重启' })).toBeEnabled()
  })

  it('F2：桥未连但 metrics.probeAvailable 时显示运行中，未选版本不掩盖运行态', async () => {
    mockInject('get', '/instances/:id/probe/update', {
      kind: 'status',
      status: 200,
      body: {
        instanceId: 1,
        instanceUuid: 'inst-1',
        probeConnected: false,
        versionId: 0,
        version: '',
        versionError: '制品版本库未配置',
        lastPushedAt: null,
      },
    })
    mockInject('get', '/instances/:id/metrics', {
      kind: 'status',
      status: 200,
      body: {
        tps: 20,
        onlinePlayers: 0,
        memoryMb: 560,
        msptMillis: 1,
        threads: 50,
        cpuPercent: 2,
        heapMaxMb: 2048,
        uptimeSeconds: 86400,
        worlds: [],
        probeAvailable: true,
      },
    })
    renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('探针运行中（指标通道）')).toBeInTheDocument()
    expect(screen.getByText(/制品版本库未配置/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '更新探针' })).toBeDisabled()
    expect(screen.queryByText('探针未连接')).not.toBeInTheDocument()
  })

  it('当前 TPS/MSPT/CPU 按阈值标记危险态', async () => {
    mockInject('get', '/instances/:id/metrics', {
      kind: 'status',
      status: 200,
      body: {
        tps: 15,
        onlinePlayers: 12,
        memoryMb: 2048,
        msptMillis: 80,
        threads: 86,
        cpuPercent: 95,
        heapMaxMb: 4096,
        uptimeSeconds: 86400,
        worlds: [],
        probeAvailable: true,
      },
    })
    const { container } = renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('当前健康')).toBeInTheDocument()
    await waitFor(() => expect(container.querySelectorAll('[data-health-level="danger"]')).toHaveLength(3))
  })

  it('实例停机时折叠当前健康指标，避免误展示实时数值', async () => {
    renderWithProviders(<MetricsSegment instanceUuid="inst-2" instanceId={2} />)

    expect(await screen.findByText('当前健康')).toBeInTheDocument()
    expect(screen.getByText('实例未运行，当前指标已折叠；可继续查看下方历史曲线。')).toBeInTheDocument()
  })

  it('历史 TPS/MSPT/CPU 曲线显示阈值标记', async () => {
    renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.getByText('TPS 危险 16')).toBeInTheDocument()
    expect(screen.getByText('MSPT 警戒 50ms')).toBeInTheDocument()
    expect(screen.getByText('MSPT 危险 75ms')).toBeInTheDocument()
    expect(screen.getByText('CPU 警戒 75%')).toBeInTheDocument()
    expect(screen.getByText('CPU 危险 90%')).toBeInTheDocument()
  })

  it('探针不可用：当前健康 TPS/MSPT 显「不可用」，CPU 仍显值', async () => {
    mockInject('get', '/instances/:id/metrics', {
      kind: 'status',
      status: 200,
      body: {
        tps: 0,
        onlinePlayers: 0,
        memoryMb: 512,
        msptMillis: 0,
        threads: 0,
        cpuPercent: 5,
        heapMaxMb: 1024,
        uptimeSeconds: 60,
        worlds: [],
        probeAvailable: false,
        playersAvailable: false,
        slpAvailable: false,
        queryAvailable: false,
        sourceMask: 0,
      },
    })
    const { container } = renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('当前健康')).toBeInTheDocument()
    // TPS + MSPT 两枚「不可用」；CPU 与探针无关，仍按阈值渲染（不进入 unavailable 态）。
    expect(container.querySelectorAll('[data-health-level="unavailable"]')).toHaveLength(2)
    expect(container.querySelectorAll('[data-health-level="unavailable"]')[0]).toHaveTextContent('不可用')
  })

  it('直探（SLP/Query）有数据：展示直探信息卡与来源芯片（447）', async () => {
    mockInject('get', '/instances/:id/metrics', {
      kind: 'status',
      status: 200,
      body: {
        tps: 15,
        onlinePlayers: 5,
        memoryMb: 1024,
        msptMillis: 10,
        threads: 40,
        cpuPercent: 5,
        heapMaxMb: 2048,
        uptimeSeconds: 60,
        worlds: [],
        probeAvailable: true,
        playersAvailable: true,
        motd: 'Hello MC',
        motdAvailable: true,
        version: '1.20.4',
        versionAvailable: true,
        maxPlayers: 20,
        maxPlayersAvailable: true,
        playerNames: ['Steve'],
        playerNamesAvailable: true,
        playerNamesPartial: false,
        plugins: ['Paper'],
        pluginsAvailable: true,
        map: 'world',
        mapAvailable: true,
        slpAvailable: true,
        queryAvailable: true,
        sourceMask: 7,
      },
    })
    renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('直探信息（SLP / Query）')).toBeInTheDocument()
    expect(screen.getByText('Hello MC')).toBeInTheDocument()
    expect(screen.getByText('1.20.4')).toBeInTheDocument()
    expect(screen.getByText('Steve')).toBeInTheDocument()
    expect(screen.getByText('Paper')).toBeInTheDocument()
    const chip = document.querySelector('[data-metric-sources]')
    expect(chip).toHaveAttribute('data-metric-sources', 'probe,slp,query')
    expect(chip).toHaveTextContent('探针')
  })

  // ServerProbe 是 Bukkit 插件，代理/Beacon/通用二进制都加载不了——
  // 与后端 model.IsProbeApplicable 同口径，这类实例不渲染探针卡（不出现必失败的「更新探针」按钮）。
  it.each([
    { name: '代理实例', type: 'minecraft_java', role: 'proxy' },
    { name: 'Beacon 实例', type: 'generic', role: 'beacon' },
    { name: '通用二进制实例', type: 'generic', role: 'universal' },
    { name: '历史误记 type 的 Beacon', type: 'minecraft_java', role: 'beacon' },
  ])('$name 不渲染探针卡', async ({ type, role }) => {
    mockInject('get', '/instances/:id', {
      kind: 'status',
      status: 200,
      body: {
        id: 1,
        uuid: 'inst-1',
        nodeId: 1,
        name: 'na',
        type,
        role,
        processType: 'daemon',
        // 停机态：与探针卡无关的 HealthStrip 会渲染固定的折叠文案，可作稳定锚点。
        status: 'STOPPED',
        startCommand: 'x',
        workDir: '/servers/na',
        serverPort: 25565,
        autoStart: false,
        autoRestart: true,
        tags: '[]',
        createdAt: '2026-01-01T00:00:00Z',
      },
    })
    renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    // 先等与本卡无关的稳定锚点（停机折叠文案），证明实例详情已加载，再断言探针卡缺失，
    // 避免「实例详情尚未请求到」造成的假通过。
    await screen.findByText('实例未运行，当前指标已折叠；可继续查看下方历史曲线。')
    expect(screen.queryByText('ServerProbe 探针更新')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '更新并重启' })).not.toBeInTheDocument()
  })
})
