import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Panel } from '../components/panel'
import { RangePicker, type MetricRange, type MetricResolution } from './RangePicker'
import { MonitorChart } from './MonitorChart'
import {
  buildChartSeries,
  formatterFor,
  type MetricChartDef,
  type RawSeries,
} from '../lib/monitor-metrics'

/** 监控数据源：平台聚合（/metrics/overview）/ 单节点或单实例（/metrics/series）。 */
export type MonitorSource =
  | { kind: 'platform' }
  | { kind: 'node'; uuid: string }
  | { kind: 'instance'; uuid: string }

export type MonitorSeriesHook = (
  source: MonitorSource,
  range: MetricRange,
  resolution: MetricResolution,
) => { series: RawSeries[]; isLoading: boolean; isError?: boolean }

/** 一张图卡：独立时间筛选 + brush + hover。 */
function MonitorChartCard({
  def,
  source,
  defaultRange,
  resolution,
  worldFilter,
  height,
  useSeries,
}: {
  def: MetricChartDef
  source: MonitorSource
  defaultRange: MetricRange
  resolution: MetricResolution
  worldFilter?: string
  height: number
  useSeries: MonitorSeriesHook
}) {
  const { t } = useTranslation()
  const [range, setRange] = useState<MetricRange>(defaultRange)
  const { series: raw, isLoading, isError } = useSeries(source, range, resolution)
  const plot = buildChartSeries(def, raw, (k) => t(k), worldFilter)
  const hasSamples = plot.some((s) => s.points.some((p) => p.value != null && Number.isFinite(p.value)))

  return (
    <Panel
      title={t(def.titleKey)}
      hoverable
      wrapActions
      className="@container"
      actions={<RangePicker value={range} onChange={setRange} className="@max-[21rem]:[&>button]:px-1.5" />}
    >
      {isError && (
        <div role="alert" className="flex items-center justify-center text-xs text-destructive" style={!hasSamples ? { height: height + 20 } : undefined}>
          {t('common.error')}
        </div>
      )}
      {isError && !hasSamples ? null : isLoading && plot.length === 0 ? (
        <div className="flex items-center justify-center text-xs text-muted-foreground" style={{ height: height + 20 }}>
          {t('common.loading')}
        </div>
      ) : (
        <MonitorChart
          series={plot}
          height={height}
          valueFormatter={formatterFor(def.format)}
          yDomain={def.yDomain ?? ['auto', 'auto']}
          emptyHint={t('common.noData')}
          ariaLabel={t(def.titleKey)}
        />
      )}
    </Panel>
  )
}

/** 
 * 监控骨架（design §4.2）：平台/节点/实例共用。按 defs 渲染指标图网格，
 * 每图独立时间筛选 + 底部 brush 拖拽轴 + hover 浮窗。实时由各图查询的轮询（refetchInterval）承担，
 * 历史/实时并存——同一查询既回历史样本又随轮询前移末端。
 *
 * source：数据源描述（平台聚合 / 单节点 / 单实例），各图据此取数。
 */
export function MonitorSkeleton({
  defs,
  source,
  defaultRange = '24h',
  resolution = 'auto',
  worldFilter,
  chartHeight = 190,
  useSeries,
}: {
  defs: MetricChartDef[]
  source: MonitorSource
  defaultRange?: MetricRange
  /** 页级聚合粒度：透传给每图查询；auto=按区间自动选档（既有默认）。 */
  resolution?: MetricResolution
  /** 下钻聚焦的世界名：分世界图只画该世界，非空才生效。 */
  worldFilter?: string
  chartHeight?: number
  useSeries: MonitorSeriesHook
}) {
  return (
    <div className="grid grid-cols-1 gap-3 lg:grid-cols-2 xl:grid-cols-3">
      {defs.map((def) => (
        <MonitorChartCard
          // 页级范围变化通过 key 广播到全部图卡；单卡仍可在当前范围上临时细看。
          key={`${def.id}:${defaultRange}`}
          def={def}
          source={source}
          defaultRange={defaultRange}
          resolution={resolution}
          worldFilter={worldFilter}
          height={chartHeight}
          useSeries={useSeries}
        />
      ))}
    </div>
  )
}
