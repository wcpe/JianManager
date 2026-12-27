import { useMonitorData } from './useMonitorData'
import MetricsTabSegmentView from '@/components/views/instances/MetricsTabSegment'
import { ObservedRegionPanel } from '@/components/views/instances/ObservedRegionPanel'
import MetricsSegment from './MetricsSegment'
import MetricsFallbackSegment from './MetricsFallbackSegment'

/** 独立工作台的指标卡自带采样；实例详情交由监控容器提供同一份数据。 */
export default function MetricsTabSegment({ instanceId }: { instanceId: number }) {
  const data = useMonitorData(instanceId, 'standalone')
  return <MetricsTabContent data={data} />
}

export function MetricsTabContent({ data, embedded = false }: {
  data: ReturnType<typeof useMonitorData>
  embedded?: boolean
}) {
  const { instanceId, instance, style, metrics, folia, generation, samplingError } = data
  const observedRegionSlot = folia && (
    <ObservedRegionPanel key={generation} instanceId={instanceId} knownFolia data={metrics} isError={samplingError} />
  )

  return (
    <MetricsTabSegmentView
      style={style}
      probeSlot={<MetricsSegment instanceUuid={instance?.uuid ?? ''} instanceId={instanceId} metrics={metrics} observedRegionSlot={observedRegionSlot} embedded={embedded} />}
      fallbackSlot={<MetricsFallbackSegment observedRegionSlot={observedRegionSlot} embedded={embedded} />}
    />
  )
}
