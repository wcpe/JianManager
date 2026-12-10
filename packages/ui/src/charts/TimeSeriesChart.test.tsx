import { act, render } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from 'i18next'
import { initReactI18next, I18nextProvider } from 'react-i18next'
import { TimeSeriesChart, type ChartSeries } from './TimeSeriesChart'

/**
 * 双纵轴（axis='right'）行为回归。
 *
 * 缺陷背景：TPS(0~20) 与 MSPT(0~100+) 共轴时小量级序列被压成近直线、波动不可见。
 * 本文件锁死：任一序列声明 axis='right' 时渲染两条纵轴且该序列挂到右轴；
 * 无 right 序列时保持单轴（存量调用方行为逐字不变）。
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
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const base: ChartSeries[] = [
  { key: 'tps', name: 'TPS', points: [{ ts: '2025-01-01T00:00:00Z', value: 19.5 }, { ts: '2025-01-01T01:00:00Z', value: 19.8 }] },
  { key: 'mspt', name: 'MSPT', points: [{ ts: '2025-01-01T00:00:00Z', value: 30 }, { ts: '2025-01-01T01:00:00Z', value: 42 }] },
]

const wrap = (ui: React.ReactElement) => render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>)

function renderChart(s: ChartSeries[]) {
  const result = wrap(<TimeSeriesChart series={s} width={600} />)
  act(() => {
    vi.advanceTimersByTime(2100)
  })
  return result
}

describe('TimeSeriesChart 双纵轴', () => {
  it('无 right 序列时保持单纵轴', () => {
    const { container } = renderChart(base)
    expect(container.querySelectorAll('.recharts-yAxis')).toHaveLength(1)
  })

  it('任一序列 axis=right 时渲染左右两条纵轴，右轴序列线挂在 right', () => {
    const withRight: ChartSeries[] = base.map((s) => (s.key === 'mspt' ? { ...s, axis: 'right' as const } : s))
    const { container } = renderChart(withRight)

    expect(container.querySelectorAll('.recharts-yAxis')).toHaveLength(2)
    // 双序列两条线都渲染（recharts 不在 DOM 标注 yAxisId，挂轴正确性由视觉验收兜底）。
    expect(container.querySelectorAll('.recharts-line-curve')).toHaveLength(2)
  })

  it('窄幅域纵轴刻度经 toFixed(1) 格式化后互不重复', () => {
    // 缺陷背景：TPS 19.5~19.8 窄幅域下 recharts 自动刻度步长 0.05，
    // 19.55/19.60 都被 toFixed(1) 舍入成 "19.6"，轴上撞名。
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
    const result = wrap(<TimeSeriesChart series={narrow} width={600} valueFormatter={(v) => v.toFixed(1)} />)
    act(() => {
      vi.advanceTimersByTime(2100)
    })
    // recharts v3 刻度文本不与轴线同组（tick-label 独立图层），左轴标签以 text-anchor=end 区别于 X 轴的 middle。
    const labels = [...result.container.querySelectorAll('.recharts-cartesian-axis-tick-value[text-anchor="end"]')].map(
      (el) => el.textContent ?? '',
    )
    // 正向控制：刻度确实存在（断言不空转），且两两不重名。
    expect(labels.length).toBeGreaterThanOrEqual(2)
    expect(new Set(labels).size).toBe(labels.length)
  })
})
