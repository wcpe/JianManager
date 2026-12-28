import { act, cleanup, fireEvent } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createElement } from 'react'
import { TimeSeriesChart, type ChartSeries } from './TimeSeriesChart'
import { renderWithI18n } from '../test/i18n'

/**
 * TimeSeriesChart 的交互与双纵轴回归测试。
 *
 * 覆盖点击时刻外发契约、hover 并存、真实 Recharts 点击冒烟、空态路径，以及
 * TPS/MSPT 双量纲的左右纵轴。两组断言必须共存：主干总览依赖 onClickTs，实例控制台依赖 axis。
 */
const lineChartPropsSpy: { current: Record<string, unknown> | null } = { current: null }

vi.mock('recharts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('recharts')>()
  return {
    ...actual,
    LineChart: (props: Record<string, unknown> & { children?: React.ReactNode }) => {
      lineChartPropsSpy.current = props
      return createElement(actual.LineChart, props, props.children)
    },
  }
})

beforeEach(() => {
  lineChartPropsSpy.current = null
  vi.useFakeTimers()
  vi.stubGlobal(
    'ResizeObserver',
    class MockResizeObserver {
      private readonly cb: ResizeObserverCallback
      constructor(cb: ResizeObserverCallback) {
        this.cb = cb
      }
      observe() {
        this.cb([{ contentRect: { width: 600 } }] as unknown as ResizeObserverEntry[], this as unknown as ResizeObserver)
      }
      unobserve() {}
      disconnect() {}
    },
  )
})

