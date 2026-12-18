/**
 * 玩家在线交互趋势图：recharts 面积图（hover 读数 + 点击钻取）。
 *
 * 【为什么不再是手绘 SVG】原版是内联 `<svg><path>` 纯形状展示：无坐标轴、无 tooltip、
 * 无点击——用户问「为什么不能 hover 查看各个时间点的玩家和钻取信息」时答案只能是
 * 「因为它根本不是图表组件」。面积视觉（主色描边 + 淡填充）与读数语义全部保留，
 * 交互改由 recharts 承载：hover 出主题化 tooltip（时刻 + 在线人数），
 * 点击钉住时刻（`onClickTs`，与 `TimeSeriesChart` 同一契约）供「时刻拆解」面板钻取。
 *
 * 【为什么不直接复用 TimeSeriesChart】它是 LineChart（多序列、坐标轴、图例齐全），
 * 面积填充需要换 AreaChart 骨架——为单一场景改动共享组件会牵动监控/实例等全部在用页面，
 * 故这个小组件留在应用侧。两份实现的交互契约（activeLabel → ts 字符串）保持一致。
 *
 * 【尺寸测量】recharts 必须喂确切像素宽/高（原手绘 SVG 的 preserveAspectRatio 拉伸写法
 * 在 recharts 里不存在）。ResizeObserver 首测立即生效、后续变更直接跟手——
 * 本图不在侧栏过渡动画路径上（那是 TimeSeriesChart 防抖 2s 的动机），无需防抖。
 */
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Area, AreaChart, Tooltip, XAxis, YAxis } from 'recharts'
import type { SeriesPoint } from '@/lib/metrics/metric-series'

/**
 * 容器实测尺寸（首测立即生效，后续 ResizeObserver 跟手）。
 *
 * 【为什么用回调 entries 而不是 getBoundingClientRect】与 TimeSeriesChart 同一约定：
 * 测试环境里 jsdom 的 getBoundingClientRect 恒为 0，但 ResizeObserver 可以被替换成
 * 「observe 即回调 contentRect」的 mock——以 entries 为数据源，单测才能驱动真实渲染；
 * 真机两者等价（RO 在 observe 时会立即以当前尺寸回调一次，首测只是兜底）。
 */
function useMeasuredBox() {
  const ref = useRef<HTMLDivElement | null>(null)
  const [size, setSize] = useState<{ width: number; height: number }>({ width: 0, height: 0 })

  useEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    const measure = (rect: { width: number; height: number }) => {
      const width = Math.floor(rect.width)
      const height = Math.floor(rect.height)
      setSize((prev) => (prev.width === width && prev.height === height ? prev : { width, height }))
    }
    measure(el.getBoundingClientRect())
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect
      if (rect) measure(rect)
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  return { ref, size }
}

export interface PlayerTrendChartProps {
  /** 趋势点（`avg` 为在线人数，null 为缺测断点）。 */
  points: SeriesPoint[]
  /** 点击某个 x 时刻回调（时刻拆解用）；点空白处给 null。缺省不响应点击。 */
  onClickTs?: (ts: string | null) => void
  /** 图表可访问名。 */
  ariaLabel?: string
}

export function PlayerTrendChart({ points, onClickTs, ariaLabel }: PlayerTrendChartProps) {
  const { t } = useTranslation()
  const { ref, size } = useMeasuredBox()

  /** recharts 行数据：value 保留 null（断点不连线，与 TimeSeriesChart 同语义）。 */
  const data = useMemo(
    () => points.map((p) => ({ ts: p.ts, value: p.avg })),
    [points],
  )

  return (
    <div
      ref={ref}
      className="h-full w-full"
      role="img"
      aria-label={ariaLabel ?? t('dashboard.playerTrend', '玩家在线趋势')}
      style={{ cursor: onClickTs ? 'pointer' : undefined }}
      data-testid="player-trend-chart"
    >
      {size.width > 0 && size.height > 0 && (
        <AreaChart
          width={size.width}
          height={size.height}
          data={data}
          margin={{ top: 4, right: 2, bottom: 0, left: 2 }}
          {...(onClickTs
            ? {
                // 与 TimeSeriesChart 同一契约：activeLabel 即被点中的 x 时刻（ISO 字符串），
                // 空白处（无激活类目）给 null。
                onClick: (state: { activeLabel?: string | number }) => {
                  onClickTs(state.activeLabel != null ? String(state.activeLabel) : null)
                },
              }
            : {})}
        >
          {/* 坐标轴只参与布局计算（domain/dataKey），视觉隐藏——本图是「形状 + 交互」定位，
              精确读数由 tooltip 与右侧读数表承担，与资源趋势图的多轴多图例场景不同。 */}
          <XAxis dataKey="ts" hide />
          <YAxis domain={[0, 'dataMax']} hide />
          <Tooltip
            /* 十字线与资源趋势图一致：recharts 默认竖线（#ccc），不额外定制。 */
            content={({ active, payload, label }) => {
              if (!active || !payload || payload.length === 0) return null
              const value = payload[0]?.value
              const num = typeof value === 'number' ? value : Number(value)
              return (
                <div
                  style={{
                    background: 'var(--popover)',
                    border: '1px solid var(--border)',
                    borderRadius: 8,
                    fontSize: 12,
                    color: 'var(--popover-foreground)',
                    padding: '6px 8px',
                  }}
                >
                  <div style={{ marginBottom: 2, opacity: 0.75 }}>
                    {new Date(String(label)).toLocaleString()}
                  </div>
                  <div style={{ display: 'flex', gap: 8, justifyContent: 'space-between' }}>
                    <span>{t('dashboard.playersNow', '当前在线')}</span>
                    <span style={{ fontVariantNumeric: 'tabular-nums' }}>
                      {Number.isFinite(num)
                        ? t('dashboard.playersOnlineCount', '{{count}} 人', { count: Math.round(num) })
                        : '—'}
                    </span>
                  </div>
                  <div style={{ marginTop: 4, opacity: 0.6, fontSize: 11 }}>
                    {t('dashboard.playerTrendClickHint', '点击查看该时段拆解（取桶内最后样本）')}
                  </div>
                </div>
              )
            }}
          />
          <Area
            type="linear"
            dataKey="value"
            /* 与资源趋势图同色同源：主色描边 + 淡填充，视觉上是原手绘 SVG 的等价物。 */
            stroke="var(--primary)"
            strokeWidth={2}
            fill="var(--primary)"
            fillOpacity={0.12}
            dot={false}
            connectNulls={false}
            isAnimationActive={false}
          />
        </AreaChart>
      )}
    </div>
  )
}
