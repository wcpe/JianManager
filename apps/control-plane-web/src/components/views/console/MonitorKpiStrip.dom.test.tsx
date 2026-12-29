import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import type { InstanceMetricsData } from '@/lib/instances/instance-metrics'
import type { ServerStateResponse } from '@/lib/console/server-state'
import MonitorKpiStrip, { type MonitorKpiStripProps } from './MonitorKpiStrip'

/** 构造一份完整指标对象，测试只需覆盖关心的字段。 */
function metrics(overrides: Partial<InstanceMetricsData> = {}): InstanceMetricsData {
  return {
    tps: 20,
    onlinePlayers: 0,
    memoryMb: 0,
    msptMillis: 1,
    threads: 0,
    cpuPercent: 0,
    heapMaxMb: 0,
    uptimeSeconds: 0,
    worlds: null,
    probeAvailable: false,
    playersAvailable: false,
    motd: '',
    motdAvailable: false,
    version: '',
    versionAvailable: false,
    favicon: '',
    maxPlayers: 0,
    maxPlayersAvailable: false,
    playerNames: null,
    playerNamesAvailable: false,
    playerNamesPartial: false,
    plugins: null,
    pluginsAvailable: false,
    map: '',
    mapAvailable: false,
    slpAvailable: false,
    queryAvailable: false,
    sourceMask: 0,
    ...overrides,
  }
}

function serverState(overrides: Partial<ServerStateResponse> = {}): ServerStateResponse {
  return {
    instanceId: 1,
    connected: false,
    available: false,
    state: null,
    ...overrides,
  }
}

