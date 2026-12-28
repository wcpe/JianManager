import { startTransition, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type FocusEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Brush, CartesianGrid, Legend, Line, LineChart, ReferenceLine, XAxis, YAxis } from 'recharts'
import { formatterFor, type PlotSeries } from '../lib/monitor-metrics'
import { brushSelectionToWindow } from '../lib/brush'
import { chartAccessibleName } from '../lib/chart-a11y'
import { hoverSnapshotAt, type SampleRow } from '../lib/chart-hover'
import { crosshairPrimaryValue, nextPinnedTs } from '../lib/chart-drilldown'

const CHART_COLORS = ['var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)', 'var(--chart-4)', 'var(--chart-5)']

type SampleIndex = { index: number }

/** 容器连续变化时短暂防抖，避免侧栏动画逐帧重绘，同时不让图表停顿数秒。 */
const CHART_RESIZE_DEBOUNCE_MS = 160
// Recharts 在滑块外侧绘制时间。给两端的 HH:mm 或 MM-DD 留白，不缩窄主图。
const BRUSH_LABEL_SPACE = 52
const BRUSH_HANDLE_WIDTH = 8
// 触屏轻点会连续合成 mousemove 和 click。让点击和移动按顺序在同一帧处理，
// 否则 click 会读到上一次的采样点，首次点按也无法钉住读数。
const CHART_FRAME_EVENTS = ['mousemove', 'touchmove', 'pointermove', 'scroll', 'wheel', 'click'] as const

/** 据跨度选 X 轴时间格式：≤24h 显示时:分，更长显示月-日（与 TimeSeriesChart 一致）。 */
function makeTickFormatter(spanMs: number): (ts: string) => string {
  const dayMs = 24 * 60 * 60 * 1000
  return (ts: string) => {
    const d = new Date(ts)
    if (spanMs <= dayMs) {
      return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
    }
    return `${d.getMonth() + 1}-${d.getDate()}`
  }
}

/** 
 * 监控图：在折线基础上加 **底部 brush 拖拽轴**（拖选时间窗，recharts Brush 原生缩放主图）
 * 与 **hover 浮窗**（该时刻各序列值）。每图独立时间窗为本地视图状态，不回写父级 range。
 *
 * 设计参见 design §4.2。纯逻辑（选区→窗、x→最近点）下沉 lib/brush.ts、lib/chart-hover.ts，
 * 已 vitest 覆盖；本组件只做装配与渲染。
 */
