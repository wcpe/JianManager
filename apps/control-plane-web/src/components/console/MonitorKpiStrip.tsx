import { useMemo } from 'react'
import type { InstanceInfo } from '@/api/instances'
import type { MetricSeriesResponse } from '@/api/metrics'
import MonitorKpiStripView, { type KpiSparkPoints, type MonitorKpiStripProps } from '@/components/views/console/MonitorKpiStrip'

/** 从历史序列里取某指标的非空均值点位（世界维度为空）。 */
function pickPoints(series: { metricKey: string; world?: string; points: { avg?: number | null }[] }[] | undefined, key: string): KpiSparkPoints {
  const found = (series ?? []).find((s) => s.metricKey === key && (s.world ?? '') === '')
  if (!found) return []
  return found.points.map((p) => (p.avg != null && Number.isFinite(p.avg) ? p.avg : null))
}

type Props = Pick<MonitorKpiStripProps, 'metrics' | 'serverState'> & {
  instance?: InstanceInfo
  series?: MetricSeriesResponse['series']
}

/** 迷你曲线直接复用页头一小时序列，避免两个不同的字段集各自轮询。 */
export default function MonitorKpiStrip({ instance: inst, metrics, serverState, series }: Props) {
  const sparks = useMemo(() => ({
    cpu: pickPoints(series, 'inst_cpu_pct'),
    memory: pickPoints(series, 'inst_heap_used'),
    threads: pickPoints(series, 'inst_threads'),
  }), [series])

  return (
    <MonitorKpiStripView
      status={inst?.status}
      metrics={metrics}
      serverState={serverState}
      probeAvailable={metrics?.probeAvailable}
      serverPort={inst?.serverPort}
      queryPort={inst?.queryPort}
      probePort={inst?.probePort}
      startedAt={inst?.startedAt ?? undefined}
      sparks={sparks}
    />
  )
}
