/* eslint-disable react-refresh/only-export-components -- 与组件同文件导出 MetricRange 类型/常量，仅影响 Fast Refresh */
import { useTranslation } from 'react-i18next'
import { Button } from '../components/button'
import { cn } from '../lib/utils'

/** 时序查询区间，与后端 /metrics range 枚举一致。 */
export type MetricRange = '1h' | '6h' | '24h' | '7d' | '30d' | '90d' | '1y'
export type MetricResolution = 'auto' | 'raw' | '5m' | '1h'

export const METRIC_RANGES: MetricRange[] = ['1h', '6h', '24h', '7d', '30d', '90d', '1y']

/** 聚合粒度档位选项：auto + 三档（raw 30s / 5m / 1h）。 */
export const METRIC_RESOLUTIONS: MetricResolution[] = ['auto', 'raw', '5m', '1h']

/** 时间区间选择器：供总览/监控/实例详情的历史曲线复用。 */
export function RangePicker({
  value,
  onChange,
  className,
}: {
  value: MetricRange
  onChange: (range: MetricRange) => void
  className?: string
}) {
  const { t } = useTranslation()
  return (
    <div
      className={cn('jm-toolbar-surface flex max-w-full min-w-0 items-center gap-1 overflow-x-auto p-1', className)}
      role="tablist"
      aria-label={t('monitor.range', '时间范围')}
    >
      {METRIC_RANGES.map((r) => (
        <Button
          key={r}
          type="button"
          size="xs"
          variant={value === r ? 'default' : 'ghost'}
          role="tab"
          aria-selected={value === r}
          aria-label={r}
          onClick={() => onChange(r)}
          className={cn(
            'h-7 shrink-0 px-2.5 max-[23rem]:px-1.5',
            value === r ? 'shadow-soft' : 'text-muted-foreground hover:text-foreground',
          )}
        >
          {r}
        </Button>
      ))}
    </div>
  )
}

/** 
 * 聚合粒度选择器（三档降采样）：让用户在 auto/raw/5m/1h 间切换，
 * 与 RangePicker 配合实现「自定义聚合粒度 + 时间范围」。auto 即按区间自动选档（既有默认行为）。
 */
export function ResolutionPicker({
  value,
  onChange,
  className,
}: {
  value: MetricResolution
  onChange: (resolution: MetricResolution) => void
  className?: string
}) {
  const { t } = useTranslation()
  return (
    <div
      className={cn('jm-toolbar-surface flex max-w-full min-w-0 items-center gap-1 overflow-x-auto p-1', className)}
      role="tablist"
      aria-label={t('monitor.resolution')}
    >
      {METRIC_RESOLUTIONS.map((r) => (
        <Button
          key={r}
          type="button"
          size="xs"
          variant={value === r ? 'default' : 'ghost'}
          role="tab"
          aria-selected={value === r}
          onClick={() => onChange(r)}
          className={cn(
            'h-7 px-2.5',
            value === r ? 'shadow-soft' : 'text-muted-foreground hover:text-foreground',
          )}
        >
          {t(`monitor.res.${r}`)}
        </Button>
      ))}
    </div>
  )
}
