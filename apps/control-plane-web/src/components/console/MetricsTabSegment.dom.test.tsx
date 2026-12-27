import { beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'

import { mockInject } from '@jianmanager/devmock/inject'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import { DirectProbeSummary } from './MetricsFallbackSegment'
import MetricsTabSegment from './MetricsTabSegment'

beforeAll(() => {
  if (!('ResizeObserver' in globalThis)) {
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
  }
})

/** 注入实例 metrics：probeAvailable 决定走全量还是轻量（tps 用 -1 模拟探针缺失时的伪值）。 */
function injectMetrics(probeAvailable: boolean) {
  mockInject('get', '/instances/:id/metrics', {
    kind: 'status',
    status: 200,
    body: {
      tps: probeAvailable ? 19.8 : -1,
      onlinePlayers: probeAvailable ? 12 : -1,
      memoryMb: 1536,
      msptMillis: probeAvailable ? 28 : -1,
      threads: 86,
      cpuPercent: 37.4,
      heapMaxMb: probeAvailable ? 4096 : 0,
      uptimeSeconds: 3661,
      worlds: [],
      probeAvailable,
    },
  })
}

/** 
 *§2.1：`metrics` Tab 同一页签内按探针有无呈现两套样式——
 * 有探针 → ServerProbe 全量视图；无探针 → 轻量进程/直探视图。实例 1 为 backend 画像。
 */
describe('MetricsTabSegment（探针有无两套样式）', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('探针可用 → 保留趋势图、区间与数据来源，不再渲染健康条和内嵌诊断', async () => {
    injectMetrics(true)
    renderWithProviders(<MetricsTabSegment instanceId={1} />)

    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '24h' })).toHaveAttribute('aria-selected', 'true')
    await waitFor(() => expect(document.querySelector('[data-metric-sources]')).toHaveAttribute('data-metric-sources', 'probe'))
    expect(screen.queryByText('ServerProbe 探针更新')).toBeNull()
    expect(screen.queryByText('探针深诊')).toBeNull()
    expect(screen.queryByText('当前健康')).toBeNull()
    expect(screen.queryByTestId('metrics-fallback')).toBeNull()
    expect(screen.queryByTestId('process-panel')).toBeNull()
    expect(screen.queryByTestId('direct-probe-summary')).toBeNull()
  })

  it('停机后即使实时探针已断开，仍可查看历史曲线和区间', async () => {
    injectMetrics(false)
    renderWithProviders(<MetricsTabSegment instanceId={21} />)
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: '24h' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.queryByTestId('metrics-fallback')).toBeNull()
    expect(document.querySelector('[data-metric-sources]')).toBeNull()
  })

  it('探针不可用 → 切到轻量视图（降级说明 + 直探摘要），不再渲染 ProcessPanel，不落 -1 伪值', async () => {
    injectMetrics(false)
    renderWithProviders(<MetricsTabSegment instanceId={1} />)

    expect(await screen.findByTestId('metrics-fallback')).toBeInTheDocument()
    expect(screen.getByText('轻量监控（探针不可用）')).toBeInTheDocument()
    expect(screen.getByText('探针不可用，已切换为节点进程指标与直探摘要；TPS/世界/区块等 ServerProbe 专属指标不可用。')).toBeInTheDocument()
    // 进程数字已由顶部 KPI 承载，轻量视图不再重复 ProcessPanel。
    expect(screen.queryByTestId('process-panel')).toBeNull()
    // 无直探 → 显式「不可用」，不落 -1/-- 占位。
    expect(screen.getByTestId('direct-probe-summary')).toBeInTheDocument()
    expect(screen.getByText('直探不可用：MC 直探（SLP）尚未接入。')).toBeInTheDocument()
    // 探针全量视图（探针卡 / 当前健康 / 诊断）不得出现。
    expect(screen.queryByText('ServerProbe 探针更新')).toBeNull()
    expect(screen.queryByText('当前健康')).toBeNull()
    expect(screen.queryByText('探针深诊')).toBeNull()
    expect(screen.queryByText('历史指标')).toBeNull()
    // 探针缺失时的伪值 -1 不得透传到轻量视图。
    expect(screen.queryByText('-1')).toBeNull()
  })

  it('Folia 实例保留已观测区域与历史趋势，不在监控分区内嵌诊断', async () => {
    renderWithProviders(<MetricsTabSegment instanceId={11} />)

    expect(await screen.findByTestId('observed-region-panel')).toBeInTheDocument()
    expect(await screen.findByText('历史指标')).toBeInTheDocument()
    expect(await screen.findByText('TPS 警戒 18')).toBeInTheDocument()
    await waitFor(() => {
      const chip = document.querySelector('[data-metric-sources]')
      expect(chip).toHaveAttribute('data-metric-sources', 'probe,slp,query')
    })
    expect(screen.queryByText('探针深诊')).toBeNull()
    expect(screen.queryByText('当前健康')).toBeNull()
  })
})

describe('DirectProbeSummary 直探可用态（接入后）', () => {
  it('有直探数据时呈现 MOTD/在线/版本/延迟，不落占位', () => {
    renderWithProviders(
      <DirectProbeSummary
        summary={{ motd: 'A Minecraft Server', onlinePlayers: 5, maxPlayers: 20, version: '1.20.4', latencyMs: 23 }}
      />,
    )
    const card = screen.getByTestId('direct-probe-summary')
    expect(within(card).getByText('A Minecraft Server')).toBeInTheDocument()
    expect(within(card).getByText('5 / 20')).toBeInTheDocument()
    expect(within(card).getByText('1.20.4')).toBeInTheDocument()
    expect(within(card).getByText('23ms')).toBeInTheDocument()
  })

  it('无直探数据时显式「不可用」，不留破折号占位', () => {
    renderWithProviders(<DirectProbeSummary summary={null} />)
    const card = screen.getByTestId('direct-probe-summary')
    expect(within(card).getByText('直探不可用：MC 直探（SLP）尚未接入。')).toBeInTheDocument()
    expect(within(card).queryByText('—')).toBeNull()
  })
})
