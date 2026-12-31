import { instanceLifecycleControls, instanceLifecyclePresentation, isProvisioningInstance, type LifecycleInstanceLike } from '@/lib/instances/instance-lifecycle-status'
import { hasRuntimeDrift } from '@/lib/runtime-assets/runtime-drift'
import type { PanelRow } from './sidebar-sections'

const states = {
  running: ['running', 'success'],
  stopped: ['stopped', 'neutral'],
  starting: ['transition', 'warning'],
  stopping: ['transition', 'warning'],
  crashed: ['abnormal', 'danger'],
  damaged: ['abnormal', 'danger'],
  unknown: ['abnormal', 'neutral'],
  offline: ['abnormal', 'warning'],
  unmanaged: ['abnormal', 'warning'],
  pending: ['abnormal', 'warning'],
  failed: ['abnormal', 'danger'],
  startFailed: ['abnormal', 'danger'],
  importing: ['transition', 'warning'],
  importFailed: ['abnormal', 'danger'],
  provisioning: ['transition', 'warning'],
  rebuilding: ['transition', 'warning'],
  processing: ['transition', 'warning'],
} as const

export type SidebarState = keyof typeof states
export type StatusFilterKey = (typeof states)[SidebarState][0]

function processState(status: string): SidebarState {
  switch (status) {
    case 'RUNNING': return 'running'
    case 'STOPPED': return 'stopped'
    case 'STARTING': return 'starting'
    case 'STOPPING': return 'stopping'
    case 'CRASHED': return 'crashed'
    case 'DAMAGED': return 'damaged'
    default: return 'unknown'
  }
}

/** 侧栏空间有限，复用生命周期的优先级，把长原因留给详情。快照没有实时进程证据。 */
function stateOf(row: PanelRow, life: ReturnType<typeof instanceLifecyclePresentation>): SidebarState {
  if (row.kind === 'snapshot') return processState(row.snap.status)
  const { inst } = row
  if (row.offline || inst.lifecycle?.workerOffline) return 'offline'
  if (hasRuntimeDrift(inst)) return 'unmanaged'
  if (life.kind === 'awaiting_confirmation') return 'pending'
  if (inst.importState === 'pending') return 'importing'
  if (inst.importState === 'failed') return 'importFailed'
  if (life.kind === 'provisioning') return inst.status === 'DAMAGED' ? 'rebuilding' : 'provisioning'
  if (life.labelKey === 'instances.lifecycle.startFailed') return 'startFailed'
  if (life.labelKey === 'instances.lifecycle.operationFailed') return 'failed'
  if (inst.lifecycle?.inFlight && !life.transitioning && life.kind !== 'failed') return 'processing'
  return processState(inst.status)
}

export function sidebarInstanceStatus(row: PanelRow) {
  const inst = row.kind === 'instance' ? row.inst : row.snap
  const life = instanceLifecyclePresentation(inst, { provisioning: isProvisioningInstance(inst) })
  const state = stateOf(row, life)
  const [filter, tone] = states[state]
  return {
    state, filter, tone,
    // 只显示当前仍有效的原因。已由进程心跳确认的终态不再提示“结果待确认”。
    detail: row.kind === 'instance' && !life.detailKey && (row.inst.statusReason || row.inst.lifecycle?.pendingReason)
      ? life.detail
      : '',
    live: row.kind === 'instance' && state === 'running',
    historical: row.kind === 'snapshot',
    labelKey: 'sidebarResource.states.' + state,
    previousKey: state === 'offline' && row.kind === 'instance'
      ? 'sidebarResource.states.' + processState(row.inst.status)
      : undefined,
  }
}

// 节点离线时，侧栏的菜单和确认步骤均不允许启动或重启。
// 缺少生命周期记录的旧实例仍保留原进程状态，不能仅凭离线就显示操作待确认。
export function sidebarLifecycleControls(instance: LifecycleInstanceLike | undefined, offline: boolean) {
  const controls = instanceLifecycleControls(instance, offline)
  return offline ? { ...controls, start: false, restart: false } : controls
}
