import { useState } from 'react'
import { useInstance } from '@/api/instances'
import { useInstanceMetrics } from '@/api/metrics'
import { useServerState } from '@/api/serverState'
import { hasCapability, useInstanceCapabilities } from '@/lib/instances/capabilities'
import { canRequestObservedRegions, capabilityUsesSource, resolveMetricsTabStyle } from '@/lib/metrics/metrics-source'
import MetricsTabSegmentView from '@/components/views/instances/MetricsTabSegment'
import { ObservedRegionPanel } from '@/components/views/instances/ObservedRegionPanel'
import MetricsSegment from './MetricsSegment'
import MetricsFallbackSegment from './MetricsFallbackSegment'
import ProbeDiagnostics from './ProbeDiagnostics'

function positive(value?: number) {
  return value != null && Number.isFinite(value) && value > 0 ? value : undefined
}

/** 全量与轻量视图共用一拍指标，探针断开切换视图时仍可解释已确认的区域为何缺测。 */
export default function MetricsTabSegment({ instanceId }: { instanceId: number }) {
  const { data: detail } = useInstance(instanceId)
  const instance = detail?.id === instanceId ? detail : undefined
  const profile = useInstanceCapabilities(instance)
  const includeRegions = canRequestObservedRegions(profile, instance?.status)
  const { data: metrics, isError, isPaused } = useInstanceMetrics(instanceId, !!instance, includeRegions)
  const style = resolveMetricsTabStyle(profile, { probeAvailable: metrics?.probeAvailable })

  // 只订阅外层控制台已有的状态缓存，不为区域明细另发全量请求。老推送可能没有有效的运行时长。
  const { data: state } = useServerState(instanceId, false)
  const jvm = state?.instanceId === instanceId && state.available ? positive(state.state?.jvm?.startTimeMs) : undefined
  const pid = positive(instance?.pid)
  const started = positive(Date.parse(instance?.startedAt ?? ''))
  const uptime = positive(metrics?.uptimeSeconds)
  const [run, setRun] = useState({ instanceId, generation: 0, jvm, pid, started, uptime, folia: false })
  // 快速重启可能在两拍之间完成。标识只在进程内唯一；缺测既不算重启，也不能抹掉上次有效证据。
  const restarted = run.instanceId !== instanceId ||
    (jvm != null && run.jvm != null && jvm !== run.jvm) ||
    (pid != null && run.pid != null && pid !== run.pid) ||
    (started != null && run.started != null && started !== run.started) ||
    (uptime != null && run.uptime != null && uptime < run.uptime)
  const previous = restarted ? undefined : run
  const freshness = metrics?.observedRegionsFreshness
  const folia = includeRegions && freshness !== 'not_folia' &&
    (freshness === 'fresh' || freshness === 'stale' || previous?.folia === true)
  const next = {
    instanceId, generation: run.generation + Number(restarted), folia,
    jvm: jvm ?? previous?.jvm, pid: pid ?? previous?.pid,
    started: started ?? previous?.started, uptime: uptime ?? previous?.uptime,
  }
  if (restarted || run.folia !== folia || run.jvm !== next.jvm || run.pid !== next.pid ||
      run.started !== next.started || run.uptime !== next.uptime) setRun(next)
  const observedRegionSlot = folia && (
    <ObservedRegionPanel key={next.generation} instanceId={instanceId} knownFolia data={metrics} isError={isError || isPaused} />
  )

  // 目录自行解释停机和探针离线；不能因为实时指标缺测就撤掉诊断入口。
  const probeCapable = hasCapability(profile, 'metrics') && capabilityUsesSource(profile, 'metrics', 'probe')
  return (
    <>
      {instance && probeCapable && (
        <ProbeDiagnostics key={`${next.generation}:${instance.status}`} instanceId={instanceId} />
      )}
      <MetricsTabSegmentView
        style={style}
        probeSlot={<MetricsSegment instanceUuid={instance?.uuid ?? ''} instanceId={instanceId} metrics={metrics} observedRegionSlot={observedRegionSlot} />}
        fallbackSlot={<MetricsFallbackSegment metrics={metrics} observedRegionSlot={observedRegionSlot} />}
      />
    </>
  )
}
