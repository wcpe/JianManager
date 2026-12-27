import { useState } from 'react'
import { useInstance } from '@/api/instances'
import { useInstanceMetrics } from '@/api/metrics'
import { useServerState } from '@/api/serverState'
import { useInstanceCapabilities } from '@/lib/instances/capabilities'
import { canRequestObservedRegions, isInstanceProcessStopped, resolveMetricsTabStyle } from '@/lib/metrics/metrics-source'
import type { MonitorSectionKey } from '@/lib/instances/instance-monitor-sections'

function positive(value?: number) {
  return value != null && Number.isFinite(value) && value > 0 ? value : undefined
}

/** 实例详情由页头独占轮询；独立工作台没有页头，自己驱动采样。 */
export function useMonitorData(instanceId: number, section: MonitorSectionKey | 'standalone') {
  const standalone = section === 'standalone'
  const { data: detail } = useInstance(instanceId)
  const instance = detail?.id === instanceId ? detail : undefined
  const profile = useInstanceCapabilities(instance)
  const includeRegions = (standalone || section === 'metrics') && canRequestObservedRegions(profile, instance?.status)
  const live = !!instance && !isInstanceProcessStopped(instance.status)
  const { data, isError, isPaused } = useInstanceMetrics(instanceId, standalone && live, includeRegions)
  const metrics = live ? data : undefined
  const { data: state } = useServerState(instanceId, !standalone && live)
  const serverState = live && state?.instanceId === instanceId ? state : undefined
  const jvm = serverState?.available ? positive(serverState.state?.jvm?.startTimeMs) : undefined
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

  return {
    instanceId, instance, metrics, serverState, folia, generation: next.generation,
    style: resolveMetricsTabStyle(profile, { status: instance?.status, probeAvailable: metrics?.probeAvailable }),
    samplingError: isError || isPaused,
  }
}
