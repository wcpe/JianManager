import { useTranslation } from 'react-i18next'
import { cn } from '@jianmanager/ui'
import { activeMetricSources, metricSourceLabelKey } from '@/lib/metrics/metrics-availability'
import type { AvailabilityBits } from '@/lib/metrics/metrics-availability'

/** 
 * 数据来源标注：按 `探针 → SLP → Query` 优先级列出本拍命中来源。
 *
 * 三源皆无时不渲染（由调用方显式渲染「不可用」）。`title` 悬停展示完整清单，
 * `data-metric-sources` 供测试断言（如 `probe,slp`）。
 */
export function MetricSourceChips({
  metrics,
  className,
  compact = false,
}: {
  metrics: AvailabilityBits
  className?: string
  /** 紧凑模式：窄宽度只显示首来源与数量，完整清单保留在 title 与宽屏文本中。 */
  compact?: boolean
}) {
  const { t } = useTranslation()
  const sources = activeMetricSources(metrics)
  if (sources.length === 0) return null
  const labels = sources.map((source) => t(metricSourceLabelKey(source)))
  const fullText = labels.join(' · ')
  const compactText = sources.length > 1 ? `${labels[0]} +${sources.length - 1}` : labels[0]
  return (
    <span
      className={cn('inline-flex items-center gap-1 rounded-full border bg-muted/60 px-2 py-0.5 text-micro text-muted-foreground', className)}
      title={`${t('metrics.source.label')}: ${fullText}`}
      data-metric-sources={sources.join(',')}
    >
      <span aria-hidden className="size-1.5 rounded-full bg-status-success/70" />
      {compact ? (
        <>
          <span className="2xl:hidden">{compactText}</span>
          <span className="hidden 2xl:inline">{fullText}</span>
        </>
      ) : fullText}
    </span>
  )
}
