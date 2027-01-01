import type { InstanceLabels } from './instance-types'
import { parseTags } from './instance-grouping'
import type { StatusLevel } from '@jianmanager/ui'
import { hasRuntimeDrift, type RuntimeDriftFields } from '@/lib/runtime-assets/runtime-drift'

export type InstanceLifecycleAction = 'start' | 'stop' | 'restart'
export type InstanceLifecycleKind = 'running' | 'starting' | 'stopping' | 'stopped' | 'awaiting_confirmation' | 'failed' | 'provisioning' | 'notice' | 'submitting'
export interface LifecycleInstanceLike extends RuntimeDriftFields {
  name?: string
  labels?: InstanceLabels
  tags?: string | string[] | null
  status: string
  statusReason?: string
  importState?: 'pending' | 'failed'
  lifecycle?: { pendingReason?: string; business?: string; inFlight?: boolean; workerOffline?: boolean }
}
export interface InstanceLifecyclePresentation {
  kind: InstanceLifecycleKind
  tone: StatusLevel
  detail: string
  /** 默认阶段说明需要翻译；后端原文没有此键。 */
  detailKey?: string
  labelKey: string
  labelFallback: string
  transitioning: boolean
}

/** 搭建、导入和克隆期间实例仍为 STOPPED，按控制面约定的原因前缀禁止启动。 */
export function isProvisioningInstance(inst: Pick<LifecycleInstanceLike, 'status' | 'statusReason' | 'importState'>): boolean {
  if (inst.importState) return inst.importState === 'pending'
  return inst.status === 'STOPPED' && /^(搭建中|导入中|克隆中)/.test(inst.statusReason ?? '')
}

/**
 * 控制面重建期间保持 DAMAGED，通过 statusReason 的「重建中」前缀区分。
 * 核心、二进制和代理的进度文案须与此判定同步，直到后端提供结构化状态。
 */
export function isRebuildingInstance(inst: Pick<LifecycleInstanceLike, 'status' | 'statusReason'>): boolean {
  return inst.status === 'DAMAGED' && (inst.statusReason ?? '').trimStart().startsWith('重建中')
}

export function productionInstance(instance?: Pick<LifecycleInstanceLike, 'name' | 'tags' | 'labels'>) {
  if (!instance) return false
  const labels = instance.labels
  if (labels) {
    if (labels.conflict || labels.deployment === 'production') return true
    if (labels.purpose === 'simulation') {
      return labels.deployment !== 'development' || labels.environment !== 'prod' || labels.namespace !== 'prod'
    }
    if (labels.purpose === 'production' || labels.purpose === 'conflict') return true
  }
  // 兼容旧版面板的显式环境标签。实例名不参与判定。
  return parseTags(instance.tags).some(tag => /^\s*(?:environment|env|namespace)\s*:\s*prod(?:uction)?\s*$/i.test(tag))
}

/** 状态栏、侧栏菜单和二次确认共用同一份进程状态，避免等待复核时重复启动。 */
export function instanceLifecycleControls(instance: LifecycleInstanceLike | undefined, offline = false) {
  const status = instance?.status
  const lifecycle = instance?.lifecycle
  const pending = Boolean(
    lifecycle?.pendingReason || lifecycle?.inFlight || lifecycle?.workerOffline || (lifecycle && offline)
    || (instance && AWAITING_CONFIRMATION_PREFIX.test(instance.statusReason?.trim() ?? '') && !hasObservedTerminalState(instance)),
  )
  if (productionInstance(instance)) return { pending, start: false, restart: false, stop: false, kill: false }
  const drift = !!instance && hasRuntimeDrift(instance)
  const stop = status === 'RUNNING' || status === 'STARTING'
  return {
    pending,
    start: !pending && !drift && !instance?.importState && (status === 'CRASHED' || (instance?.status === 'STOPPED' && !isProvisioningInstance(instance))),
    restart: !pending && !drift && stop,
    stop,
    // 停止中不能再发停止或重启，仍可强制终止进程。
    kill: stop || status === 'STOPPING',
  }
}

/** 只有 CP 明确标记的待确认前缀才有此语义，不能用任意“超时/失败/待确认”子串推断。 */
const AWAITING_CONFIRMATION_PREFIX = /^操作结果待确认(?:[：:,，]|\s|$)/
const OPERATION_FAILURE_PREFIX = /^操作失败，状态待心跳收敛:/
const START_FAILURE_PREFIX = /^启动失败[：:]/

