import { useTranslation } from 'react-i18next'
import type { ObservedRegionsResponse } from '@/api/observedRegions'

interface ObservedRegionPanelProps {
  data?: ObservedRegionsResponse
  isLoading?: boolean
  isError?: boolean
}

const numberOrUnavailable = (value: number | null | undefined, digits = 1) =>
  value == null || !Number.isFinite(value) ? '—' : value.toFixed(digits)

export function ObservedRegionPanel({ data, isLoading = false, isError = false }: ObservedRegionPanelProps) {
  const { t } = useTranslation()
  if (isLoading) {
    return <div data-testid="observed-region-loading" className="rounded-md border p-3 text-sm text-muted-foreground">{t('metrics.foliaRegion.loading', '正在读取 Folia 区域数据…')}</div>
  }
  if (isError || !data) {
    return <div data-testid="observed-region-unavailable" className="rounded-md border p-3 text-sm text-muted-foreground">{t('metrics.foliaRegion.unavailable', 'Folia 区域数据不可用')}</div>
  }
  if (data.observedRegionsFreshness === 'not_folia') return null
  if (!data.observedRegionsAvailable) {
    return <div data-testid="observed-region-unavailable" className="rounded-md border p-3 text-sm text-muted-foreground">{t('metrics.foliaRegion.unavailableReason', '区域数据暂不可用：{{reason}}', { reason: data.reasonCode ?? 'PROBE_UNAVAILABLE' })}</div>
  }
  if (data.observedRegions.length === 0) {
    return <div data-testid="observed-region-empty" className="rounded-md border p-3 text-sm text-muted-foreground">{t('metrics.foliaRegion.empty', '当前没有已观测的 Folia 区域')}</div>
  }
  return (
    <section data-testid="observed-region-panel" className="space-y-2 rounded-md border p-3">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-sm font-medium">{t('metrics.foliaRegion.title', 'Folia 已观测区域')}</h3>
        {data.observedRegionsFreshness === 'stale' && <span className="text-xs text-status-warning">{t('metrics.foliaRegion.stale', '数据已过期')}</span>}
      </div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[760px] text-left text-xs">
          <thead className="text-muted-foreground">
            <tr>
              <th className="px-2 py-1">{t('metrics.foliaRegion.world', '世界')}</th>
              <th className="px-2 py-1">{t('metrics.foliaRegion.region', '区域')}</th>
              <th className="px-2 py-1">TPS</th>
              <th className="px-2 py-1">MSPT</th>
              <th className="px-2 py-1">{t('metrics.foliaRegion.players', '玩家')}</th>
              <th className="px-2 py-1">{t('metrics.foliaRegion.entities', '实体')}</th>
              <th className="px-2 py-1">{t('metrics.foliaRegion.chunks', '区块')}</th>
            </tr>
          </thead>
          <tbody>
            {data.observedRegions.map((region) => (
              <tr key={`${region.worldName}:${region.regionSequence}:${region.foliaRegionId}`} data-testid="observed-region-row" className="border-t">
                <td className="max-w-[180px] truncate px-2 py-1" title={region.worldName}>{region.worldName}</td>
                <td className="px-2 py-1 font-mono">#{region.regionSequence}</td>
                <td className="px-2 py-1">{numberOrUnavailable(region.tpsAvg)}</td>
                <td className="px-2 py-1">{numberOrUnavailable(region.msptAvg)}</td>
                <td className="px-2 py-1">{region.playerCount}</td>
                <td className="px-2 py-1">{region.entityCount}</td>
                <td className="px-2 py-1">{region.chunkCount}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {data.observedRegionsTruncated && <p className="text-xs text-status-warning">{t('metrics.foliaRegion.truncated', '区域数量超过展示上限，已截断')}</p>}
    </section>
  )
}