afterEach(() => {
  // Recharts 卸载时会调度动画帧和后备定时器，须在恢复真实时钟前处理完。
  cleanup()
  vi.runOnlyPendingTimers()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const series: ChartSeries[] = [
  {
    key: 'tps',
    name: 'TPS',
    points: [
      { ts: '2025-01-01T00:00:00Z', value: 20 },
      { ts: '2025-01-01T01:00:00Z', value: 30 },
    ],
  },
]

const base: ChartSeries[] = [
  { key: 'tps', name: 'TPS', points: [{ ts: '2025-01-01T00:00:00Z', value: 19.5 }, { ts: '2025-01-01T01:00:00Z', value: 19.8 }] },
  { key: 'mspt', name: 'MSPT', points: [{ ts: '2025-01-01T00:00:00Z', value: 30 }, { ts: '2025-01-01T01:00:00Z', value: 42 }] },
]

function renderChart(ui: React.ReactElement) {
  const result = renderWithI18n(ui)
  act(() => {
    vi.advanceTimersByTime(2100)
  })
  return result
}

function eventSurface(container: HTMLElement): HTMLElement {
  const el = container.querySelector('.recharts-wrapper')
  if (!(el instanceof HTMLElement)) throw new Error('recharts wrapper missing')
  return el
}

type ChartState = { activeLabel?: string | number }

describe('TimeSeriesChart onClickTs 接线', () => {
  it('传了 onClickTs 时，activeLabel 会转成字符串并外发，空白会外发 null', () => {
    const onClickTs = vi.fn()
    renderChart(<TimeSeriesChart series={series} onClickTs={onClickTs} />)
    const onClick = lineChartPropsSpy.current?.onClick as ((state: ChartState) => void) | undefined
    expect(typeof onClick).toBe('function')

    onClick?.({ activeLabel: '2025-01-01T01:00:00Z' })
    expect(onClickTs).toHaveBeenCalledWith('2025-01-01T01:00:00Z')
    onClickTs.mockClear()
    onClick?.({ activeLabel: undefined })
    expect(onClickTs).toHaveBeenCalledWith(null)
    onClickTs.mockClear()
    onClick?.({})
    expect(onClickTs).toHaveBeenCalledWith(null)
    onClickTs.mockClear()
    onClick?.({ activeLabel: 42 })
    expect(onClickTs).toHaveBeenCalledWith('42')
  })

  it('不传 onClickTs 时不接点击回调，保持既有调用方行为', () => {
    renderChart(<TimeSeriesChart series={series} />)
    expect(lineChartPropsSpy.current).not.toBeNull()
    expect(lineChartPropsSpy.current?.onClick).toBeUndefined()
  })

  it('onHoverTs 与 onClickTs 并存时各自接线', () => {
    const onClickTs = vi.fn()
    const onHoverTs = vi.fn()
    renderChart(<TimeSeriesChart series={series} onClickTs={onClickTs} onHoverTs={onHoverTs} />)
    expect(typeof lineChartPropsSpy.current?.onClick).toBe('function')
    expect(typeof lineChartPropsSpy.current?.onMouseMove).toBe('function')
    expect(typeof lineChartPropsSpy.current?.onMouseLeave).toBe('function')
    const onMouseMove = lineChartPropsSpy.current?.onMouseMove as (state: ChartState) => void
    onMouseMove({ activeLabel: '2025-01-01T00:00:00Z' })
    expect(onHoverTs).toHaveBeenCalledWith('2025-01-01T00:00:00Z')
    const onMouseLeave = lineChartPropsSpy.current?.onMouseLeave as () => void
    onMouseLeave()
    expect(onHoverTs).toHaveBeenLastCalledWith(null)
  })

  it('只传 onHoverTs 时仍不接 onClick', () => {
    renderChart(<TimeSeriesChart series={series} onHoverTs={() => {}} />)
    expect(typeof lineChartPropsSpy.current?.onMouseMove).toBe('function')
    expect(lineChartPropsSpy.current?.onClick).toBeUndefined()
  })

  it('真实 Recharts 点击链路会触发空白时刻回调', () => {
    const onClickTs = vi.fn()
    const { container } = renderChart(<TimeSeriesChart series={series} onClickTs={onClickTs} />)
    fireEvent.click(eventSurface(container), { clientX: 300, clientY: 100 })
    expect(onClickTs).toHaveBeenCalledWith(null)
  })

  it('点击接线不影响 tooltipExtra 与折线渲染', () => {
    const { container } = renderChart(
      <TimeSeriesChart series={series} onClickTs={() => {}} tooltipExtra={() => createElement('div', null, '归属明细占位')} />,
    )
    expect(container.querySelector('.recharts-wrapper')).not.toBeNull()
    expect(container.querySelector('.recharts-line')).not.toBeNull()
  })
})

describe('TimeSeriesChart 双纵轴', () => {
  it('无 right 序列时保持单纵轴', () => {
    const { container } = renderChart(<TimeSeriesChart series={base} width={600} />)
    expect(container.querySelectorAll('.recharts-yAxis')).toHaveLength(1)
  })

  it('任一序列 axis=right 时渲染左右两条纵轴，双序列均绘制', () => {
    const withRight: ChartSeries[] = base.map((s) => (s.key === 'mspt' ? { ...s, axis: 'right' as const } : s))
    const { container } = renderChart(<TimeSeriesChart series={withRight} width={600} />)
    expect(container.querySelectorAll('.recharts-yAxis')).toHaveLength(2)
    expect(container.querySelectorAll('.recharts-line-curve')).toHaveLength(2)
  })
  it('窄幅域纵轴刻度经 toFixed(1) 格式化后互不重复', () => {
    const narrow: ChartSeries[] = [
      {
        key: 'tps',
        name: 'TPS',
        points: [
          { ts: '2025-01-01T00:00:00Z', value: 19.5 },
          { ts: '2025-01-01T00:30:00Z', value: 19.62 },
          { ts: '2025-01-01T01:00:00Z', value: 19.8 },
        ],
      },
    ]
    const result = renderChart(<TimeSeriesChart series={narrow} width={600} valueFormatter={(v) => v.toFixed(1)} />)
    const labels = [...result.container.querySelectorAll('.recharts-cartesian-axis-tick-value[text-anchor="end"]')].map(
      (el) => el.textContent ?? '',
    )
    expect(labels.length).toBeGreaterThanOrEqual(2)
    expect(new Set(labels).size).toBe(labels.length)
  })
})
