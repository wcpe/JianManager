import { useTranslation } from 'react-i18next'
import { hasRuntimeDrift } from '@/lib/runtime-assets/runtime-drift'
import { instanceLifecycleControls, isProvisioningInstance, isRebuildingInstance, type InstanceLifecycleAction } from '@/lib/instances/instance-lifecycle-status'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import DangerConfirm from '@/components/views/common/DangerConfirm'

export interface InstanceOperation {
  inst: InstanceInfo
  op: InstanceLifecycleAction | 'kill' | 'delete' | 'rebuild'
}

/** 在确认时核对最新名单和进程，避免把旧确认提交给已重启、改名或刚上线的实例。 */
export function InstanceOperationConfirm({
  target: { inst, op }, current, pending, allowed, onConfirm, onCancel,
}: {
  target: InstanceOperation
  current?: InstanceInfo
  pending: boolean
  allowed: boolean
  onConfirm: () => void
  onCancel: () => void
}) {
  const { t } = useTranslation()
  const deleting = op === 'delete'
  const changed = !current || current.id !== inst.id || current.nodeId !== inst.nodeId
    || current.uuid !== inst.uuid || current.name !== inst.name
    || current.status !== inst.status || (inst.pid ?? 0) !== (current.pid ?? 0)
    || current.importState !== inst.importState || isProvisioningInstance(current) || isRebuildingInstance(current)
    || !!inst.workDirInPlace !== !!current.workDirInPlace
    || (deleting ? hasRuntimeDrift(current) && !current.workDirInPlace
      : op === 'rebuild' ? current.status !== 'DAMAGED' || !!current.importState
        : !instanceLifecycleControls(current)[op])
  const stoppingFirst = deleting && ['RUNNING', 'STARTING', 'STOPPING'].includes(inst.status)
  const description = [
    stoppingFirst ? t('danger.deleteInstanceStopFirst') : null,
    deleting && inst.importState === 'failed' ? t('importServer.deleteFailedImportDesc')
      : deleting && inst.workDirInPlace ? t('importServer.deleteInPlaceDesc') : t(`danger.${op}InstanceDesc`),
  ].filter(Boolean).join(' ')

  return (
    <DangerConfirm
      open
      title={t(`danger.${op}InstanceTitle`, { name: inst.name })}
      description={changed || !allowed ? t('instanceBatch.changed') : description}
      confirmLabel={deleting ? t('common.delete') : op === 'rebuild' ? t('serverConsole.rebuild') : t(`instances.${op}`)}
      confirmText={deleting ? inst.name : undefined}
      scope={deleting || op === 'kill' ? 'group' : undefined}
      disabled={changed || !allowed}
      pending={pending}
      onConfirm={onConfirm}
      onCancel={onCancel}
    />
  )
}
