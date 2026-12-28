import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import { TimeSeriesChart, type ChartSeries } from './TimeSeriesChart'
import { MonitorChart } from './MonitorChart'

/**
 * 图表替代文本（可访问性）用例。
 *
 * 缺陷背景：两张图都只画裸 SVG，容器连 `role="img"` 都没有，读屏用户得不到任何可读的替代信息
 * （统计页 / 分发运维 / 会话指标共 10+ 处趋势图都受影响）。本文件锁死：
 * ① 绘图容器是有名字的 `role="img"`；
 * ② 名字可由序列名推导（组件库不写死文案）；
 * ③ 图例不只是色块——序列名以文字呈现（仅靠颜色传达信息对色觉障碍用户不可用）。
 *
 * 组件自测容器宽度（不用 ResponsiveContainer，见 BUG-007），故这里把 ResizeObserver 打桩成
 * 立即回报宽度，再用假定时器跨过 2000ms 的重绘防抖。
 */

beforeAll(async () => {
  await i18n.use(initReactI18next).init({
    lng: 'zh-CN',
    fallbackLng: 'zh-CN',
    resources: { 'zh-CN': { translation: { common: { noData: '暂无数据' } } } },
    interpolation: { escapeValue: false },
  })
})

beforeEach(() => {
  vi.useFakeTimers()
  vi.stubGlobal(
    'ResizeObserver',
    // 不用构造参数属性（`constructor(private readonly cb)`）：本仓库开启了
    // `erasableSyntaxOnly`，那只存在于类型层面的语法会被拒绝。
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
  { key: 'tps', name: 'TPS', points: [{ ts: '2025-01-01T00:00:00Z', value: 20 }, { ts: '2025-01-01T01:00:00Z', value: 30 }] },
  { key: 'mspt', name: 'MSPT', points: [{ ts: '2025-01-01T00:00:00Z', value: 8 }, { ts: '2025-01-01T01:00:00Z', value: 9 }] },
]

const wrap = (ui: React.ReactElement) => render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>)

describe('TimeSeriesChart 可访问性', () => {
  it('绘图容器是有名字的 role="img"，名字由序列名推导', () => {
    wrap(<TimeSeriesChart series={series} />)
    act(() => {
      vi.advanceTimersByTime(2100)
    })

    expect(screen.getByRole('img', { name: 'TPS, MSPT' })).toBeInTheDocument()
  })

  it('显式 ariaLabel 覆盖推导值', () => {
    wrap(<TimeSeriesChart series={series} ariaLabel="近 24 小时 TPS 趋势" />)
    act(() => {
      vi.advanceTimersByTime(2100)
    })

    expect(screen.getByRole('img', { name: '近 24 小时 TPS 趋势' })).toBeInTheDocument()
  })

  it('图例带文字标签，不是只靠色块区分序列', () => {
    const { container } = wrap(<TimeSeriesChart series={series} />)
    act(() => {
      vi.advanceTimersByTime(2100)
    })

    const legend = container.querySelector('.recharts-legend-wrapper')
    expect(legend).not.toBeNull()
    expect(legend?.textContent).toContain('TPS')
    expect(legend?.textContent).toContain('MSPT')
  })
})

describe('MonitorChart 可访问性', () => {
  it('键盘选择的时间窗在等长数据重绘和轮询后保持位置，时间与曲线仍会更新', () => {
    const chart = (offset: number) => (
      <I18nextProvider i18n={i18n}>
        <MonitorChart series={[{
          key: 'tps',
          name: 'TPS',
          points: Array.from({ length: 24 }, (_, i) => ({
            ts: new Date((i + offset) * 60_000).toISOString(),
            value: offset ? 24 - i : i,
          })),
        }]} />
      </I18nextProvider>
    )
    const { container, rerender } = render(chart(0))
    const right = screen.getAllByRole('slider')[1]
    if (!right) throw new Error('缺少右滑块')
    const position = () => Number(right.getAttribute('aria-valuenow'))
    const curve = () => container.querySelector('.recharts-line-curve')?.getAttribute('d')
    const end = position()
    act(() => { right.focus() })
    fireEvent.keyDown(right, { key: 'ArrowLeft' })
    const selected = position()
    const before = curve()
    expect(selected).toBeLessThan(end)
    expect(before).toBeTruthy()
    expect(right.getAttribute('aria-label')).toContain(new Date(22 * 60_000).toISOString())

    rerender(chart(0))
    expect(right).toHaveFocus()
    expect(position()).toBeCloseTo(selected)
    rerender(chart(1))
    expect(right).toHaveFocus()
    expect(position()).toBeCloseTo(selected)
    expect(right.getAttribute('aria-label')).toContain(new Date(23 * 60_000).toISOString())
    expect(curve()).toBeTruthy()
    expect(curve()).not.toBe(before)
    fireEvent.keyDown(right, { key: 'ArrowRight' })
    expect(position()).toBeCloseTo(end)
  })

  it('采样点数量变化重建拖选条后仍保留当前滑块焦点', () => {
    const chart = (count: number) => (
      <I18nextProvider i18n={i18n}>
        <MonitorChart series={[{
          key: 'tps',
          name: 'TPS',
          points: Array.from({ length: count }, (_, i) => ({
            ts: new Date(i * 60_000).toISOString(),
            value: i,
          })),
        }]} />
      </I18nextProvider>
    )
    const { rerender } = render(chart(24))
    const right = screen.getAllByRole('slider')[1]
    if (!right) throw new Error('缺少右滑块')
    act(() => right.focus())
    fireEvent.keyDown(right, { key: 'ArrowLeft' })
    rerender(chart(25))
    expect(screen.getAllByRole('slider')[1]).toHaveFocus()
  })

  it('缩短数据范围时不会把左右滑块压到同一个采样点', () => {
    const chart = (count: number) => (
      <I18nextProvider i18n={i18n}>
        <MonitorChart series={[{
          key: 'tps',
          name: 'TPS',
          points: Array.from({ length: count }, (_, i) => ({
            ts: new Date(i * 60_000).toISOString(),
            value: i,
          })),
        }]} />
      </I18nextProvider>
    )
    const { rerender } = render(chart(24))
    const left = screen.getAllByRole('slider')[0]
    if (!left) throw new Error('缺少左滑块')
    act(() => left.focus())
    for (let i = 0; i < 8; i += 1) fireEvent.keyDown(left, { key: 'ArrowRight' })
    rerender(chart(6))
    const [nextLeft, nextRight] = screen.getAllByRole('slider')
    expect(nextLeft).toBeDefined()
    expect(nextRight).toBeDefined()
    expect(Number(nextLeft?.getAttribute('aria-valuenow'))).toBeLessThan(
      Number(nextRight?.getAttribute('aria-valuenow')),
    )
  })

  it('焦点移到图表外的控件后采样变化不会抢回焦点', () => {
    const chart = (count: number) => (
      <I18nextProvider i18n={i18n}>
        <div>
          <MonitorChart series={[{
            key: 'tps',
            name: 'TPS',
            points: Array.from({ length: count }, (_, i) => ({
              ts: new Date(i * 60_000).toISOString(),
              value: i,
            })),
          }]} />
          <button type="button">其他控件</button>
        </div>
      </I18nextProvider>
    )
    const { rerender } = render(chart(24))
    const right = screen.getAllByRole('slider')[1]
    const other = screen.getByRole('button', { name: '其他控件' })
    if (!right) throw new Error('缺少右滑块')
    act(() => {
      right.focus()
      other.focus()
    })
    rerender(chart(25))
    expect(other).toHaveFocus()
  })

  it('时间范围先缩短再扩展时，拖选条的两个滑块始终有有效坐标', () => {
    const chart = (count: number) => (
      <I18nextProvider i18n={i18n}>
        <MonitorChart series={[{
          key: 'tps',
          name: 'TPS',
          points: Array.from({ length: count }, (_, i) => ({ ts: new Date(i * 60_000).toISOString(), value: i })),
        }]} />
      </I18nextProvider>
    )
    const handles = () => {
      const [left, right] = screen.getAllByRole('slider')
      if (!left || !right) throw new Error('缺少拖选条滑块')
      return { left, right }
    }
    const position = (el: HTMLElement) => Number(el.getAttribute('aria-valuenow'))
    const { rerender } = render(chart(24))
    // 最终 DOM 正常也可能曾在中间帧写入 NaN，浏览器会直接报告 SVG 错误。
    const attributes = vi.spyOn(SVGElement.prototype, 'setAttribute')
    try {
      for (const count of [6, 24]) {
        rerender(chart(count))
        const { left, right } = handles()
        expect(position(right)).toBeGreaterThan(position(left))
      }
      // 手动调整过的选区在样本恢复后仍按原来的下标显示。
      const { right } = handles()
      const end = position(right)
      fireEvent.keyDown(right, { key: 'ArrowLeft' })
      const selected = position(handles().right)
      expect(selected).toBeLessThan(end)
      rerender(chart(6))
      rerender(chart(24))
      expect(position(handles().right)).toBeCloseTo(selected)
      expect(attributes.mock.calls.filter(([, value]) => /NaN|Infinity/.test(value))).toEqual([])
    } finally {
      attributes.mockRestore()
    }
  })

  it('绘图容器是有名字的 role="img"', () => {
    wrap(
      <MonitorChart
        series={[
          { key: 'online', name: '在线', points: [{ ts: '2025-01-01T00:00:00Z', value: 1 }] },
          { key: 'lag', name: '延迟', points: [{ ts: '2025-01-01T00:00:00Z', value: 2 }] },
        ]}
      />,
    )
    act(() => {
      vi.advanceTimersByTime(2100)
    })

    expect(screen.getByRole('img', { name: '在线, 延迟' })).toBeInTheDocument()
  })

  it('显式 ariaLabel 覆盖推导值', () => {
    wrap(
      <MonitorChart
        series={[{ key: 'online', name: '在线', points: [{ ts: '2025-01-01T00:00:00Z', value: 1 }] }]}
        ariaLabel="节点在线人数"
      />,
    )
    act(() => {
      vi.advanceTimersByTime(2100)
    })

    expect(screen.getByRole('img', { name: '节点在线人数' })).toBeInTheDocument()
  })
})