/** 已收到与当前状态一致的进程观测时，忽略旧的待确认提示。 */
function hasObservedTerminalState(inst: LifecycleInstanceLike): boolean {
  return !inst.lifecycle?.workerOffline && !inst.lifecycle?.inFlight && (
    (inst.status === 'RUNNING' && inst.lifecycle?.business === 'running')
    || ((inst.status === 'STOPPED' || inst.status === 'CRASHED') && inst.lifecycle?.business === 'exited')
  )
}

export function instanceLifecyclePresentation(
  inst: LifecycleInstanceLike,
  options: { provisioning?: boolean; pendingAction?: InstanceLifecycleAction } = {},
): InstanceLifecyclePresentation {
  let detail = inst.statusReason?.trim() ?? ''
  const base = { labelKey: `instances.${inst.status.toLowerCase()}`, labelFallback: inst.status }
  if (options.pendingAction) {
    const action = options.pendingAction
    const labelFallback = action === 'start' ? '启动请求提交中' : action === 'stop' ? '停止请求提交中' : '重启请求提交中'
    return {
      kind: 'submitting', tone: 'warning', transitioning: true,
      labelKey: `instances.lifecycle.submitting_${action}`, labelFallback,
      detail: '正在提交请求，等待控制面受理', detailKey: 'instances.lifecycle.submittingDetail',
    }
  }
  if (inst.importState === 'failed') {
    return { kind: 'failed', tone: 'danger', transitioning: false, detail, labelKey: 'instances.importIncomplete', labelFallback: '导入未完成' }
  }
  if (inst.importState === 'pending') {
    return { kind: 'provisioning', tone: 'warning', transitioning: true, detail, labelKey: 'instances.importing', labelFallback: '正在导入' }
  }
  if (inst.lifecycle?.pendingReason) {
    return {
      kind: 'awaiting_confirmation', tone: 'warning', transitioning: true,
      detail: [detail, inst.lifecycle.pendingReason].filter(Boolean).join(' · '),
      labelKey: 'instances.lifecycle.awaitingConfirmation', labelFallback: '操作结果待确认',
    }
  }
  if (hasObservedTerminalState(inst) && AWAITING_CONFIRMATION_PREFIX.test(detail)) detail = ''
  if (AWAITING_CONFIRMATION_PREFIX.test(detail)) {
    return {
      kind: 'awaiting_confirmation', tone: 'warning', detail, transitioning: true,
      labelKey: 'instances.lifecycle.awaitingConfirmation', labelFallback: '操作结果待确认',
    }
  }
  // 后端已明确拒绝操作时，保留的 STARTING/STOPPING 只代表运行态仍待观测，不能盖掉操作失败。
  if (OPERATION_FAILURE_PREFIX.test(detail) || START_FAILURE_PREFIX.test(detail)) {
    const operationFailure = OPERATION_FAILURE_PREFIX.test(detail)
    return {
      ...base,
      kind: 'failed', tone: 'danger', detail, transitioning: false,
      labelKey: operationFailure ? 'instances.lifecycle.operationFailed' : 'instances.lifecycle.startFailed',
      labelFallback: operationFailure ? '操作失败（运行状态待确认）' : '启动失败',
    }
  }
  if (options.provisioning || isRebuildingInstance(inst)) {
    return {
      kind: 'provisioning', tone: 'warning', detail, transitioning: true,
      labelKey: 'instances.lifecycle.provisioning', labelFallback: '搭建/重建进行中',
    }
  }
  if (inst.status === 'STARTING' || inst.status === 'STOPPING') {
    const starting = inst.status === 'STARTING'
    return {
      ...base, kind: starting ? 'starting' : 'stopping', tone: 'warning', transitioning: true,
      detail: detail || (starting ? '正在启动，等待节点状态确认' : '正在停止，等待节点状态确认'),
      detailKey: detail ? undefined : starting ? 'instances.lifecycle.startingDetail' : 'instances.lifecycle.stoppingDetail',
    }
  }
  // CRASHED/DAMAGED 是确定故障；STOPPED 的状态原因还可能是配额、回滚、巡检等信息，不能统称启动失败。
  if (inst.status === 'CRASHED' || inst.status === 'DAMAGED') {
    return { ...base, kind: 'failed', tone: 'danger', detail, transitioning: false }
  }
  if (inst.status !== 'RUNNING' && inst.status !== 'STOPPED') {
    return {
      kind: 'notice', tone: 'neutral', transitioning: false, labelKey: 'instances.unknownStatus',
      labelFallback: '状态未知', detail: detail || inst.status,
    }
  }
  if (detail) return { ...base, kind: 'notice', tone: 'warning', detail, transitioning: false }
  if (inst.status === 'RUNNING') return { ...base, kind: 'running', tone: 'success', detail: '', transitioning: false }
  return { ...base, kind: 'stopped', tone: 'neutral', detail: '', transitioning: false }
}
