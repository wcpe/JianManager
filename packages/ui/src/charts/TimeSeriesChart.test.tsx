import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createElement } from 'react'
import { TimeSeriesChart, type ChartSeries } from './TimeSeriesChart'
import { renderWithI18n } from '../test/i18n'

/**
 * TimeSeriesChart 点击时刻回调（onClickTs）用例。
 *
 * 锁死的行为：
 * ① 传了 onClickTs 时，LineChart 接到 onClick 处理器，且处理器把 recharts 的
 *    state.activeLabel 判空后透传（有值 String 化、无值给 null）；
 * ② 不传 onClickTs 时，LineChart 不接 onClick，容器也无 pointer 光标
 *    —— 不加该 prop 的既有调用方行为逐字不变；
 * ③ onHoverTs / tooltipExtra 与点击接线互不干扰；
 * ④ 端到端：真实 recharts 渲染下点击图表，onClick 链路确实触发回调。
 *
 * 测试策略：用 vi.mock 包装 recharts 的 LineChart —— 捕获每次渲染收到的 props，
 * 再原样调用真实 LineChart。这样既能直接验证「组件传给 LineChart 的 onClick
 * 处理器的转换逻辑」（不依赖 jsdom 缺失的真实布局），又能跑真实渲染的端到端冒烟。
 *
 * jsdom 的固有限制：无真实布局，recharts 无法把像素坐标换算成类目轴索引，
 * 故端到端点击时 activeLabel 恒为 undefined —— 恰好覆盖规格中「点击空白处传 null」
 * 的路径；「点中数据点透传正确 ts」的转换逻辑由捕获 props 的用例直接验证。
 */

/** 最近一次 LineChart 渲染收到的 props（由下方的 mock 捕获）。 */
const lineChartPropsSpy: { current: Record<string, unknown> | null } = { current: null }

vi.mock('recharts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('recharts')>()
  return {
    ...actual,
    LineChart: (props: Record<string, unknown> & { children?: React.ReactNode }) => {
      lineChartPropsSpy.current = props
      // 透传给真实 LineChart，保持渲染树完整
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
        this.cb(
          [{ contentRect: { width: 600 } }] as unknown as ResizeObserverEntry[],
          this as unknown as ResizeObserver,
        )
      }
      unobserve() {}
      disconnect() {}
    },
  )
})

afterEach(() => {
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

/** 渲染并推进首测宽度落 state，返回渲染结果。 */
function renderChart(ui: React.ReactElement) {
  const result = renderWithI18n(ui)
  act(() => {
    vi.advanceTimersByTime(2100)
  })
  return result
}

/** 取 recharts 的事件接收层（点击/悬停都落在它上面）。 */
function eventSurface(container: HTMLElement): HTMLElement {
  const el = container.querySelector('.recharts-wrapper')
  if (!(el instanceof HTMLElement)) throw new Error('recharts wrapper missing')
  return el
}

type ChartState = { activeLabel?: string | number }

describe('TimeSeriesChart onClickTs 接线（捕获 LineChart props）', () => {
  it('传了 onClickTs 时 LineChart 收到 onClick，且 activeLabel 判空后透传', () => {
    const onClickTs = vi.fn()
    renderChart(<TimeSeriesChart series={series} onClickTs={onClickTs} />)

    const onClick = lineChartPropsSpy.current?.onClick as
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

  it('不传 onClickTs 时 LineChart 收不到 onClick', () => {
    renderChart(<TimeSeriesChart series={series} />)

    expect(lineChartPropsSpy.current).not.toBeNull()
    expect(lineChartPropsSpy.current?.onClick).toBeUndefined()
  })

  it('onHoverTs 的接线不受 onClickTs 影响（两者并存时各自到位）', () => {
    const onClickTs = vi.fn()
    const onHoverTs = vi.fn()
    renderChart(<TimeSeriesChart series={series} onClickTs={onClickTs} onHoverTs={onHoverTs} />)

    // 两者都应接线
    expect(typeof lineChartPropsSpy.current?.onClick).toBe('function')
    expect(typeof lineChartPropsSpy.current?.onMouseMove).toBe('function')
    expect(typeof lineChartPropsSpy.current?.onMouseLeave).toBe('function')

    // hover 的转换逻辑依旧：activeLabel → String / null
    const onMouseMove = lineChartPropsSpy.current?.onMouseMove as (state: ChartState) => void
    onMouseMove({ activeLabel: '2025-01-01T00:00:00Z' })
    expect(onHoverTs).toHaveBeenCalledWith('2025-01-01T00:00:00Z')

    const onMouseLeave = lineChartPropsSpy.current?.onMouseLeave as () => void
    onMouseLeave()
    expect(onHoverTs).toHaveBeenLastCalledWith(null)
  })

  it('只传 onHoverTs 时仍不接 onClick（向后兼容）', () => {
    renderChart(<TimeSeriesChart series={series} onHoverTs={() => {}} />)

    expect(typeof lineChartPropsSpy.current?.onMouseMove).toBe('function')
    expect(lineChartPropsSpy.current?.onClick).toBeUndefined()
  })
})

describe('TimeSeriesChart onClickTs 端到端（真实 recharts 渲染）', () => {
  it('点击图表时 onClick 链路确实触发回调（jsdom 下 activeLabel 解析为空 → null）', () => {
    const onClickTs = vi.fn()
    const { container } = renderChart(<TimeSeriesChart series={series} onClickTs={onClickTs} />)

    fireEvent.click(eventSurface(container), { clientX: 300, clientY: 100 })

    // jsdom 无真实布局，recharts 无法把像素坐标换算成类目轴索引，
    // 故 activeLabel 为 undefined —— 按规格应回调 null（与点击空白处同路径）。
    // 该用例证明的是「recharts 的 onClick 真的走到了我们传的处理器」。
    expect(onClickTs).toHaveBeenCalled()
    expect(onClickTs).toHaveBeenCalledWith(null)
  })

  it('不传 onClickTs 时点击不报错、容器无 pointer 光标', () => {
    const { container } = renderChart(<TimeSeriesChart series={series} />)

    // 不应抛错（未接 onClick 时 recharts 内部有判空）
    fireEvent.click(eventSurface(container), { clientX: 300, clientY: 100 })

    // 视觉暗示也不应出现：未接点击时不该向用户暗示可点。
    const imgContainer = screen.getByRole('img')
    expect(imgContainer.style.cursor).not.toBe('pointer')
  })

  it('传了 onClickTs 时容器带 pointer 光标作为可点击暗示', () => {
    renderChart(<TimeSeriesChart series={series} onClickTs={() => {}} />)

    const imgContainer = screen.getByRole('img')
    expect(imgContainer.style.cursor).toBe('pointer')
  })

  it('tooltipExtra 在点击接线存在时组件渲染不崩、折线正常绘制', () => {
    const { container } = renderChart(
      <TimeSeriesChart
        series={series}
        onClickTs={() => {}}
        tooltipExtra={() => createElement('div', null, '归属明细占位')}
      />,
    )

    // 接上 onClick 不影响组件正常渲染
    expect(container.querySelector('.recharts-wrapper')).not.toBeNull()
    expect(container.querySelector('.recharts-line')).not.toBeNull()
  })
})
