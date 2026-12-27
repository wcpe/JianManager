import type { Capability, DataSource, InstanceCapabilityProfile } from '@/lib/instances/capabilities'

/** 
 * 指标页根据实例能力和运行状态选择内容。
 * - probe 展示探针历史曲线，停机时仍可回看。
 * - lightweight 在运行中缺少探针时提供直探摘要。
 */
export type MetricsTabStyle = 'probe' | 'lightweight'

/** 
 * 运行时数据源可用性位（接入点）。
 * - `probe`：Worker 抓取 `/metrics` 成功（即既有的 `metrics.probeAvailable`，与 TPS 同源）；
 * - `direct`：MC 直探 SLP/Query，接入前恒不可用；
 * - `node`：节点侧进程采集（`ProcessPanel` 的来源）。
 * 未提供的位一律按「不可用」处理。
 */
export type DataSourceAvailability = Partial<Record<DataSource, boolean>>

/** metrics Tab 样式判定信号。 */
export interface MetricsTabSignals {
  status?: string
  /** 运行时探针是否可用（`metrics.probeAvailable`，既有信号）。 */
  probeAvailable?: boolean
  /** 
   *接入点：更细的数据源可用性位。提供时 `sourceAvailable.probe` **优先**于
   * `probeAvailable`，供后续按来源分别判定（如探针在但直探被关闭）；当前调用方不传。
   */
  sourceAvailable?: DataSourceAvailability
}

/** 画像是否声明某能力以某来源为数据来源。 */
export function capabilityUsesSource(
  profile: InstanceCapabilityProfile,
  cap: Capability,
  source: DataSource,
): boolean {
  return profile.sources?.[cap]?.includes(source) ?? false
}

/** 画像只证明可以询问探针，不能据此断言正在运行的核心一定是 Folia。 */
export function canRequestObservedRegions(profile: InstanceCapabilityProfile, status?: string): boolean {
  return status === 'RUNNING' && profile.mcSemantics && profile.capabilities.includes('metrics') &&
    capabilityUsesSource(profile, 'metrics', 'probe')
}

/** 终态不再展示上一轮进程的实时采样，启停过渡期仍可观察进程。 */
export function isInstanceProcessStopped(status?: string): boolean {
  return status === 'STOPPED' || status === 'CRASHED' || status === 'DAMAGED'
}

/** 探针连接只决定运行中的降级策略，历史曲线无需当前进程在线。 */
export function resolveMetricsTabStyle(
  profile: InstanceCapabilityProfile,
  signals: MetricsTabSignals,
): MetricsTabStyle {
  const declaredProbe = capabilityUsesSource(profile, 'metrics', 'probe')
  if (declaredProbe && profile.capabilities.includes('metrics') && isInstanceProcessStopped(signals.status)) {
    return 'probe'
  }
  const probeAvailable = signals.sourceAvailable?.probe ?? signals.probeAvailable ?? false
  return declaredProbe && probeAvailable ? 'probe' : 'lightweight'
}
