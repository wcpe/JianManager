import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useAuthStore } from '@/stores/auth'
import { DEFAULT_INSTANCE_METRIC_PREFERENCES, writeInstanceMetricPreferences } from '@/lib/instances/instance-metric-prefs'
import { http, HttpResponse } from 'msw'

import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 * 无探针可用性语义（447）：探针不可用时 TPS/MSPT/在线数在页眉 vitals 带
 * 显式渲染「不可用」，**不再**显示 0 / -1 / 「需探针」伪值，并伴一枚 ServerProbe 未连接芯片。
 * CPU/内存/运行时长与探针无关，仍展示真实值。（密度治理后概览 KPI 卡行已并入页眉 vitals。）
 */
function vitalValue(label: string): HTMLElement {
  // 页眉 vitals 分段（密度治理后 KPI 卡行已并入页眉）：label 在 muted <span>，值在同 wrapper 的 <b>。
  const labelEl = screen.getAllByText(label).find((el) => el.tagName === 'SPAN' && el.parentElement?.querySelector('b'))
  expect(labelEl, `未找到 vitals 标签「${label}」`).toBeTruthy()
  return labelEl!.parentElement!.querySelector('b') as HTMLElement
}

describe('InstanceConsolePage 无探针可用性契约（447）', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('无探针仍展示 CPU、RSS、运行时长，TPS/在线数与图表按可用性显「不可用」', async () => {
    server.use(
      http.get(API('/instances/:id/metrics'), () => HttpResponse.json({
        tps: -1,
        onlinePlayers: -1,
        memoryMb: 1536,
        msptMillis: 0,
        threads: 0,
        cpuPercent: 37.4,
        heapMaxMb: 0,
        uptimeSeconds: 3661,
        worlds: [],
        probeAvailable: false,
        // 三源皆无（探针未装、SLP/Query 不可达）：可用性位全 false。
        playersAvailable: false,
        motdAvailable: false,
        versionAvailable: false,
        maxPlayersAvailable: false,
        playerNamesAvailable: false,
        pluginsAvailable: false,
        mapAvailable: false,
        slpAvailable: false,
        queryAvailable: false,
        sourceMask: 0,
      })),
      http.get(API('/instances/:id/server-state'), ({ params }) => HttpResponse.json({
        instanceId: Number(params.id),
        connected: false,
        available: false,
        state: null,
        error: '探针未连入',
      })),
      // 探针从未接入的实例没有任何历史序列（数据面一致口径：没有探针就没有采集），
      // devmock 默认供给序列不符合该场景——桩为空序列，图表走空态提示分支。
      http.get(API('/metrics/series'), () =>
        HttpResponse.json({ resolution: 'raw', from: '', to: '', series: [] }),
      ),
    )

    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })

    // 缩略与展开区使用同一来源，缺少探针时仍显示系统采集的真实读数。
    await userEvent.click(await screen.findByRole('button', { name: '收起指标' }))
    const compact = await screen.findByTestId('instance-compact-metrics')
    expect(await within(compact).findByText('37%')).toBeVisible()
    expect(vitalValue('CPU')).toHaveTextContent('37%')
    expect(vitalValue('内存')).toHaveTextContent('1536M')
    expect(screen.getByText('1h 1m')).toBeInTheDocument()

    // 顶栏（方案 B）：探针缺失折叠为聚合芯片，悬停可见说明。
    const chip = screen.getByText('ServerProbe 未连接')
    expect(chip.closest('span')).toHaveAttribute('title', '探针未连入，部分在线玩家与世界数据为预览值')

    // 页眉 vitals：TPS/MSPT/在线 均显「不可用」——不出现 0 / -1 / 「需探针」。
    expect(vitalValue('TPS')).toHaveTextContent('不可用')
    expect(vitalValue('MSPT')).toHaveTextContent('不可用')
    expect(vitalValue('在线')).toHaveTextContent('不可用')
    expect(screen.queryByText('需探针')).not.toBeInTheDocument()
    expect(screen.queryByText('-1/—')).not.toBeInTheDocument()
    // 「不可用」全页仅 vitals 三处（TPS/MSPT/在线，去重后无双份）。
    expect(screen.getAllByText('不可用')).toHaveLength(3)

    // 该卡片容器已由手写 `<section>` 换成共享 Card（渲染为 div + data-slot="card"），
    // 故定位方式随之改为按 data-slot 取整块卡片，断言内容不变。
    const chart = screen.getByRole('heading', { name: 'TPS / MSPT' }).closest('[data-slot="instance-panel-frame"]') as HTMLElement
    expect(within(chart).getByText('探针未连入，部分在线玩家与世界数据为预览值')).toBeInTheDocument()
    // 折条时代遗留类名已随手写 sparkline 一并移除；探针缺失时连图表曲线也不应渲染。
    expect(chart.querySelector('.grid-cols-24')).not.toBeInTheDocument()
    expect(chart.querySelector('.recharts-line-curve')).not.toBeInTheDocument()
    expect(screen.queryByText('TPS 低于 18，建议检查插件或实体数量')).not.toBeInTheDocument()
    expect(screen.queryByText('mock-api')).not.toBeInTheDocument()
  })
})

