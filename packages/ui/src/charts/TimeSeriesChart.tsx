import { startTransition, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  CartesianGrid,
  Legend,
  Line,
  LineChart,
  ReferenceLine,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { chartAccessibleName } from '../lib/chart-a11y'
import { chartTapOptions, crosshairPrimaryValue, nextPinnedTs } from '../lib/chart-drilldown'
import { nearestRowIndex, type SampleRow } from '../lib/chart-hover'

/** 一条曲线序列（消费 /metrics/series 的点；value=avg，null 为缺测断点）。 */
export interface ChartSeries {
  key: string
  name: string
  /** 线色，默认按序取 --chart-1..5。 */
  color?: string
  /** 指标含义简述：tooltip 里以信息图标+说明呈现，走 i18n 文案。 */
  description?: string
  /** 
   * 初始是否隐藏该线。
   *
   * recharts 的 `hide` 语义：线不绘制，但**仍留图例**（点一下即显示），
   * 且其数据仍参与纵轴域计算。用于「默认收起、需要时可看」的次要序列，
   * 例如与主指标不同量级的共享进程占用。
   */
  hidden?: boolean
  /** 
   * 纵轴归属：默认 left；right 时该序列独立按右侧纵轴自适应。
   * 用于两条量级/量纲不同的序列同图（如 TPS 0~20 与 MSPT 0~100+）——
   * 共轴下小量级序列会被压成近直线、波动不可见。任一序列用 right 即渲染右轴。
   */
  axis?: 'left' | 'right'
  points: { ts: string; value: number | null }[]
}

export interface ChartReferenceLine {
  value: number
  label: string
  color?: string
}

const CHART_COLORS = [
  'var(--chart-1)',
  'var(--chart-2)',
  'var(--chart-3)',
  'var(--chart-4)',
  'var(--chart-5)',
]

/** 据跨度选 X 轴时间格式：≤24h 显示时:分，更长显示月-日。 */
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
 * 为纵轴生成显式刻度：在 [min,max] 上从细到粗扫描 1/2/5 步长序列，
 * 取首个「刻度数量 2~6 且经 fmt 格式化后相邻不撞名」的步长。
 *
 * 【为什么需要】窄幅域（如 TPS 19.5~19.8）下 recharts 自动刻度步长可小到 0.05，
 * 而调用方的 fmt（如 toFixed(1)）会把 19.55/19.60 都舍入成 "19.6"——轴上出现
 * 重复刻度标签。格式化器只管单值、不知道邻居长什么样，撞名只能在选刻度位置时防。
 * 扫描方向从细到粗：步长越细刻度越密，撞名就往粗退，直到格式化结果互不相同。
 * 数据为常量（min=max）或任何步长都不满足时返回 undefined，退回 recharts 默认行为。
 */
function niceTicksForRange(min: number, max: number, fmt: (v: number) => string): number[] | undefined {
  if (!Number.isFinite(min) || !Number.isFinite(max) || max - min <= 0) return undefined
  const span = max - min
  const baseMag = Math.pow(10, Math.floor(Math.log10(span / 2)))
  for (let mag = baseMag / 100; mag <= span * 2; mag *= 10) {
    for (const mult of [1, 2, 5]) {
      const step = mag * mult
      if (step <= 0) continue
      const first = Math.ceil((min - step * 1e-9) / step) * step
      const ticks: number[] = []
      for (let v = first; v <= max + step * 1e-9; v += step) {
        // 浮点累积误差修正（0.1+0.2 类），保留 10 位足够覆盖常规量级
        ticks.push(Number(v.toFixed(10)))
      }
      if (ticks.length < 2 || ticks.length > 6) continue
      const labels = ticks.map((v) => fmt(v))
      if (new Set(labels).size === labels.length) return ticks
    }
  }
  return undefined
}

/** 序列集合的数据极值（忽略 null 缺测点；hidden 序列仍计入，与 recharts 域计算一致）。 */
function seriesExtent(list: ChartSeries[]): { min: number; max: number } | undefined {
  let min = Infinity
  let max = -Infinity
  for (const s of list) {
    for (const p of s.points) {
      if (p.value == null) continue
      if (p.value < min) min = p.value
      if (p.value > max) max = p.value
    }
  }
  return min <= max ? { min, max } : undefined
}

type DomainBound = number | 'auto' | 'dataMin' | 'dataMax'

/**
 * 解析域端点为数值：固定数值直取；dataMin/dataMax/'auto' 落到数据极值。
 * 'auto' 的实际域由 recharts 再向外加 padding，但落在数据极值范围内的刻度
 * 必在加 padding 后的可视域内，故按数据极值生成刻度恒安全。
 */
function resolveDomainBound(bound: DomainBound, dataMin: number, dataMax: number, side: 'min' | 'max'): number {
  if (typeof bound === 'number') return bound
  return side === 'min' ? dataMin : dataMax
}

/** 
 * 历史曲线：多序列折线，按时间戳对齐合并，null 渲染为断点（不连线）。
 * 各页传入已映射好的 ChartSeries；纵轴单位与数值格式由调用方经 valueFormatter 控制。
 */
export function TimeSeriesChart({
  series,
  height = 220,
  valueFormatter,
  emptyHint,
  yDomain = ['auto', 'auto'],
  referenceLines = [],
  ariaLabel,
  width: fixedWidth,
  onHoverTs,
  onClickTs,
  tooltipExtra,
}: {
  series: ChartSeries[]
  height?: number
  /** 
   * 已知确切像素宽时传入，**跳过 ResizeObserver 测宽**。
   *
   * 【为什么需要】自测宽路径有两处代价：首帧宽度为 0 不渲染图，且实测宽度要经 2000ms 防抖
   * （为侧栏过渡动画做的取舍）才落进 state。对「悬停即出现、且宽度本就知道」的浮层
   * （如实例页的健康度悬浮面板，宽度固定 520/2 列），这两点表现为「面板出来了但图空白 2 秒」。
   * 传本参数即直接用给定宽度渲染，无延迟、无空白帧。
   */
  width?: number
  /** 
   * 悬浮时刻回调：进入时给该点的时间戳，离开时给 null。
   *
   * 【为什么需要】图表上只有聚合值（如「CPU 32%」），而运维常问「那一刻是谁在吃 CPU」。
   * 调用方据此去查该时刻的归属明细，再通过 `tooltipExtra` 塞回悬浮框。
   */
  onHoverTs?: (ts: string | null) => void
  /**
   * 点击时刻回调：点击图中某个 x 轴时刻时给该点的时间戳，点击空白处给 null。
   *
   * 【为什么需要】与 `onHoverTs` 对称：悬停是「看一眼」，点击是「钉住这一刻」——
   * 调用方据此把选中时刻持久化（如联动明细面板、跳转到该时刻的日志/归属视图），
   * 而不必担心指针移走后上下文丢失。省略时不接任何点击处理器，既有行为逐字不变。
   */
  onClickTs?: (ts: string | null) => void
  /**
   * 悬浮框的附加内容（渲染在指标值下方）。参数是当前悬浮点的时间戳。
   * 省略时悬浮框与改造前完全一致。
   */
  tooltipExtra?: (ts: string) => React.ReactNode
  /** 纵轴与 tooltip 的数值格式。第二参数是序列名，便于调用方按序列还原量纲
   *  （如多序列归一化图：图上画百分比、tooltip 显示原始值）。 */
  valueFormatter?: (v: number, seriesName?: string) => string
  emptyHint?: string
  /** Y 轴范围。默认 ['auto','auto'] 自适应数据，使 TPS/MSPT 等窄幅指标不被 0 基线压成直线；占比类指标可传 [0, 100]。 */
  yDomain?: [number | 'auto' | 'dataMin' | 'dataMax', number | 'auto' | 'dataMin' | 'dataMax']
  /** 可选阈值线；仅调用方明确传入时渲染，避免影响其它图表。 */
  referenceLines?: ChartReferenceLine[]
  /** 
   * 图表的替代文本（可访问名）。省略时由序列名推导——见 {@link chartAccessibleName}。
   * 调用方若有更贴切的描述（如「近 24 小时 TPS 趋势」），传进来即可覆盖推导值。
   */
  ariaLabel?: string
}) {
  const { t } = useTranslation()
  const { data, spanMs } = useMemo(() => {
    const byTs = new Map<string, Record<string, number | null | string>>()
    for (const s of series) {
      for (const p of s.points) {
        const row = byTs.get(p.ts) ?? { ts: p.ts }
        row[s.key] = p.value
        byTs.set(p.ts, row)
      }
    }
    const rows = [...byTs.values()].sort((a, b) => (String(a.ts) < String(b.ts) ? -1 : 1))
    // rows.length > 1 时首末两行必存在；判空仅为类型收窄
    const lastRow = rows[rows.length - 1]
    const firstRow = rows[0]
    const span =
      rows.length > 1 && lastRow !== undefined && firstRow !== undefined
        ? new Date(String(lastRow.ts)).getTime() - new Date(String(firstRow.ts)).getTime()
        : 0
    return { data: rows, spanMs: span }
  }, [series])

  // 纵轴显式刻度（防撞名，见 niceTicksForRange）：左轴按 yDomain 解析端点、右轴恒 auto。
  // 钩子必须在 hasData 提前返回之前；无数据时结果为 undefined 不会被使用。
  const defaultFmt = useCallback((v: number) => String(v), [])
  const fmtFn = valueFormatter ?? defaultFmt
  const { leftTicks, rightTicks } = useMemo(() => {
    const axisTickFmt = (v: number) => fmtFn(v)
    const leftExtent = seriesExtent(series.filter((s) => (s.axis ?? 'left') === 'left'))
    const rightExtent = seriesExtent(series.filter((s) => s.axis === 'right'))
    const left = leftExtent
      ? niceTicksForRange(
          resolveDomainBound(yDomain[0], leftExtent.min, leftExtent.max, 'min'),
          resolveDomainBound(yDomain[1], leftExtent.min, leftExtent.max, 'max'),
          axisTickFmt,
        )
      : undefined
    const right = rightExtent
      ? niceTicksForRange(rightExtent.min, rightExtent.max, axisTickFmt)
      : undefined
    return { leftTicks: left, rightTicks: right }
  }, [series, yDomain, fmtFn])

  // 自测容器宽度并把实测宽度直接喂给 LineChart，不用 ResponsiveContainer：后者在隐藏/
  // 未激活分段或折叠面板（0 尺寸容器）内、以及自身首帧测量完成前都会以 width(-1)/
  // height(-1) 告警（BUG-007）。用 callback ref 建 ResizeObserver 实时测宽，宽度为 0 时
  // 不渲染图（切回分段/展开面板后自动恢复），>0 时以确切像素宽渲染，彻底无 -1 告警。
  const [width, setWidth] = useState(0)
  const observerRef = useRef<ResizeObserver | null>(null)
  const debounceRef = useRef<number | undefined>(undefined)
  const containerRef = useCallback((el: HTMLDivElement | null) => {
    observerRef.current?.disconnect()
    window.clearTimeout(debounceRef.current)
    if (!el) {
      observerRef.current = null
      return
    }
    // 同 MonitorChart：宽度逐帧变化时若立即重绘，recharts 会占满整个侧栏过渡期。
    // 防抖 + startTransition 让过渡期间不重绘、结束后的那一次也不阻塞动画帧。
    /* 
      首测立即生效，之后的变更才防抖。
      之前统一防抖 2000ms：图表挂载后要空白整整两秒才出现——用户会以为图画不出来。
      而防抖的本意只是「侧栏拖动/折叠过渡期间别逐帧重绘」，首次测量并不需要它。
    */
    let measured = false
    const observer = new ResizeObserver((entries) => {
      const next = Math.floor(entries[0]?.contentRect.width ?? 0)
      if (!measured) {
        measured = true
        setWidth(next)
        return
      }
      window.clearTimeout(debounceRef.current)
      debounceRef.current = window.setTimeout(() => {
        startTransition(() => setWidth(next))
      }, 2000)
    })
    observer.observe(el)
    observerRef.current = observer
  }, [])

  /** 外显宽度优先：调用方已知宽度时不再自测（见 `width` prop 说明）。 */
  const effectiveWidth = fixedWidth && fixedWidth > 0 ? fixedWidth : width

  // 十字轴钻取：纵线吸附最近采样时刻、横线指示主序列值；
  // 点击钉住该时刻——tooltip 定格常驻可离开图表对照他处，Esc/再点同一时刻/解除按钮解锁。
  const [pinnedTs, setPinnedTs] = useState<string | null>(null)
  const [hoverTs, setHoverTs] = useState<string | null>(null)
  // 触屏滚动时浏览器会取消指针；悬浮提示需随手势收起，下一次点按或鼠标进入再恢复。
  const [pointerCancelled, setPointerCancelled] = useState(false)
  useEffect(() => {
    if (pinnedTs == null) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setPinnedTs(null)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [pinnedTs])

  // 钉住时刻的快照行：参考线锚点与常驻面板共用；吸附语义——锁定的是最接近的真实
  // 采样行，显示值为该采样时刻精确读数而非插值（lib/chart-drilldown）。
  const pinnedRow = useMemo(() => {
    if (pinnedTs == null) return null
    const idx = nearestRowIndex(data as SampleRow[], pinnedTs)
    return idx >= 0 ? (data[idx] ?? null) : null
  }, [pinnedTs, data])

  // 十字线锚点：钉住优先于悬停（钉住后鼠标移开参考线仍定格）。
  const crosshairTs = pinnedTs ?? hoverTs
  const crosshairRow = useMemo(() => {
    if (crosshairTs == null) return null
    const idx = nearestRowIndex(data as SampleRow[], crosshairTs)
    return idx >= 0 ? (data[idx] ?? null) : null
  }, [crosshairTs, data])
  const crosshairPrimary = useMemo(() => {
    if (crosshairRow == null) return null
    const entries = series.map((s) => ({ key: s.key, name: s.name, value: (crosshairRow[s.key] as number | null) ?? null }))
    return crosshairPrimaryValue({ ts: String(crosshairRow.ts), entries })
  }, [crosshairRow, series])

  const hasData = data.some((row) => series.some((s) => row[s.key] != null))
  // 空态 return 必须在全部 hooks 之后，否则数据由无到有时会触发 hooks 顺序崩溃。
  if (!hasData) {
    return (
      <div
        className="flex items-center justify-center text-xs text-muted-foreground"
        style={{ height }}
      >
        {emptyHint ?? t('common.noData')}
      </div>
    )
  }

  const fmt = valueFormatter ?? ((v: number) => String(v))
  const tickFormatter = makeTickFormatter(spanMs)

  return (
    <div className="relative space-y-1">
      {pinnedRow != null && (
        <div
          className="absolute right-2 top-0 z-10 rounded-md border bg-popover px-2 py-1 text-xs text-popover-foreground shadow-sm"
          data-testid="chart-pinned-panel"
        >
          <div className="mb-0.5 flex items-center gap-2 opacity-75">
            <span>{new Date(String(pinnedRow.ts)).toLocaleString()}</span>
            <span className="rounded bg-primary/10 px-1 text-primary">{t('chart.pinned')}</span>
            <button
              type="button"
              className="rounded px-0.5 hover:bg-accent"
              aria-label={t('chart.unpin')}
              onClick={() => setPinnedTs(null)}
            >
              ✕
            </button>
          </div>
          <div className="flex flex-wrap gap-x-3 gap-y-0.5">
            {series.map((serie) => {
              const v = pinnedRow[serie.key]
              const num = typeof v === 'number' ? v : null
              return (
                <span key={serie.key} className="inline-flex items-center gap-1">
                  <span
                    className="inline-block size-2 rounded-full"
                    style={{ background: serie.color ?? CHART_COLORS[series.indexOf(serie) % CHART_COLORS.length] }}
                  />
                  <span className="text-muted-foreground">{serie.name}</span>
                  <span className="font-medium tabular-nums">
                    {num != null && Number.isFinite(num) ? fmt(num, serie.name) : t('chart.missingData')}
                  </span>
                </span>
              )
            })}
          </div>
        </div>
      )}
      {/* role="img" + aria-label：recharts 画出来的是裸 SVG（一堆 <path>/<text>），读屏既读不出
          趋势也读不出「这是什么图」，等于对读屏用户完全不可见。整块标成图像并给替代文本，
          是把图形内容传达给非视觉用户的标准做法（与 Sparkline 同一约定）。
          用 role="img" 还顺带屏蔽了内部坐标轴/图例的碎文本噪声——它们已在替代文本里概括。 */}
      <div
        ref={containerRef}
        role="img"
        onPointerCancel={() => setPointerCancelled(true)}
        onPointerEnter={() => setPointerCancelled(false)}
        onFocus={() => setPointerCancelled(false)}
        aria-label={chartAccessibleName(series, ariaLabel, emptyHint)}
        /* 传了 onClickTs 时用 pointer 光标暗示「可点击钉住时刻」；不改 recharts 内部的
           hover 十字线（Tooltip cursor），避免影响既有的悬停视觉反馈。 */
        style={{ height, width: '100%', cursor: onClickTs ? 'pointer' : undefined }}
      >
        {effectiveWidth > 0 && (
          <LineChart
            // 调整窗口到防抖重绘之间，上一帧的宽度不能撑开外层工作区。
            className="max-w-full"
            width={effectiveWidth}
            height={height}
            data={data}
            margin={{ top: 6, right: 12, bottom: 0, left: 4 }}
            {...(onHoverTs
              ? {
                  onMouseMove: (state: { activeLabel?: string | number }) => {
                    const ts = state.activeLabel != null ? String(state.activeLabel) : null
                    setHoverTs(ts)
                    onHoverTs(ts)
                  },
                  onMouseLeave: () => {
                    setHoverTs(null)
                    onHoverTs(null)
                  },
                }
              : {})}
            {...(onClickTs
              ? {
                  ...chartTapOptions(),
                  onClick: (state: { activeLabel?: string | number }) => {
                    const label = state.activeLabel != null ? String(state.activeLabel) : null
                    if (label != null) setPinnedTs((current) => nextPinnedTs(current, label))
                    onClickTs(label)
                  },
                }
              : {})}
          >
            <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
            <XAxis
              dataKey="ts"
              tickFormatter={tickFormatter}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              stroke="var(--border)"
              minTickGap={32}
            />
            <YAxis
              yAxisId="left"
              domain={yDomain}
              {...(leftTicks ? { ticks: leftTicks } : {})}
              tickFormatter={(v: number) => fmt(v)}
              tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
              stroke="var(--border)"
              width={48}
            />
            {series.some((s) => s.axis === 'right') && (
              <YAxis
                yAxisId="right"
                orientation="right"
                domain={['auto', 'auto']}
                {...(rightTicks ? { ticks: rightTicks } : {})}
                tickFormatter={(v: number) => fmt(v)}
                tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                stroke="var(--border)"
                width={44}
              />
            )}
            <Tooltip
              active={pointerCancelled ? false : undefined}
              /* 
                统一钻取 tooltip：不再区分「默认/定制」两条路径——所有图恒定渲染
                全精度时间点 + 各序列精确值 + 缺测显式标注 + 指标含义说明图标；
                tooltipExtra（归属明细）作为附加层叠在下方。
              */
              content={({ active, payload, label }) => {
                if (!active || !payload || payload.length === 0) return null
                return (
                  <div
                    style={{
                      background: 'var(--popover)',
                      border: '1px solid var(--border)',
                      borderRadius: 8,
                      fontSize: 12,
                      color: 'var(--popover-foreground)',
                      padding: '6px 8px',
                      maxWidth: 320,
                    }}
                  >
                    <div style={{ marginBottom: 4, opacity: 0.75 }}>
                      {new Date(String(label)).toLocaleString()}
                    </div>
                    {payload.map((entry) => {
                      const num = typeof entry.value === 'number' ? entry.value : Number(entry.value)
                      // 按 dataKey 而非 name 匹配：同名序列不串描述（payload 自带 dataKey）
                      const desc = series.find((x) => x.key === String(entry.dataKey))?.description
                      return (
                        <div key={String(entry.name)}>
                          <div style={{ display: 'flex', gap: 8, justifyContent: 'space-between', alignItems: 'center' }}>
                            <span>{String(entry.name)}</span>
                            <span style={{ fontVariantNumeric: 'tabular-nums' }}>
                              {/* null/非数值是缺测（没采到）不是零，显式标注不冒充 */}
                              {Number.isFinite(num) ? fmt(num, String(entry.name)) : t('chart.missingData')}
                            </span>
                          </div>
                          {/* 含义内联直显而非悬停 title：recharts tooltip wrapper 是 pointer-events:none
                              且跟随鼠标移动，原生 title 依赖命中测试永远不可达（真机验收实证 FAIL）。 */}
                          {desc ? (
                            <div style={{ opacity: 0.55, fontSize: 11, maxWidth: 260, marginBottom: 2 }}>
                              ⓘ {desc}
                            </div>
                          ) : null}
                        </div>
                      )
                    })}
                    {tooltipExtra ? <div style={{ marginTop: 6 }}>{tooltipExtra(String(label))}</div> : null}
                  </div>
                )
              }}
            />
            {/* 十字轴钻取参考线：纵线吸附最近采样时刻，横线指示主序列数值 */}
            {crosshairRow != null && (
              <ReferenceLine x={String(crosshairRow.ts)} stroke="var(--muted-foreground)" strokeDasharray="3 3" strokeOpacity={0.6} />
            )}
            {crosshairPrimary != null && (
              <ReferenceLine y={crosshairPrimary.value} stroke="var(--muted-foreground)" strokeDasharray="3 3" strokeOpacity={0.4} />
            )}
            {series.length > 1 && (
              <Legend wrapperStyle={{ fontSize: 11, maxWidth: '100%' }} iconType="plainline" iconSize={12} />
            )}
            {referenceLines.map((line) => (
              <ReferenceLine
                key={`${line.label}-${line.value}`}
                y={line.value}
                stroke={line.color ?? 'var(--muted-foreground)'}
                strokeDasharray="4 4"
                ifOverflow="extendDomain"
                // 图内不叠标签：多条阈值线数值接近时 insideTopRight 标签必然互相叠印成一团
                // （实测 TPS 警告18/危险16 多行叠印缺陷），而图下已有完整图例行承担语义。
              />
            ))}
            {series.map((s, i) => (
              <Line
                key={s.key}
                type="monotone"
                dataKey={s.key}
                name={s.name}
                yAxisId={s.axis ?? 'left'}
                stroke={s.color ?? CHART_COLORS[i % CHART_COLORS.length]}
                strokeWidth={1.5}
                dot={false}
                connectNulls={false}
                isAnimationActive={false}
                hide={s.hidden}
              />
            ))}
          </LineChart>
        )}
      </div>
      {referenceLines.length > 0 && (
        <div className="flex flex-wrap gap-x-3 gap-y-1 px-1 text-[10px] text-muted-foreground">
          {referenceLines.map((line) => (
            <span key={`${line.label}-${line.value}`} className="inline-flex items-center gap-1">
              <span
                className="h-px w-4 border-t border-dashed"
                style={{ borderColor: line.color ?? 'var(--muted-foreground)' }}
              />
              {line.label}
            </span>
          ))}
        </div>
      )}
    </div>
  )
}
