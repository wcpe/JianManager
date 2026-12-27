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

  it('监控页只展示指标，不再放置 ServerProbe 安装与版本操作', async () => {
    const { container } = renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '24h' })).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
    expect(screen.queryByText('直探信息（SLP / Query）')).not.toBeInTheDocument()
    expect(container.querySelector('[data-health-level]')).toBeNull()
    expect(screen.queryByText('ServerProbe 探针更新')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '更新探针' })).not.toBeInTheDocument()
  })

  it('保留数据来源、区间选择与注入的已观测区域，不再重复健康与直探卡', async () => {
    renderWithProviders(
      <MetricsSegment instanceUuid="inst-1" instanceId={1} observedRegionSlot={<div data-testid="observed-slot" />} />,
    )

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(screen.getByTestId('observed-slot')).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '7d' })).toHaveAttribute('aria-selected', 'false')
    const chip = document.querySelector('[data-metric-sources]')
    expect(chip).toHaveAttribute('data-metric-sources', 'probe,slp,query')
    expect(chip).toHaveTextContent('探针')
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
    expect(screen.queryByText('直探信息（SLP / Query）')).not.toBeInTheDocument()
  })

  it('探针未连接时监控页仍不显示安装操作', async () => {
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
    const { container } = renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.queryByText('探针未连接')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '更新并重启' })).not.toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
    expect(container.querySelector('[data-health-level]')).toBeNull()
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

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.queryByText('探针运行中（指标通道）')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '更新探针' })).not.toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
  })

  it('实时指标按阈值渲染趋势图，不再重复当前健康卡', async () => {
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
        sourceMask: 1,
      },
    })
    const { container } = renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={1} />)

    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.getByText('MSPT 危险 75ms')).toBeInTheDocument()
    expect(screen.getByText('CPU 危险 90%')).toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
    expect(container.querySelectorAll('[data-health-level]')).toHaveLength(0)
  })

  it('实例停机时仍加载历史趋势与区间选择，不渲染健康折叠条', async () => {
    const { container } = renderWithProviders(<MetricsSegment instanceUuid="inst-1" instanceId={2} />)

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '24h' })).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
    expect(screen.queryByText('实例未运行，当前指标已折叠；可继续查看下方历史曲线。')).not.toBeInTheDocument()
    expect(container.querySelector('[data-health-level]')).toBeNull()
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

  it('探针不可用：不再渲染健康条与直探卡，仍保留历史趋势', async () => {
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

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
    expect(screen.queryByText('直探信息（SLP / Query）')).not.toBeInTheDocument()
    expect(container.querySelector('[data-health-level]')).toBeNull()
    expect(container.querySelector('[data-metric-sources]')).toBeNull()
  })

  it('直探（SLP/Query）有数据：仅保留数据来源芯片，不再重复直探信息卡', async () => {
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

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    await waitFor(() => {
      const chip = document.querySelector('[data-metric-sources]')
      expect(chip).toHaveAttribute('data-metric-sources', 'probe,slp,query')
      expect(chip).toHaveTextContent('探针')
    })
    expect(screen.queryByText('直探信息（SLP / Query）')).not.toBeInTheDocument()
    expect(screen.queryByText('Hello MC')).not.toBeInTheDocument()
    expect(screen.queryByText('Steve')).not.toBeInTheDocument()
    expect(screen.queryByText('Paper')).not.toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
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
        processType: 'docker',
        cpuLimit: 1,
        memLimitMb: 1024,
        // 停机态：通过资源限额卡（依赖实例详情响应）作为稳定锚点。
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

    // 先等依赖实例详情的稳定锚点，证明实例已加载，再断言探针卡缺失，
    // 避免「实例详情尚未请求到」造成的假通过。
    expect(await screen.findByText('资源限额对比')).toBeInTheDocument()
    expect(screen.queryByText('ServerProbe 探针更新')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '更新并重启' })).not.toBeInTheDocument()
    expect(screen.queryByText('当前健康')).not.toBeInTheDocument()
  })
})