export function MonitorChart({
  series,
  height = 200,
  valueFormatter,
  emptyHint,
  yDomain = ['auto', 'auto'],
  showBrush = true,
  yAxisWidth = 48,
  ariaLabel,
}: {
  series: PlotSeries[]
  height?: number
  valueFormatter?: (v: number) => string
  emptyHint?: string
  yDomain?: [number | 'auto' | 'dataMin' | 'dataMax', number | 'auto' | 'dataMin' | 'dataMax']
  /** 数据点过少时可关闭 brush（拖拽无意义）。 */
  showBrush?: boolean
  /** Y 轴宽度（px）。格式化后仍偏长的场景（如多指标对比的紧凑缩写）可放宽避免截断。 */
  yAxisWidth?: number
  /** 
   * 图表的替代文本（可访问名）。省略时由序列名推导——见 {@link chartAccessibleName}。
   * 调用方若有更贴切的描述（图卡标题等），传进来即可覆盖推导值。
   */
  ariaLabel?: string
}) {
  const { t } = useTranslation()

  // 按时间戳对齐合并所有序列为行集合（recharts data）。始终喂全量，由 Brush 原生缩放主图。
  const rows = useMemo<SampleRow[]>(() => {
    const byTs = new Map<string, SampleRow>()
    for (const s of series) {
      for (const p of s.points) {
        const row = byTs.get(p.ts) ?? ({ ts: p.ts } as SampleRow)
        row[s.key] = p.value
        byTs.set(p.ts, row)
      }
    }
    return [...byTs.values()].sort((a, b) => (String(a.ts) < String(b.ts) ? -1 : 1))
  }, [series])

  // Recharts 在 data 引用变化时先把拖选条重置到全段。滑块有焦点时，受控选区虽会恢复，
  // 滑块坐标却会停在末端。等长轮询复用采样下标，时间和值通过 dataKey 读取最新一帧。
  const samples = useMemo(() => Array.from({ length: rows.length }, (_, index) => ({ index })), [rows.length])
  const sampleTime = useCallback(({ index }: SampleIndex) => rows[index]?.ts, [rows])
  const lines = useMemo(() => series.map((s) => ({
    series: s,
    value: ({ index }: SampleIndex) => rows[index]?.[s.key],
  })), [series, rows])

  const timestamps = useMemo(() => rows.map((r) => String(r.ts)), [rows])
  const fullSpanMs = useMemo(() => {
    if (rows.length < 2) return 0
    // rows.length >= 2：首末两行必存在；判空仅为类型收窄
    const lastRow = rows[rows.length - 1]
    const firstRow = rows[0]
    if (lastRow === undefined || firstRow === undefined) return 0
    return new Date(String(lastRow.ts)).getTime() - new Date(String(firstRow.ts)).getTime()
  }, [rows])

  // brush 选区下标（受控）：默认全段。数据行数随轮询变化时，渲染期把下标夹到当前边界，
  // 既避免越界又不必用 effect 重置（实时前移时保留用户已选窗口的相对位置）。
  const [brushIdx, setBrushIdx] = useState<{ start: number; end: number } | null>(null)
  const lastIdx = Math.max(rows.length - 1, 0)
  const clampedStartIndex = Math.min(Math.max(brushIdx?.start ?? 0, 0), lastIdx)
  const clampedEndIndex = Math.min(Math.max(brushIdx?.end ?? lastIdx, 0), lastIdx)
  // A selected window can become empty when polling returns fewer samples than the
  // previous window. Keep a usable range instead of collapsing both travellers onto
  // the last sample, which hides the line until the next manual drag.
  const collapsedSelection = rows.length > 1 && clampedStartIndex >= clampedEndIndex
  const startIndex = collapsedSelection ? 0 : clampedStartIndex
  const endIndex = collapsedSelection ? lastIdx : clampedEndIndex

  const onBrushChange = useCallback((range: { startIndex?: number; endIndex?: number }) => {
    if (range.startIndex == null || range.endIndex == null) return
    setBrushIdx({ start: range.startIndex, end: range.endIndex })
  }, [])

  // 当前 brush 选中的时间窗（供浮窗显示范围 / 调用方扩展用），经纯函数夹取。
  const selectedWindow = useMemo(
    () => brushSelectionToWindow(timestamps, startIndex, endIndex),
    [timestamps, startIndex, endIndex],
  )
  const visibleSpanMs = useMemo(() => {
    if (!selectedWindow) return fullSpanMs
    return new Date(selectedWindow.to).getTime() - new Date(selectedWindow.from).getTime()
  }, [selectedWindow, fullSpanMs])

  // hover：记录激活时间戳，经纯函数取最近行的各序列值（在全量 rows 上 lookup）。
  const [hoverTs, setHoverTs] = useState<string | null>(null)
  // 钉住：点击锁定某采样时刻，参考线定格+面板常驻，
  // 便于离开图表去对照其他处的同一时刻；Esc/解除按钮/再点同一时刻解除。
  const [pinnedTs, setPinnedTs] = useState<string | null>(null)
  const activeTs = pinnedTs ?? hoverTs
  const snapshot = useMemo(
    () => (activeTs ? hoverSnapshotAt(rows, series, activeTs) : null),
    [activeTs, rows, series],
  )
  const crosshairPrimary = useMemo(
    () => (snapshot ? crosshairPrimaryValue(snapshot) : null),
    [snapshot],
  )

  // Esc 解除钉住：只在钉住期间挂监听，避免每个图表常驻全局 keydown。
  useEffect(() => {
    if (pinnedTs == null) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setPinnedTs(null)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [pinnedTs])

  // 容器实测宽度直喂 LineChart，规避 ResponsiveContainer 在 0 尺寸容器内 width(-1) 告警（BUG-007）。
  const [width, setWidth] = useState(0)
  const chartHostRef = useRef<HTMLDivElement | null>(null)
  const focusedBrushRef = useRef<'start' | 'end' | null>(null)
  const previousRowsLengthRef = useRef(rows.length)
  const observerRef = useRef<ResizeObserver | null>(null)
  const debounceRef = useRef<number | undefined>(undefined)
  const lastWidthRef = useRef(0)
  const hasMeasuredRef = useRef(false)
  const containerRef = useCallback((el: HTMLDivElement | null) => {
    chartHostRef.current = el
    observerRef.current?.disconnect()
    window.clearTimeout(debounceRef.current)
    if (!el) {
      observerRef.current = null
      return
    }
    const commit = (next: number) => {
      if (next <= 0 || next === lastWidthRef.current) return
      lastWidthRef.current = next
      startTransition(() => setWidth(next))
    }
    const observer = new ResizeObserver((entries) => {
      const next = Math.floor(entries[0]?.contentRect.width ?? 0)
      if (!hasMeasuredRef.current) {
        hasMeasuredRef.current = true
        commit(next)
        return
      }
      window.clearTimeout(debounceRef.current)
      debounceRef.current = window.setTimeout(() => commit(next), CHART_RESIZE_DEBOUNCE_MS)
    })
    observer.observe(el)
    observerRef.current = observer
  }, [])

  // Recharts needs a keyed Brush when the sample count changes so its scale is
  // rebuilt. Preserve the traveller that the user was editing across that
  // remount, while leaving focus alone when they moved to another control.
  useLayoutEffect(() => {
    if (previousRowsLengthRef.current !== rows.length) {
      const target = focusedBrushRef.current
      const sliders = chartHostRef.current?.querySelectorAll<HTMLElement>('[role="slider"]')
      const slider = target && sliders ? sliders[target === 'start' ? 0 : 1] : undefined
      slider?.focus({ preventScroll: true })
      previousRowsLengthRef.current = rows.length
    }
  }, [rows.length])

  const rememberBrushFocus = useCallback((event: FocusEvent<HTMLDivElement>) => {
    if ((event.target as HTMLElement).getAttribute('role') !== 'slider') return
    const sliders = chartHostRef.current?.querySelectorAll<HTMLElement>('[role="slider"]')
    focusedBrushRef.current = sliders?.[0] === event.target ? 'start' : sliders?.[1] === event.target ? 'end' : null
  }, [])

  const clearBrushFocus = useCallback((event: FocusEvent<HTMLDivElement>) => {
    const next = event.relatedTarget as HTMLElement | null
    if (!next || !event.currentTarget.contains(next) || next.getAttribute('role') !== 'slider') {
      focusedBrushRef.current = null
    }
  }, [])

  useEffect(() => () => {
    observerRef.current?.disconnect()
    window.clearTimeout(debounceRef.current)
  }, [])

  const hasData = rows.some((row) => series.some((s) => row[s.key] != null))
  if (!hasData) {
    return (
      <div
        role="img"
        aria-label={chartAccessibleName(series, ariaLabel, emptyHint)}
        className="flex items-center justify-center text-xs text-muted-foreground"
        style={{ height }}
      >
        {emptyHint ?? t('common.noData')}
      </div>
    )
  }

  const fmt = valueFormatter ?? ((v: number) => String(v))
  const tickFormatter = makeTickFormatter(visibleSpanMs)
  const fullTickFormatter = makeTickFormatter(fullSpanMs)
  const brushWidth = width - 2 * BRUSH_LABEL_SPACE
  const canBrush = showBrush && rows.length > 4 && brushWidth > 2 * BRUSH_HANDLE_WIDTH

  return (
    <div>
      {/* hover 浮窗：固定高度占位，避免悬浮时图表抖动 */}
      <div className="mb-1 flex min-h-[20px] flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px]">
        {snapshot ? (
          <>
            <span className="text-muted-foreground">{new Date(snapshot.ts).toLocaleString()}</span>
            {pinnedTs != null && (
              <span className="inline-flex items-center gap-1 rounded bg-primary/10 px-1 text-primary">
                {t('monitor.pinned')}
                <button
                  type="button"
                  className="rounded px-0.5 hover:bg-primary/20"
                  aria-label={t('monitor.unpin')}
                  onClick={() => setPinnedTs(null)}
                >
                  ✕
                </button>
              </span>
            )}
            {snapshot.entries.map((e, i) => {
              // 序列自带 format 时（多指标对比混合量纲）hover 按各自单位渲染，否则用图级 fmt。
              const perFmt = series[i]?.format
              const description = series[i]?.description
              return (
                <span key={e.key} className="inline-flex flex-wrap items-center gap-1">
                  <span
                    className="inline-block size-2 rounded-full"
                    style={{ background: series[i]?.color ?? CHART_COLORS[i % CHART_COLORS.length] }}
                  />
                  <span className="text-muted-foreground">{e.name}</span>
                  <span className="font-medium tabular-nums text-foreground">
                    {/* 缺测显式标注：null 是「没采到」不是零，禁止留白或冒充 0 */}
                    {e.value != null ? (perFmt ? formatterFor(perFmt) : fmt)(e.value) : t('monitor.missingData')}
                  </span>
                  {/* 含义内联直显而非悬停 title：hover 面板随鼠标在图表上的位置实时更新，
                      鼠标移向图标即离开图表、面板消失，title 永远不可达（与 TimeSeriesChart 同因）。 */}
                  {description && (
                    <span className="basis-full text-[10px] text-muted-foreground/60">ⓘ {description}</span>
                  )}
                </span>
              )
            })}
          </>
        ) : (
          <span className="text-muted-foreground/60">{t('monitor.hoverHint')}</span>
        )}
      </div>

      {/* role="img" + aria-label：为什么与 TimeSeriesChart 同一处理，见 charts/TimeSeriesChart.tsx 的同位置注释。 */}
      <div
        ref={containerRef}
        onFocusCapture={rememberBrushFocus}
        onBlurCapture={clearBrushFocus}
        role="img"
        aria-label={chartAccessibleName(series, ariaLabel, emptyHint)}
        style={{ height, width: '100%' }}
      >
        {width > 0 && (
          <LineChart
            className="max-w-full"
            width={width}
            height={height}
            data={samples}
            throttledEvents={CHART_FRAME_EVENTS}
            margin={{ top: 6, right: 12, bottom: canBrush ? 4 : 0, left: 4 }}
            onMouseMove={(s) => {
              const label = (s as { activeLabel?: string | number }).activeLabel
              setHoverTs(label != null ? String(label) : null)
            }}
            onMouseLeave={() => setHoverTs(null)}
            onClick={(s) => {
              // 钉住钻取：点击锁定当前激活的采样时刻；已钉时点另一时刻移动钉子，
              // 点同一时刻解除（toggle，见 lib/chart-drilldown 状态机）。
              const label = (s as { activeLabel?: string | number } | null)?.activeLabel
              if (label != null) setPinnedTs((current) => nextPinnedTs(current, String(label)))
            }}
          >
            <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
            <XAxis
              dataKey={sampleTime}
              tickFormatter={tickFormatter}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              stroke="var(--border)"
              minTickGap={32}
            />
            <YAxis
              domain={yDomain}
              tickFormatter={(v: number) => fmt(v)}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              stroke="var(--border)"
              width={yAxisWidth}
            />
            {series.length > 1 && <Legend wrapperStyle={{ fontSize: 11, maxWidth: '100%' }} iconType="plainline" iconSize={12} />}
            {lines.map(({ series: s, value }, i) => (
              <Line
                key={s.key}
                type="monotone"
                dataKey={value}
                name={s.name}
                stroke={s.color ?? CHART_COLORS[i % CHART_COLORS.length]}
                strokeWidth={1.5}
                dot={false}
                connectNulls={false}
                isAnimationActive={false}
              />
            ))}
            {snapshot != null && (
              <ReferenceLine
                x={snapshot.ts}
                stroke="var(--muted-foreground)"
                strokeDasharray="3 3"
                strokeOpacity={0.6}
              />
            )}
            {crosshairPrimary != null && (
              <ReferenceLine
                y={crosshairPrimary.value}
                stroke="var(--muted-foreground)"
                strokeDasharray="3 3"
                strokeOpacity={0.4}
              />
            )}
            {canBrush && (
              <Brush
                // 样本数变化时同步重建拖选轴的比例尺，避免用旧刻度定位新选区的端点。
                key={rows.length}
                dataKey={sampleTime}
                x={BRUSH_LABEL_SPACE}
                width={brushWidth}
                height={22}
                travellerWidth={BRUSH_HANDLE_WIDTH}
                gap={2}
                stroke="var(--primary)"
                fill="var(--muted)"
                startIndex={startIndex}
                endIndex={endIndex}
                tickFormatter={fullTickFormatter}
                onChange={onBrushChange}
              />
            )}
          </LineChart>
        )}
      </div>
    </div>
  )
}
