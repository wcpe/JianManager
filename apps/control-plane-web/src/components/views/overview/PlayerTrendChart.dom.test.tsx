import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createElement } from 'react'
import { PlayerTrendChart } from './PlayerTrendChart'
import { renderWithI18n } from '@/test/i18n'
import type { SeriesPoint } from '@/lib/metrics/metric-series'

/**
 * PlayerTrendChart 点击时刻回调（onClickTs）用例——与 TimeSeriesChart.test.tsx 同一测试策略。
 *
 * 锁死的行为：
 * ① 传了 onClickTs 时，AreaChart 接到 onClick 处理器，且处理器把 recharts 的
 *    state.activeLabel 判空后透传（有值 String 化、无值给 null）；
 * ② 不传 onClickTs 时，AreaChart 不接 onClick，容器也无 pointer 光标；
 * ③ 图表真实挂载（svg 渲染）——玩家趋势卡的「曲线」是这张卡的核心；
 * ④ 端到端：真实 recharts 渲染下点击图表，onClick 链路确实触发回调
 *    （jsdom 无真实布局，activeLabel 恒为 undefined → 走「点击空白处传 null」路径）。
 */

/** 最近一次 AreaChart 渲染收到的 props（由下方的 mock 捕获）。 */
const areaChartPropsSpy: { current: Record<string, unknown> | null } = { current: null }

vi.mock('recharts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('recharts')>()
  return {
    ...actual,
    AreaChart: (props: Record<string, unknown> & { children?: React.ReactNode }) => {
      areaChartPropsSpy.current = props
      // 透传给真实 AreaChart，保持渲染树完整
      return createElement(actual.AreaChart, props, props.children)
    },
  }
})

beforeEach(() => {
  areaChartPropsSpy.current = null
  vi.stubGlobal(
    'ResizeObserver',
    class MockResizeObserver {
      private readonly cb: ResizeObserverCallback
      constructor(cb: ResizeObserverCallback) {
        this.cb = cb
      }
      observe() {
        this.cb(
          [{ contentRect: { width: 600, height: 110 } }] as unknown as ResizeObserverEntry[],
          this as unknown as ResizeObserver,
        )
      }
      unobserve() {}
      disconnect() {}
    },
  )
})

afterEach(() => {
  vi.unstubAllGlobals()
})

const points: SeriesPoint[] = [
  { ts: '2025-01-01T00:00:00Z', avg: 12, min: 10, max: 15 },
  { ts: '2025-01-01T01:00:00Z', avg: 30, min: 28, max: 33 },
]

/** 渲染并等首测尺寸落 state（RO mock 同步回调，flush 一轮即可）。 */
function renderChart(ui: React.ReactElement) {
  const result = renderWithI18n(ui)
  act(() => {})
  return result
}

/** 取 recharts 的事件接收层（点击/悬停都落在它上面）。 */
function eventSurface(container: HTMLElement): HTMLElement {
  const el = container.querySelector('.recharts-wrapper')
  if (!(el instanceof HTMLElement)) throw new Error('recharts wrapper missing')
  return el
}

type ChartState = { activeLabel?: string | number }

describe('PlayerTrendChart 渲染', () => {
  it('量到尺寸后真实挂载 svg 曲线（曲线的存在是本卡核心）', () => {
    const { container } = renderChart(<PlayerTrendChart points={points} />)

    expect(container.querySelector('.recharts-wrapper')).not.toBeNull()
    expect(container.querySelector('svg.recharts-surface')).not.toBeNull()
    // 面积图本体：recharts-area 类落在 Area 的渲染分组上。
    expect(container.querySelector('.recharts-area')).not.toBeNull()
  })

  it('容器带 data-testid 与 role=img（页面级断言锚点与可访问名）', () => {
    renderChart(<PlayerTrendChart points={points} ariaLabel="玩家在线趋势" />)

    const chart = screen.getByTestId('player-trend-chart')
    expect(chart).toHaveAttribute('role', 'img')
    expect(chart).toHaveAttribute('aria-label', '玩家在线趋势')
  })
})

describe('PlayerTrendChart onClickTs 接线（捕获 AreaChart props）', () => {
  it('传了 onClickTs 时 AreaChart 收到 onClick，且 activeLabel 判空后透传', () => {
    const onClickTs = vi.fn()
    renderChart(<PlayerTrendChart points={points} onClickTs={onClickTs} />)

    const onClick = areaChartPropsSpy.current?.onClick as
      | ((state: ChartState) => void)
      | undefined
    expect(typeof onClick).toBe('function')

    // 点中数据点：activeLabel 有值 → 透传 String 化的 ts
    onClick?.({ activeLabel: '2025-01-01T01:00:00Z' })
    expect(onClickTs).toHaveBeenCalledWith('2025-01-01T01:00:00Z')

    // 点击空白处：activeLabel 为 undefined → 回调 null
    onClickTs.mockClear()
    onClick?.({ activeLabel: undefined })
    expect(onClickTs).toHaveBeenCalledWith(null)

    // activeLabel 键缺失（recharts 某些路径下 state 为空对象）同样给 null
    onClickTs.mockClear()
    onClick?.({})
    expect(onClickTs).toHaveBeenCalledWith(null)

    // 数字型 activeLabel（数值轴场景）也应 String 化
    onClickTs.mockClear()
    onClick?.({ activeLabel: 42 })
    expect(onClickTs).toHaveBeenCalledWith('42')
  })

  it('不传 onClickTs 时 AreaChart 收不到 onClick，容器无 pointer 光标', () => {
    const { container } = renderChart(<PlayerTrendChart points={points} />)

    expect(areaChartPropsSpy.current).not.toBeNull()
    expect(areaChartPropsSpy.current?.onClick).toBeUndefined()
    // 未接点击时不该向用户暗示可点
    expect(screen.getByTestId('player-trend-chart').style.cursor).not.toBe('pointer')
    // 点击也不应抛错（未接 onClick 时 recharts 内部有判空）
    fireEvent.click(eventSurface(container), { clientX: 300, clientY: 50 })
  })

  it('传了 onClickTs 时容器带 pointer 光标作为可点击暗示', () => {
    renderChart(<PlayerTrendChart points={points} onClickTs={() => {}} />)

    expect(screen.getByTestId('player-trend-chart').style.cursor).toBe('pointer')
  })
})

describe('PlayerTrendChart onClickTs 端到端（真实 recharts 渲染）', () => {
  it('点击图表时 onClick 链路确实触发回调（jsdom 下 activeLabel 解析为空 → null）', () => {
    const onClickTs = vi.fn()
    const { container } = renderChart(<PlayerTrendChart points={points} onClickTs={onClickTs} />)

    fireEvent.click(eventSurface(container), { clientX: 300, clientY: 50 })

    // jsdom 无真实布局，recharts 无法把像素坐标换算成类目轴索引，
    // 故 activeLabel 为 undefined —— 按规格应回调 null（与点击空白处同路径）。
    // 该用例证明的是「recharts 的 onClick 真的走到了我们传的处理器」。
    expect(onClickTs).toHaveBeenCalled()
    expect(onClickTs).toHaveBeenCalledWith(null)
  })
})
