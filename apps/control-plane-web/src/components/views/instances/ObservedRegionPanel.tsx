import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { TimeSeriesChart, type ChartSeries } from '@jianmanager/ui/charts/TimeSeriesChart'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Panel } from '@jianmanager/ui/components/panel'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import type { ObservedRegionMetric, ObservedRegionSnapshot, ObservedRegionStats, ObservedRegionWorldMetric } from '@/lib/instances/instance-metrics'

/** 探针只对观测窗口内的活跃区域采样。核心身份未知时不显示区域入口。 */
interface ObservedRegionPanelProps {
  instanceId: number
  data?: ObservedRegionSnapshot
  /** 数据源切换后仍能辨别此前已经确认的 Folia 实例。 */
  knownFolia?: boolean
  isError?: boolean
}

const COUNTS = [
  ['playerCount', 'metrics.foliaRegion.players'],
  ['entityCount', 'metrics.foliaRegion.entities'],
  ['chunkCount', 'metrics.foliaRegion.chunks'],
  ['sampleCount', 'metrics.foliaRegion.samples'],
] as const
const METRICS = {
  TPS: ['tpsAvg', 'tpsP95', 'tpsP99'],
  MSPT: ['msptAvg', 'msptP95', 'msptP99'],
} as const
const MAX_POINTS = 60

function reading(value: number | null | undefined, missing: string, digits = 0) {
  return value != null && Number.isFinite(value) ? value.toFixed(digits) : missing
}

function observedTime(value?: number | null) {
  if (value == null || value <= 0 || !Number.isFinite(new Date(value).getTime())) return null
  return new Date(value).toISOString()
}

function regionKey(region: ObservedRegionMetric) {
  return JSON.stringify([region.worldName, region.foliaRegionId, region.regionSequence])
}

function Readings({ row, metric }: { row: ObservedRegionStats; metric: keyof typeof METRICS }) {
  const { t } = useTranslation()
  return <>{METRICS[metric].map((key) => reading(row[key], t('chart.missingData'), 1)).join(' / ')}</>
}

/** 使用服务端给出的世界汇总；截断后不能在浏览器用剩余行重算。 */
interface RegionTableProps {
  rows: ObservedRegionMetric[] | ObservedRegionWorldMetric[]
  onInspect?: (key: string) => void
}

