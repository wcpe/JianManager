import { useState, type ReactNode } from 'react'
import type { InstanceMetricsData } from '@/lib/instances/instance-metrics'
import { toast } from 'sonner'
import { useMetricSeries, useInstanceMetrics } from '@/api/metrics'
import { useInstance } from '@/api/instances'
import { useUpdateProbe } from '@/api/probe'
import { useSetInstanceProbeVersion } from '@/api/artifactVersions'
import type { MetricRange } from '@jianmanager/ui'
import { AttributionCard } from '@/components/metrics/AttributionCard'
import { CapacityForecastCard } from '@/components/metrics/CapacityForecastCard'
import MetricsSegmentView, { type ResourceLimitData } from '@/components/views/instances/MetricsSegment'

/** 监控页签传入共享实时数据，独立挂载时才自行取数。 */
interface MetricsSegmentProps {
  instanceUuid: string
  instanceId: number
  metrics?: InstanceMetricsData
  observedRegionSlot?: ReactNode
  /** 内嵌于监控工作区分区时去掉外层占位与主标题。 */
  embedded?: boolean
}

export default function MetricsSegment({ instanceUuid, instanceId, metrics, observedRegionSlot, embedded = false }: MetricsSegmentProps) {
  const [range, setRange] = useState<MetricRange>('24h')
  const { data, isLoading } = useMetricSeries({ scope: 'instance', targetId: instanceUuid, range })
  const { data: inst } = useInstance(instanceId)
  const running = inst?.status === 'RUNNING'
  const { data: standaloneMetrics } = useInstanceMetrics(instanceId, !embedded && running && !metrics)
  const directMetrics = running ? metrics ?? (embedded ? undefined : standaloneMetrics) : undefined

  // ServerProbe 安装/更新已统一归设置页；监控页只保留曲线、实时指标和归因信息。
  const update = useUpdateProbe(instanceId)
  const setVersion = useSetInstanceProbeVersion(instanceId)

  // 资源限额卡只在 docker 实例且设了至少一项上限时渲染。
  const cpuLimit = inst?.cpuLimit ?? 0
  const memLimit = inst?.memLimitMb ?? 0
  const diskLimit = inst?.diskLimitMb ?? 0
  const hasAnyLimit = cpuLimit > 0 || memLimit > 0 || diskLimit > 0
  const memUsedMb =
    running && directMetrics && directMetrics.memoryMb > 0 ? directMetrics.memoryMb : null
  const resourceLimit: ResourceLimitData | null =
    inst?.processType === 'docker' && hasAnyLimit
      ? { cpuLimit, memLimitMb: memLimit, diskLimitMb: diskLimit, memUsedMb }
      : null

  return (
    <MetricsSegmentView
      instanceId={instanceId}
      embedded={embedded}
      range={range}
      onRangeChange={setRange}
      series={data?.series ?? []}
      loading={isLoading}
      metrics={directMetrics}
      observedRegionSlot={observedRegionSlot}
      // ServerProbe 安装/更新已统一收敛到实例设置页，这里只保留监控内容。
      probeCard={null}
      onProbeUpdate={(restart) => update.mutateAsync(restart)}
      onProbeVersionChange={(versionId) => setVersion.mutateAsync(versionId).then(() => undefined)}
      resourceLimit={resourceLimit}
      attributionSlot={<AttributionCard instanceUuid={instanceUuid} range={range} />}
      forecastSlot={<CapacityForecastCard scope="instance" targetId={instanceUuid} range={range} />}
      notify={(kind, message) => {
        if (kind === 'success') toast.success(message)
        else toast.error(message)
      }}
    />
  )
}
