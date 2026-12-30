import { act, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderWithI18n } from '@/test/i18n'
import { InstanceHealthCell, InstanceHealthHoverLayer, type HealthMetrics } from './InstanceRowSpark'
import { InstanceRowView } from './InstanceRowView'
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

  it('新采样的条数和末值相同时也要刷新变化的历史曲线', () => {
    const props = {
      inst: {
        id: 1, uuid: 'trend-sample', nodeId: 1, name: 'demo', type: 'minecraft_java', role: 'backend',
        processType: 'daemon', status: 'RUNNING', startCommand: 'java -jar server.jar', workDir: 'demo',
        serverPort: 25565, autoStart: false, autoRestart: false, tags: null, createdAt: '2026-01-01',
      },
      nodeName: 'node', selected: false, menu: null,
      onToggleSelect: vi.fn(), onStart: vi.fn(), onStop: vi.fn(), onKill: vi.fn(),
    }
    const row = (samples: number[]) => (
      <table><tbody>
        <InstanceRowView {...props} metrics={{
          tps: 20, cpuPct: 2, memUsedBytes: 64, players: 1, playersMax: 20, heartbeat: [],
          series: {
            tps: samples.map((value, n) => ({ value, ts: String(n) })), players: [], cpuPct: [], memBytes: [],
          },
        }} />
      </tbody></table>
    )
    const view = renderWithI18n(row([20, 20, 20]))
    const curve = () => view.container.querySelector('svg[viewBox="0 0 60 16"] path')?.getAttribute('d')
    const initial = curve()
    expect(initial).toBeTruthy()
    view.rerender(row([20, 12, 20]))
    expect(curve()).not.toEqual(initial)
  })

  it('空服仍然可以健康运行，只有真实性能异常才提示警告', () => {
    const metrics = { tps: 20, cpuPct: 2, memUsedBytes: 64, players: 0, playersMax: 20 }
    const { unmount } = renderWithI18n(<InstanceHealthCell running metrics={metrics} />)
    expect(screen.getByText('良好')).toBeVisible()
    unmount()
    renderWithI18n(<InstanceHealthCell running metrics={{ ...metrics, tps: 0 }} />)
    expect(screen.getByText('异常')).toBeVisible()
  })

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
