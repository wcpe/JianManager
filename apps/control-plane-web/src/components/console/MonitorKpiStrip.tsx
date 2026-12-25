import { useMemo } from 'react'
import { useInstance } from '@/api/instances'
import { useInstanceMetrics, useMetricSeries } from '@/api/metrics'
import { useServerState } from '@/api/serverState'
import MonitorKpiStripView, { type KpiSparkPoints } from '@/components/views/console/MonitorKpiStrip'

/** 从历史序列里取某指标的非空均值点位（世界维度为空）。 */
function pickPoints(series: { metricKey: string; world?: string; points: { avg?: number | null }[] }[] | undefined, key: string): KpiSparkPoints {
  const found = (series ?? []).find((s) => s.metricKey === key && (s.world ?? '') === '')
  if (!found) return []
  return found.points.map((p) => (p.avg != null && Number.isFinite(p.avg) ? p.avg : null))
}

/**
 * 监控页 KPI 顶栏的应用接线层。
 *
 * 取实例状态/端口、实时指标与探针状态快照；状态快照走 `useServerState` 的单次模式
 * （不自动轮询），与「服务端状态」分区共享同一查询缓存。迷你曲线复用页头已订阅的
 * 1h 实例序列（同一 queryKey 命中缓存），不新增请求。
 */
export default function MonitorKpiStrip({ instanceId }: { instanceId: number }) {
  const { data: inst } = useInstance(instanceId)
  const { data: metrics } = useInstanceMetrics(instanceId, true)
  const { data: serverState } = useServerState(instanceId, true, false)
  const { data: seriesData } = useMetricSeries({
    scope: 'instance',
    targetId: inst?.uuid ?? '',
    range: '1h',
    metrics: ['inst_cpu_pct', 'inst_heap_used', 'inst_threads'],
    enabled: !!inst?.uuid,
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
