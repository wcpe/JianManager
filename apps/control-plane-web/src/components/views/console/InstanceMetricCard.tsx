import { cn } from '@jianmanager/ui'
import type { InstanceMetricStyle } from '@/lib/instances/instance-metric-prefs'

export interface SparklinePoint {
  ts: string
  value: number | null
}

/** 顶部状态栏的实例/节点历史点位（由容器统一取数后注入）。 */
export interface InstanceMetricSeriesMap {
  tps: SparklinePoint[]
  mspt: SparklinePoint[]
  online: SparklinePoint[]
  cpu: SparklinePoint[]
  memory: SparklinePoint[]
  netRx: SparklinePoint[]
  netTx: SparklinePoint[]
}

interface InstanceMetricCardProps {
  metric: string
  label: string
  value: string
  hint?: string
  points?: SparklinePoint[]
  style: InstanceMetricStyle
  color?: string
  tone?: 'warn' | 'danger' | 'success'
  testId?: string
  className?: string
}

/** 生成不依赖布局宽度的归一化折线；缺测用断点略过，不伪造零值。 */
function sparklinePoints(points: SparklinePoint[] | undefined, width: number, height: number): string {
  if (!points || points.length === 0) return ''
  const valid = points
    .map((point, index) => ({ index, value: point.value }))
    .filter((point): point is { index: number; value: number } => typeof point.value === 'number' && Number.isFinite(point.value))
  if (valid.length < 2) return ''
  const min = Math.min(...valid.map((point) => point.value))
  const max = Math.max(...valid.map((point) => point.value))
  const range = max - min || 1
  const lastIndex = Math.max(points.length - 1, 1)
  return valid
    .map((point) => {
      const x = (point.index / lastIndex) * width
      const y = height - ((point.value - min) / range) * (height - 2) - 1
      return `${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
}

function Sparkline({ points, color, className }: { points?: SparklinePoint[]; color: string; className?: string }) {
  const polyline = sparklinePoints(points, 100, 22)
  return (
    <svg aria-hidden viewBox="0 0 100 22" preserveAspectRatio="none" className={cn('mt-1 block h-5 w-full', className)}>
      {polyline ? (
        <polyline points={polyline} fill="none" stroke={color} strokeWidth="1.7" strokeLinejoin="round" strokeLinecap="round" />
      ) : (
        <line x1="0" y1="18" x2="100" y2="18" stroke="currentColor" strokeOpacity="0.15" strokeWidth="1" />
      )}
    </svg>
  )
}

const TONE_CLASS: Record<NonNullable<InstanceMetricCardProps['tone']>, string> = {
  warn: 'text-status-warning',
  danger: 'text-status-danger',
  success: 'text-status-success',
}

/**
 * 顶部实时指标卡：四种样式共享同一组数据与语义，曲线样式使用真实历史点位，
 * 不在无数据时生成假折线。标签 span 与值 b 保持同父级，兼容既有可访问性/测试查询。
 */
export function InstanceMetricCard({
  metric,
  label,
  value,
  hint,
  points,
  style,
  color = 'var(--chart-1)',
  tone,
  testId,
  className,
}: InstanceMetricCardProps) {
  const title = hint ? `${label} ${value} · ${hint}` : `${label} ${value}`
  if (style === 'capsule') {
    return (
      <span
        data-testid={testId}
        data-metric={metric}
        data-style={style}
        title={title}
        className={cn('inline-flex min-w-0 w-full items-center gap-1.5 rounded-full border bg-muted/40 px-2 py-1', className)}
      >
        <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: color }} />
        <span className="text-[11px] text-muted-foreground">{label}</span>
        <b className={cn('font-mono text-xs font-semibold tabular-nums', tone && TONE_CLASS[tone])}>{value}</b>
      </span>
    )
  }

  if (style === 'labels') {
    return (
      <span
        data-testid={testId}
        data-metric={metric}
        data-style={style}
        title={title}
        className={cn('inline-flex min-w-0 w-full items-center gap-1.5', className)}
      >
        <span className="text-[11px] text-muted-foreground">{label}</span>
        <b className={cn('font-mono text-xs font-semibold tabular-nums', tone && TONE_CLASS[tone])}>{value}</b>
      </span>
    )
  }

  if (style === 'large') {
    return (
      <span
        data-testid={testId}
        data-metric={metric}
        data-style={style}
        title={title}
        className={cn('inline-flex min-w-0 w-full flex-col items-start', className)}
      >
        <span className="text-[10px] text-muted-foreground">{label}</span>
        <b className={cn('font-mono text-base font-semibold leading-tight tabular-nums', tone && TONE_CLASS[tone])}>{value}</b>
      </span>
    )
  }

  return (
    <div
      data-testid={testId}
      data-metric={metric}
      data-style={style}
      title={title}
      className={cn('min-w-0 w-full rounded-md border bg-card/70 px-2 py-1.5', className)}
    >
      <span className="block truncate text-[10px] leading-3 text-muted-foreground">{label}</span>
      <b className={cn('mt-0.5 block truncate font-mono text-xs font-semibold leading-4 tabular-nums', tone && TONE_CLASS[tone])}>{value}</b>
      <Sparkline points={points} color={color} className="mt-0.5 h-4" />
    </div>
  )
}
