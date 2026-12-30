import { toast } from 'sonner'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { usePermissionsStore } from '@/stores/permissions'
import { useInstanceGroups, useCreateInstanceGroup, useUpdateInstanceGroup, useDeleteInstanceGroup, useAddInstanceGroupMembers, useRemoveInstanceGroupMembers } from '@/api/instanceGroups'
import { useConsoleStore } from '@/stores/console'
import { InstanceGroupTree as InstanceGroupTreeView } from '@/components/views/instances/InstanceGroupTree'

// 原文件的导出名必须原样再导出，否则调用点（InstanceGroupManager 等）会断。
export { INSTANCE_DND_MIME } from '@/components/views/instances/InstanceGroupTree'

/**
 * 分组树的应用接线层。
 *
 * 树本体是受控视图（见 components/views）；本层取分组列表、接 console store 的折叠态与四个写动作、
 * 把提示交给 toast。保留同路径的导出与同一套 props，调用点无需改动。
 */
export function InstanceGroupTree({
  selectedGroupId,
  selectedIds,
  onClear,
  onSelect,
}: {
  /** 当前选中组 id；null=未选（右列表显示「全部/未选」）。 */
  selectedGroupId: number | null
  selectedIds?: number[]
  onClear?: () => void
  onSelect: (groupId: number | null) => void
}) {
  const { t } = useTranslation()
  const canWrite = usePermissionsStore((s) => s.hasPerm('instance.write'))
  const { data: groups, isLoading, isError, refetch } = useInstanceGroups()
  const collapsedGroups = useConsoleStore((s) => s.collapsedGroups)
  const toggleGroup = useConsoleStore((s) => s.toggleGroup)

  const create = useCreateInstanceGroup()
  const update = useUpdateInstanceGroup()
  const del = useDeleteInstanceGroup()
  const addMembers = useAddInstanceGroupMembers()
  const removeMembers = useRemoveInstanceGroupMembers()

  if (isError) return (
    <div role="alert" className="space-y-2 text-sm">
      <p>{t('instanceGroups.unavailable')}</p>
      <Button variant="outline" onClick={() => void refetch()}>{t('grouping.retry')}</Button>
    </div>
  )

  return (
    <InstanceGroupTreeView
      selectedGroupId={selectedGroupId}
      onSelect={onSelect}
      canWrite={canWrite}
      selectedIds={selectedIds}
      onClear={onClear}
      onMove={(position) => update.mutateAsync(position).then(() => undefined)}
      onRemove={(payload) => removeMembers.mutateAsync(payload).then(() => undefined)}
      groups={groups ?? []}
      loading={isLoading}
      collapsedGroups={collapsedGroups}
      onToggleCollapsed={toggleGroup}
      onCreate={(payload) => create.mutateAsync(payload).then(() => undefined)}
      onRename={(payload) => update.mutateAsync(payload).then(() => undefined)}
      onDelete={(id) => del.mutateAsync(id).then(() => undefined)}
      onDropInstances={(payload) =>
        addMembers.mutateAsync({ id: payload.groupId, instanceIds: payload.instanceIds })
      }
      notify={(kind, message) => {
        if (kind === 'success') toast.success(message)
        else toast.error(message)
      }}
    />
  )
}