describe('监控页采样与网络显示偏好', () => {
  beforeEach(() => {
    loginMockUser()
    writeInstanceMetricPreferences(useAuthStore.getState().claimsUserId, DEFAULT_INSTANCE_METRIC_PREFERENCES)
  })

  it('页头和监控分区共享实时采样及一小时曲线，仅指标趋势采集区域', async () => {
    const live: boolean[] = []
    const series: string[] = []
    const record = ({ request }: { request: Request }) => {
      const url = new URL(request.url)
      if (url.pathname.endsWith('/instances/1/metrics')) live.push(url.searchParams.get('observedRegions') === 'true')
      if (url.pathname.endsWith('/metrics/series') && url.searchParams.get('range') === '1h' &&
        url.searchParams.get('scope') === 'instance') series.push(url.searchParams.get('metrics') ?? '')
    }
    server.events.on('request:start', record)
    try {
      const user = userEvent.setup()
      renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=monitor&section=metrics' })
      await screen.findByTestId('monitor-section-metrics')
      await waitFor(() => expect(live).toContain(true))
      await waitFor(() => expect(series.some((metrics) => metrics.includes('inst_threads'))).toBe(true))
      expect(live).toEqual([true])
      expect(series).toHaveLength(1)
      expect(series[0]).toContain('inst_cpu_pct')
      expect(series[0]).toContain('inst_tps')
      await user.click(screen.getByTestId('monitor-subtab-server'))
      await waitFor(() => expect(live).toEqual([true, false]))
      await user.click(screen.getByTestId('monitor-subtab-metrics'))
      await waitFor(() => expect(live).toEqual([true, false, true]))
    } finally {
      server.events.removeListener('request:start', record)
    }
  })

  it.each(['netTx', 'netRx'] as const)('只显示 %s 时读数、提示和曲线均采用该方向', async (key) => {
    const prefs = DEFAULT_INSTANCE_METRIC_PREFERENCES
    const tx = key === 'netTx'
    writeInstanceMetricPreferences(useAuthStore.getState().claimsUserId, {
      ...prefs, visible: { ...prefs.visible, netTx: tx, netRx: !tx },
    })
    const points = (values: number[]) => values.map((avg, ts) => ({ avg, ts }))
    server.use(http.get(API('/metrics/series'), () => HttpResponse.json({
      series: [
        { metricKey: 'node_net_rx_rate', points: points([100, 200]) },
        { metricKey: 'node_net_tx_rate', points: points([400, 300]) },
      ],
    })))
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=monitor&section=server' })
    const card = await screen.findByTestId('instance-metric-card-network')
    await waitFor(() => expect(card.querySelector('polyline')).not.toBeNull())
    expect(card).toHaveTextContent(tx ? '↑' : '↓')
    expect(card).not.toHaveTextContent(tx ? '↓' : '↑')
    expect(card.getAttribute('title')).not.toContain(tx ? '↓' : '↑')
    expect(card.querySelector('polyline')).toHaveAttribute(
      'points', tx ? '0.0,1.0 100.0,21.0' : '0.0,21.0 100.0,1.0',
    )
  })
})
