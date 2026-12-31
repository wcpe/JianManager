import { Copy, FolderTree, Network, Pencil, SquareTerminal, Play, RotateCw, Square, Tag, Trash2, Wrench, X } from 'lucide-react'

import { hasRuntimeDrift } from '@/lib/runtime-assets/runtime-drift'
import type { InstanceActionAccess } from '@/lib/instances/instance-action-access'
import type { InstanceInfo } from '@/api/instances'
import { hasCapability, resolveCapabilities } from '@/lib/instances/capabilities'
import { instanceLifecycleControls, isProvisioningInstance, isRebuildingInstance } from '@/lib/instances/instance-lifecycle-status'

export interface ContextMenuAction {
  key: keyof InstanceActionAccess
  label: string
  icon?: React.ReactNode
  onSelect: () => void
  danger?: boolean
  disabled?: boolean
  disabledHint?: string
}

export interface InstanceMenuProps {
  inst: InstanceInfo
  busy?: boolean
  access?: InstanceActionAccess
  onTerminal?: () => void
  onFiles?: () => void
  onRebuild?: () => void
  onStart?: () => void
  onStop?: () => void
  onRestart?: () => void
  onKill?: () => void
  onAdoptRuntime?: () => void
  onEditConfig: () => void
  onTags: () => void
  onLimits: () => void
  onProxy: () => void
  onClone: () => void
  onDelete: () => void
}

/** 卡片、列表的更多操作与右键菜单共用状态、能力和禁用原因。 */
export function buildContextMenuActions({
  inst, t, access, busy, onTerminal, onFiles, onRebuild, onStart, onStop, onRestart, onKill, onAdoptRuntime,
  onEditConfig, onTags, onLimits, onProxy, onClone, onDelete,
}: InstanceMenuProps & {
  t: (key: string, fallback: string, opts?: Record<string, unknown>) => string
}): ContextMenuAction[] {
  const stopped = inst.status === 'STOPPED' || inst.status === 'CRASHED'
  const controls = instanceLifecycleControls(inst)
  const profile = resolveCapabilities(inst)
  const blocked = inst.importState === 'failed'
    ? t('instances.importIncomplete', '导入未完成')
    : isProvisioningInstance(inst)
      ? t('instances.provisioningBlocked', '实例任务进行中')
      : busy || controls.pending
        ? t('instances.lifecycle.requestBusy', '请等待当前操作完成')
        : undefined
  const actions: ContextMenuAction[] = []
  if (onTerminal && hasCapability(profile, 'terminal')) {
    actions.push({ key: 'terminal', label: t('grouping.openConsole', '打开控制台'), icon: <SquareTerminal />, onSelect: onTerminal })
  }
  if (onFiles && hasCapability(profile, 'files')) {
    actions.push({ key: 'files', label: t('grouping.openFiles', '浏览文件'), icon: <FolderTree />, onSelect: onFiles })
  }
  if (inst.status === 'DAMAGED' && !inst.importState && onRebuild) {
    actions.push({
      key: 'rebuild', label: t('serverConsole.rebuild', '重建'), icon: <RotateCw />, onSelect: onRebuild,
      disabled: !!blocked || isRebuildingInstance(inst), disabledHint: blocked,
    })
  }
  if (stopped && onStart && !hasRuntimeDrift(inst)) {
    actions.push({
      key: 'start', label: t('instances.start', '启动'), icon: <Play />, onSelect: onStart,
      disabled: !!blocked || !controls.start, disabledHint: blocked,
    })
  }
  if (controls.stop && onStop) {
    actions.push({
      key: 'stop', label: t('instances.stop', '停止'), icon: <Square />, onSelect: onStop,
      disabled: !!blocked, disabledHint: blocked,
    })
  }
  if (inst.status === 'RUNNING' && onRestart) {
    actions.push({
      key: 'restart', label: t('instances.restart', '重启'), icon: <RotateCw />, onSelect: onRestart,
      disabled: !!blocked || !controls.restart, disabledHint: blocked,
    })
  }
  actions.push(
    { key: 'editConfig', label: t('instances.editConfig', '编辑配置'), icon: <Pencil />, onSelect: onEditConfig },
    { key: 'tags', label: t('grouping.editTags', '编辑标签'), icon: <Tag />, onSelect: onTags },
  )
  if (inst.processType === 'docker') {
    actions.push({ key: 'limits', label: t('instances.resourceLimit', '资源限额'), icon: <Wrench />, onSelect: onLimits })
  }
  if (hasCapability(profile, 'bcTopology')) {
    actions.push({ key: 'proxy', label: t('proxy.manageBackends', '管理后端'), icon: <Network />, onSelect: onProxy })
  }
  if (onAdoptRuntime) {
    actions.push({
      key: 'adopt', label: t('serverConsole.runtimeDriftAdopt', '接管运行态'), icon: <Wrench />,
      onSelect: onAdoptRuntime, disabled: !!busy || !!inst.importState || !stopped || isProvisioningInstance(inst),
    })
  }
  if (hasCapability(profile, 'clone')) {
    actions.push({
      key: 'clone', label: t('clone.action', '复制'), icon: <Copy />, onSelect: onClone,
      disabled: !stopped || !!blocked || hasRuntimeDrift(inst),
      disabledHint: blocked ?? (stopped ? undefined : t('instances.cloneRunningHint', '请先停止实例再复制')),
    })
  }
  if (onKill && controls.kill) {
    actions.push({
      key: 'kill', label: t('instances.kill', '强制终止'), icon: <X />, onSelect: onKill,
      danger: true, disabled: !!busy,
    })
  }
  actions.push({
    key: 'delete', label: t('common.delete', '删除'), icon: <Trash2 />, onSelect: onDelete, danger: true,
    disabled: !!busy || isProvisioningInstance(inst) || (hasRuntimeDrift(inst) && !inst.workDirInPlace),
    disabledHint: hasRuntimeDrift(inst) && !inst.workDirInPlace
      ? t('serverConsole.runtimeDriftAdoptHint', '请先核对未纳管的进程')
      : busy || isProvisioningInstance(inst) ? blocked : undefined,
  })
  return actions.map((item) => {
    if (inst.importState && !(item.key === 'delete' && inst.importState === 'failed')) {
      return { ...item, disabled: true, disabledHint: t('importServer.notReady', '导入目录尚未就绪，请核对导入任务') }
    }
    if (access && !access[item.key]) return { ...item, disabled: true }
    return item
  })
}