function RegionTable({ rows, onInspect }: RegionTableProps) {
  const { t } = useTranslation()
  const title = onInspect ? t('metrics.foliaRegion.regions') : t('metrics.foliaRegion.worlds')
  const order = `${t('metrics.foliaRegion.average')} / P95 / P99`
  const labels = [
    t('metrics.foliaRegion.world'), onInspect ? t('metrics.foliaRegion.sequence') : t('metrics.foliaRegion.active'),
    `TPS · ${order}`, `MSPT (ms) · ${order}`, ...COUNTS.map(([, label]) => t(label)),
  ]
  if (onInspect) labels.push(t('metrics.foliaRegion.details'))
  return (
    <div className="@container min-w-0 space-y-1">
      <h4 className="text-xs font-semibold">{title}</h4>
      <Table aria-label={title} stickyHeader containerClassName="max-h-96 overflow-auto" className="block text-xs tabular-nums @4xl:table">
        <TableHeader className="hidden @4xl:table-header-group">
          <TableRow>{labels.map((label) => <TableHead key={label} scope="col" className="whitespace-normal">{label}</TableHead>)}</TableRow>
        </TableHeader>
        <TableBody className="block @4xl:table-row-group">
          {rows.map((row) => {
            const key = 'observed' in row ? regionKey(row) : row.worldName
            const cells = [
              <span key="world" className="break-all font-medium">{row.worldName}</span>,
              'observed' in row
                ? <span key="sequence" className="break-all font-mono">#{row.regionSequence}</span>
                : reading(row.activeRegions, t('chart.missingData')),
              <Readings key="tps" row={row} metric="TPS" />,
              <Readings key="mspt" row={row} metric="MSPT" />,
              ...COUNTS.map(([field]) => reading(row[field], t('chart.missingData'))),
            ]
            if (onInspect && 'observed' in row) {
              cells.push(
                <Button key="open" size="sm" variant="outline" className="min-h-11 @4xl:min-h-0"
                  aria-label={t('metrics.foliaRegion.open', { world: row.worldName, sequence: row.regionSequence })}
                  onClick={() => onInspect(key)}>{t('metrics.foliaRegion.details')}</Button>,
              )
            }
            return (
              <TableRow key={key} data-testid={onInspect ? 'observed-region-row' : 'observed-region-world'}
                className="grid grid-cols-2 border-b @4xl:table-row">
                {cells.map((value, i) => (
                  <TableCell key={labels[i]} className="min-w-0 whitespace-normal break-words @4xl:max-w-48">
                    {(!onInspect || i < cells.length - 1) && <span className="block text-muted-foreground @4xl:hidden">{labels[i]}</span>}
                    {value}
                  </TableCell>
                ))}
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </div>
  )
}

type Sample = Pick<ObservedRegionStats, (typeof METRICS)[keyof typeof METRICS][number]> & { ts: string }

/** 只保留当前详情的实测读数，不按轮询时刻补点，也不保存响应中的其它字段。 */
function RegionTrend({ region }: { region: ObservedRegionMetric }) {
  const { t } = useTranslation()
  const [samples, setSamples] = useState<Sample[]>([])
  const [hovered, setHovered] = useState<string | null>(null)
  const ts = observedTime(region.lastSeenMs)
  const latest = samples.at(-1)?.ts
  if (ts && latest !== ts) {
    const { tpsAvg, tpsP95, tpsP99, msptAvg, msptP95, msptP99 } = region
    const point = { ts, tpsAvg, tpsP95, tpsP99, msptAvg, msptP95, msptP99 }
    // 时间回拨时不能把上一段采样拼到当前运行期。
    setSamples(latest && ts < latest ? [point] : [...samples.slice(1 - MAX_POINTS), point])
  }
  if (samples.length < 2) return <p className="text-xs text-muted-foreground">{t('metrics.foliaRegion.waiting')}</p>
  const labels = [t('metrics.foliaRegion.average'), 'P95', 'P99']
  return (
    <div className="grid min-w-0 gap-4 sm:grid-cols-2">
      {(['TPS', 'MSPT'] as const).map((metric) => {
        const title = t('metrics.foliaRegion.trend', { metric })
        const series: ChartSeries[] = METRICS[metric].map((key, index) => ({
          key, name: labels[index]!,
          points: samples.map((s) => ({ ts: s.ts, value: Number.isFinite(s[key]) ? s[key] : null })),
        }))
        const hoveredSample = samples.find((sample) => sample.ts === hovered)
        return (
          <div key={metric} className="min-w-0 space-y-1 text-xs">
            <h4 className="font-semibold">{title}</h4>
            <TimeSeriesChart
              series={series}
              height={160}
              ariaLabel={title}
              onHoverTs={setHovered}
              valueFormatter={(v) => `${v.toFixed(1)}${metric === 'MSPT' ? ' ms' : ''}`}
              emptyHint={t('chart.missingData')}
              tooltipExtra={(at) => {
                // 悬浮载荷会过滤空值，须按原始采样时刻补回缺测项名称。
                const sample = samples.find((point) => point.ts === at)
                const missing = labels.filter((_, i) => !Number.isFinite(sample?.[METRICS[metric][i]!]))
                return missing.length ? `${missing.join(' / ')}: ${t('chart.missingData')}` : null
              }}
            />
            {/* 整拍缺测时图表没有悬浮框，仍可从下方读取同一时刻的两组读数。 */}
            <p className="min-h-5 text-muted-foreground tabular-nums">
              {hoveredSample && METRICS[metric].map((field, i) => `${labels[i]}: ${reading(hoveredSample[field], t('chart.missingData'), 1)}`).join(' · ')}
            </p>
          </div>
        )
      })}
    </div>
  )
}

/** 区域消失、合并或拆分后不沿用旧行和旧图表。 */
function RegionRows({ rows }: { rows: ObservedRegionMetric[] }) {
  const { t, i18n } = useTranslation()
  const [selected, setSelected] = useState<string | null>(null)
  const row = selected ? rows.find((item) => regionKey(item) === selected) : undefined
  if (selected && !row) setSelected(null)
  const seen = observedTime(row?.lastSeenMs)
  return (
    <>
      <RegionTable rows={rows} onInspect={setSelected} />
      {row && (
        <Dialog open onOpenChange={(open) => { if (!open) setSelected(null) }}>
          <DialogContent className={`${scrollableDialogContentClass} sm:max-w-3xl`}>
            <DialogHeader>
              <DialogTitle className="pr-6">{t('metrics.foliaRegion.regions')}</DialogTitle>
              <DialogDescription>{t('metrics.foliaRegion.session')}</DialogDescription>
            </DialogHeader>
            <ScrollableDialogBody className="space-y-3 text-sm tabular-nums">
              <dl className="grid grid-cols-2 gap-3 sm:grid-cols-4 [&_dt]:text-xs [&_dt]:text-muted-foreground [&_dd]:break-all">
                <div><dt>{t('metrics.foliaRegion.world')}</dt><dd>{row.worldName}</dd></div>
                <div><dt>{t('metrics.foliaRegion.regionId')}</dt><dd>{row.foliaRegionId}</dd></div>
                <div><dt>{t('metrics.foliaRegion.sequence')}</dt><dd>{row.regionSequence}</dd></div>
                <div><dt>{t('metrics.foliaRegion.lastSeen')}</dt><dd>{seen ? <time dateTime={seen}>{new Date(seen).toLocaleString(i18n.language)}</time> : t('chart.missingData')}</dd></div>
                {COUNTS.map(([key, label]) => (
                  <div key={key}>
                    <dt>{t(label)}</dt>
                    <dd>{reading(row[key], t('chart.missingData'))}</dd>
                  </div>
                ))}
              </dl>
              <p className="text-xs text-muted-foreground">{t('metrics.foliaRegion.average')} / P95 / P99</p>
              <div className="grid gap-1 sm:grid-cols-2">
                <p>TPS: <Readings row={row} metric="TPS" /></p>
                <p>MSPT (ms): <Readings row={row} metric="MSPT" /></p>
              </div>
              <p className="text-xs text-muted-foreground">{t('metrics.foliaRegion.quantiles')}</p>
              <RegionTrend key={selected} region={row} />
            </ScrollableDialogBody>
          </DialogContent>
        </Dialog>
      )}
    </>
  )
}

export function ObservedRegionPanel({ instanceId, data, knownFolia, isError }: ObservedRegionPanelProps) {
  const { t, i18n } = useTranslation()
  const freshness = data?.observedRegionsFreshness
  if (freshness === 'not_folia' || (!knownFolia && freshness !== 'fresh' && freshness !== 'stale')) return null
  const title = t('metrics.foliaRegion.title')
  const stale = !isError && freshness === 'stale'
  if (isError || freshness !== 'fresh' || !data?.observedRegionsAvailable || !Array.isArray(data.observedRegions)) {
    return (
      <Panel title={title} className="flex-none">
        <p role="status" data-testid={stale ? 'observed-region-stale' : 'observed-region-unavailable'} className="text-xs text-status-warning">
          {stale ? t('metrics.foliaRegion.stale') : t('metrics.foliaRegion.unavailable')}
        </p>
      </Panel>
    )
  }
  const rows = data.observedRegions.filter((row) => row.observed === true)
  const collected = observedTime(data.observedRegionsCollectedAtMs)
  return (
    <Panel title={title} data-testid="observed-region-panel" className="min-w-0 flex-none" bodyClassName="min-w-0 space-y-3 text-xs">
      <div className="flex flex-wrap justify-between gap-2 text-muted-foreground">
        <p>{t('metrics.foliaRegion.scope')}</p>
        {collected && <span>{t('metrics.foliaRegion.collected')}: <time dateTime={collected}>{new Date(collected).toLocaleString(i18n.language)}</time></span>}
      </div>
      {data.observedRegionsTruncated && <p className="text-status-warning">{t('metrics.foliaRegion.truncated')}</p>}
      {data.observedRegionWorlds?.length ? <RegionTable rows={data.observedRegionWorlds} /> : null}
      {rows.length ? <RegionRows key={instanceId} rows={rows} /> : <p data-testid="observed-region-empty">{t('metrics.foliaRegion.empty')}</p>}
      {(rows.length > 0 || !!data.observedRegionWorlds?.length) && <p className="text-muted-foreground">{t('metrics.foliaRegion.quantiles')}</p>}
    </Panel>
  )
}
