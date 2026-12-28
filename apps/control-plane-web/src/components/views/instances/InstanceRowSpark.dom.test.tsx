import { act, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderWithI18n } from '@/test/i18n'
import { InstanceHealthHoverLayer, type HealthMetrics } from './InstanceRowSpark'
import { healthHoverBridgeRef } from './health-hover-bridge'

const charts = vi.hoisted(() => ({ load: vi.fn() }))
vi.mock('@jianmanager/ui/charts/TimeSeriesChart', () => {
  charts.load()
  return {
    TimeSeriesChart: ({ valueFormatter }: { valueFormatter: (v: number) => string }) => (
      <div data-testid="series">{valueFormatter(3.25)}</div>
    ),
  }
})

describe('实例健康度浮层', () => {
  afterEach(() => vi.useRealTimers())

  it('路过和无数据时不加载图表，停留后四个指标共用同一模块', async () => {
    vi.useFakeTimers()
    const { container, unmount } = renderWithI18n(<InstanceHealthHoverLayer />)
    const metrics: HealthMetrics = {
      tps: 20, cpuPct: 1, memUsedBytes: 128, players: 3, playersMax: 20,
      series: { tps: [], cpuPct: [], memBytes: [], players: [] },
    }
    const hover = healthHoverBridgeRef.current
    await act(async () => {
      hover(container, metrics, true)
      await vi.advanceTimersByTimeAsync(80)
      hover(null)
      await vi.advanceTimersByTimeAsync(120)
    })
    expect(screen.queryByRole('tooltip')).toBeNull()
    await act(async () => {
      hover(container, undefined, false)
      await vi.advanceTimersByTimeAsync(120)
    })
    expect(screen.getByRole('tooltip')).toBeVisible()
    expect(charts.load).not.toHaveBeenCalled()
    await act(async () => {
      hover(container, metrics, true)
      await vi.advanceTimersByTimeAsync(120)
    })
    vi.useRealTimers()
    const series = await screen.findAllByTestId('series')
    expect(series).toHaveLength(4)
    expect(series.map((chart) => chart.textContent)).toEqual(expect.arrayContaining(['3.3', '3', '3%']))
    expect(charts.load).toHaveBeenCalledTimes(1)
    unmount()
    expect(healthHoverBridgeRef.current).not.toBe(hover)
    expect(screen.queryByRole('tooltip')).toBeNull()
  })

  it('卸载取消未到期的悬停任务，旧页面清理不会覆盖新页面的回调', () => {
    vi.useFakeTimers()
    const first = renderWithI18n(<InstanceHealthHoverLayer />)
    const initial = vi.getTimerCount()
    healthHoverBridgeRef.current(first.container)
    expect(vi.getTimerCount()).toBe(initial + 1)
    const second = renderWithI18n(<InstanceHealthHoverLayer />)
    const current = healthHoverBridgeRef.current
    first.unmount()
    expect(healthHoverBridgeRef.current).toBe(current)
    expect(vi.getTimerCount()).toBe(initial)
    second.unmount()
  })
})
