import { useInstance } from '@/api/instances'
import { useInstanceMetrics } from '@/api/metrics'
import { useObservedRegions } from '@/api/observedRegions'
import { useInstanceCapabilities } from '@/lib/instances/capabilities'
import { resolveMetricsTabStyle } from '@/lib/metrics/metrics-source'
import MetricsTabSegmentView from '@/components/views/instances/MetricsTabSegment'
import MetricsSegment from './MetricsSegment'
import MetricsFallbackSegment from './MetricsFallbackSegment'
import { ObservedRegionPanel } from '@/components/views/instances/ObservedRegionPanel'

/** 
 * `metrics` Tab 分流器的应用接线层。
 *
 * 分流判定留在应用侧：它要读能力画像与探针可用性（`resolveMetricsTabStyle` 也是应用侧知识）。
 * 视图只按结果渲染，两个分支在此注入。保留同路径的默认导出与同一套 props，调用点无需改动。
 */
export default function MetricsTabSegment({ instanceId }: { instanceId: number }) {
  const { data: instance } = useInstance(instanceId)
  const profile = useInstanceCapabilities(instance)
  const { data: metrics } = useInstanceMetrics(instanceId, true)
  const observedRegions = useObservedRegions(instanceId, profile.mcSemantics)
  const style = resolveMetricsTabStyle(profile, {
    // 接入点：采集降级编排落地后，此处补 `sourceAvailable` 更细可用性位。
    probeAvailable: metrics?.probeAvailable,
  })

  return (
    <MetricsTabSegmentView
      style={style}
      probeSlot={(
        <div className="space-y-3">
          <ObservedRegionPanel data={observedRegions.data} isLoading={observedRegions.isLoading} isError={observedRegions.isError} />
          <MetricsSegment instanceUuid={instance?.uuid ?? ''} instanceId={instanceId} />
        </div>
      )}
      fallbackSlot={<MetricsFallbackSegment instanceId={instanceId} />}
    />
  )
}