describe('MonitorKpiStrip', () => {
  it('展示 6 张 KPI 卡并格式化 CPU/内存/线程/运行时长/健康/端口', () => {
    renderWithProviders(
      <MonitorKpiStrip
        status="RUNNING"
        metrics={metrics({
          cpuPercent: 42.4,
          memoryMb: 1024,
          heapMaxMb: 2048,
          threads: 37,
          uptimeSeconds: 3660,
        })}
        serverState={serverState({ connected: true, available: true })}
        serverPort={25565}
        queryPort={25577}
        probePort={25580}
      />,
    )

    const strip = screen.getByTestId('monitor-kpi-strip')
    expect(strip).toHaveClass('grid', 'grid-cols-2', 'min-[22.5rem]:grid-cols-3', 'xl:grid-cols-6')
    for (const id of ['cpu', 'memory', 'threads', 'uptime', 'health', 'ports']) {
      expect(screen.getByTestId(`monitor-kpi-${id}`)).toBeInTheDocument()
    }

    const cpu = screen.getByTestId('monitor-kpi-cpu')
    expect(within(cpu).getByText('CPU')).toBeInTheDocument()
    expect(within(cpu).getByText('42%')).toBeInTheDocument()

    const memory = screen.getByTestId('monitor-kpi-memory')
    expect(within(memory).getByText('1G / 2G')).toBeInTheDocument()

    expect(within(screen.getByTestId('monitor-kpi-threads')).getByText('37')).toBeInTheDocument()
    expect(within(screen.getByTestId('monitor-kpi-uptime')).getByText('1h 1m')).toBeInTheDocument()

    const health = screen.getByTestId('monitor-kpi-health')
    expect(health).toHaveAttribute('data-health-state', 'reachable')
    expect(within(health).getByText('可达')).toHaveClass('text-status-success')

    const ports = screen.getByTestId('monitor-kpi-ports')
    expect(within(ports).getByText('游戏')).toBeInTheDocument()
    expect(within(ports).getByText(':25565')).toBeInTheDocument()
    expect(within(ports).getByText('查询')).toBeInTheDocument()
    expect(within(ports).getByText(':25577')).toBeInTheDocument()
    expect(within(ports).getByText('探针')).toBeInTheDocument()
    expect(within(ports).getByText(':25580')).toBeInTheDocument()
  })

  it.each(['STOPPED', 'CRASHED'])('%s 时收起旧读数，只保留健康状态和监听端口', (status) => {
    renderWithProviders(
      <MonitorKpiStrip
        status={status}
        metrics={metrics({ cpuPercent: 85, memoryMb: 512, uptimeSeconds: 120 })}
        serverState={serverState({ available: true, state: { jvm: { threadCount: 59 } } })}
        serverPort={25565}
      />,
    )
    const strip = within(screen.getByTestId('monitor-kpi-strip'))
    for (const metric of ['cpu', 'memory', 'threads', 'uptime']) {
      expect(strip.queryByTestId(`monitor-kpi-${metric}`)).toBeNull()
    }
    expect(strip.getByTestId('monitor-kpi-health')).toHaveTextContent('不可达')
    expect(strip.getByTestId('monitor-kpi-port-game')).toHaveTextContent(':25565')
  })

  it('缺测值显示破折号，无堆上限显示 RSS，线程缺失回退服务端状态', () => {
    renderWithProviders(
      <MonitorKpiStrip
        serverState={serverState({ state: { jvm: { threadCount: 59 } } })}
      />,
    )

    expect(within(screen.getByTestId('monitor-kpi-cpu')).getByText('—')).toBeInTheDocument()
    expect(within(screen.getByTestId('monitor-kpi-memory')).getByText('—')).toBeInTheDocument()
    expect(within(screen.getByTestId('monitor-kpi-uptime')).getByText('—')).toBeInTheDocument()
    expect(within(screen.getByTestId('monitor-kpi-threads')).getByText('59')).toBeInTheDocument()
    expect(within(screen.getByTestId('monitor-kpi-health')).getByText('未知')).toBeInTheDocument()
  })

  it('无 JVM 堆时内存显示 RSS；线程为 0 回退服务端状态', () => {
    renderWithProviders(
      <MonitorKpiStrip
        metrics={metrics({ memoryMb: 512, heapMaxMb: 0, threads: 0 })}
        serverState={serverState({ state: { jvm: { threadCount: 44 } } })}
      />,
    )
    expect(within(screen.getByTestId('monitor-kpi-memory')).getByText('512M RSS')).toBeInTheDocument()
    expect(within(screen.getByTestId('monitor-kpi-threads')).getByText('44')).toBeInTheDocument()
  })

  it('线程为 0 且无服务端回退值时显示破折号', () => {
    renderWithProviders(
      <MonitorKpiStrip metrics={metrics({ memoryMb: 512, heapMaxMb: 0, threads: 0 })} />,
    )
    expect(within(screen.getByTestId('monitor-kpi-threads')).getByText('—')).toBeInTheDocument()
  })

  it('CPU > 85 与内存占用 > 90% 显示警示色', () => {
    renderWithProviders(
      <MonitorKpiStrip
        metrics={metrics({
          cpuPercent: 92,
          memoryMb: 1900,
          heapMaxMb: 2048,
          threads: 12,
          uptimeSeconds: 65,
        })}
      />,
    )

    expect(within(screen.getByTestId('monitor-kpi-cpu')).getByText('92%')).toHaveClass('text-status-warning')
    expect(within(screen.getByTestId('monitor-kpi-memory')).getByText('1.9G / 2G')).toHaveClass('text-status-warning')
    expect(within(screen.getByTestId('monitor-kpi-uptime')).getByText('1m')).toBeInTheDocument()
  })

  it.each<{
    name: string
    props: Partial<MonitorKpiStripProps>
    attr: string
    label: string
    tone: string
  }>([
    {
      name: '实例未加载 → 未知',
      props: {},
      attr: 'unknown',
      label: '未知',
      tone: 'text-muted-foreground',
    },
    {
      name: '非运行中 → 不可达',
      props: { status: 'STOPPED' },
      attr: 'unreachable',
      label: '不可达',
      tone: 'text-status-danger',
    },
    {
      name: '运行中且探针取回成功 → 可达',
      props: { status: 'RUNNING', serverState: serverState({ connected: true, available: true }) },
      attr: 'reachable',
      label: '可达',
      tone: 'text-status-success',
    },
    {
      name: '运行中探针在位但取不回 → 超时',
      props: { status: 'RUNNING', serverState: serverState({ connected: true, available: false }) },
      attr: 'timeout',
      label: '超时',
      tone: 'text-status-warning',
    },
    {
      name: '运行中但无探针 → 未知',
      props: { status: 'RUNNING', serverState: serverState({ connected: false, available: false }) },
      attr: 'unknown',
      label: '未知',
      tone: 'text-muted-foreground',
    },
  ])('健康四态：$name', ({ props, attr, label, tone }) => {
    renderWithProviders(<MonitorKpiStrip {...props} />)

    const health = screen.getByTestId('monitor-kpi-health')
    expect(health).toHaveAttribute('data-health-state', attr)
    expect(within(health).getByText(label)).toHaveClass(tone)
  })

  it('未声明任何端口时显示空态', () => {
    renderWithProviders(<MonitorKpiStrip />)

    const ports = screen.getByTestId('monitor-kpi-ports')
    expect(within(ports).getByText('未声明端口')).toBeInTheDocument()
    expect(within(ports).queryByTestId('monitor-kpi-port-game')).not.toBeInTheDocument()
    expect(within(ports).queryByTestId('monitor-kpi-port-query')).not.toBeInTheDocument()
    expect(within(ports).queryByTestId('monitor-kpi-port-probe')).not.toBeInTheDocument()
  })

  it('仅展示已声明端口，忽略 0 值端口', () => {
    renderWithProviders(<MonitorKpiStrip serverPort={0} queryPort={25577} probePort={0} />)

    const ports = screen.getByTestId('monitor-kpi-ports')
    expect(within(ports).queryByTestId('monitor-kpi-port-game')).not.toBeInTheDocument()
    expect(within(ports).getByTestId('monitor-kpi-port-query')).toHaveTextContent('查询')
    expect(within(ports).getByTestId('monitor-kpi-port-query')).toHaveTextContent(':25577')
    expect(within(ports).queryByTestId('monitor-kpi-port-probe')).not.toBeInTheDocument()
    expect(within(ports).queryByText('未声明端口')).not.toBeInTheDocument()
  })
})

it.each([[false, 95, '—'], [true, 0, '0%'], [true, 12.5, '13%']] as const)(
  'CPU 可用位 %s 决定是否显示 %s', (cpuAvailable, cpuPercent, expected) => {
    renderWithProviders(<MonitorKpiStrip status="RUNNING" metrics={metrics({ cpuAvailable, cpuPercent })} />)
    expect(within(screen.getByTestId('monitor-kpi-cpu')).getByText(expected)).toBeVisible()
  },
)
