import { useMemo } from 'react'
import type { InstanceInfo } from '@/api/instances'
import { useMetricSeries } from '@/api/metrics'
import { isInstanceProcessStopped } from '@/lib/metrics/metrics-source'
import MonitorKpiStripView, { type KpiSparkPoints, type MonitorKpiStripProps } from '@/components/views/console/MonitorKpiStrip'

/** 从历史序列里取某指标的非空均值点位（世界维度为空）。 */
function pickPoints(series: { metricKey: string; world?: string; points: { avg?: number | null }[] }[] | undefined, key: string): KpiSparkPoints {
  const found = (series ?? []).find((s) => s.metricKey === key && (s.world ?? '') === '')
  if (!found) return []
  return found.points.map((p) => (p.avg != null && Number.isFinite(p.avg) ? p.avg : null))
}

type Props = Pick<MonitorKpiStripProps, 'metrics' | 'serverState'> & { instance?: InstanceInfo }

/** 复用监控页的实时采样和按需快照，仅在展示实时卡片时读取迷你曲线。 */
export default function MonitorKpiStrip({ instance: inst, metrics, serverState }: Props) {
  const { data: seriesData } = useMetricSeries({
    scope: 'instance',
    targetId: inst?.uuid ?? '',
    range: '1h',
    metrics: ['inst_cpu_pct', 'inst_heap_used', 'inst_threads'],
    enabled: !!inst?.uuid && !isInstanceProcessStopped(inst.status),
  })

  const sparks = useMemo(() => ({
    cpu: pickPoints(seriesData?.series, 'inst_cpu_pct'),
    memory: pickPoints(seriesData?.series, 'inst_heap_used'),
    threads: pickPoints(seriesData?.series, 'inst_threads'),
  }), [seriesData])

  return (
    <MonitorKpiStripView
      status={inst?.status}
      metrics={metrics}
      serverState={serverState}
      serverPort={inst?.serverPort}
      queryPort={inst?.queryPort}
      probePort={inst?.probePort}
      startedAt={inst?.startedAt ?? undefined}
      sparks={sparks}
    />
  )
}
