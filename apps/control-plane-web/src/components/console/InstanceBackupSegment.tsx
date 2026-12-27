import { Link } from 'react-router'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { useInstance } from '@/api/instances'
import { usePermissionsStore } from '@/stores/permissions'
import { useBackups, useCreateBackup, useDeleteBackup, useRestoreBackup } from '@/api/backups'
import { useBackupStorages } from '@/api/backupStorages'
import { useDeleteSchedule, useSchedules, useUpdateSchedule } from '@/api/schedules'
import { hasActiveBackup } from '@/lib/backups/backup'
import InstanceBackupSegmentView from '@/components/views/instances/InstanceBackupSegment'
import { useTranslation } from 'react-i18next'

/** 进行中备份时的轮询间隔（毫秒）：刷新进度直至完成（复用 BackupsPage 模式）。 */
const ACTIVE_POLL_MS = 3000

/** 
 * 实例「备份 · 定时」分区的应用接线层。
 *
 * 分区本体是受控视图（见 components/views）；本层取两份列表（备份带「进行中轮询」）、存活判定、
 * 五个动作与「去创建定时任务」链接，把提示交给 toast。
 * 保留同路径的默认导出与同一套 props，调用点无需改动。
 */
export default function InstanceBackupSegment({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const { data: instance } = useInstance(instanceId)
  const canRead = usePermissionsStore((s) => s.hasPerm('backup.read'))
  const canWrite = usePermissionsStore((s) => s.hasPerm('backup.write'))
  const { data: storages } = useBackupStorages(canRead)
  const { data: schedules, isLoading: schedulesLoading, isError: schedulesError, refetch: refetchSchedules } = useSchedules(instanceId)

  // 先无轮询取一次判定是否有进行中备份，再据此决定轮询间隔（复用 BackupsPage 模式）。
  const probe = useBackups(instanceId)
  const active = hasActiveBackup(probe.data ?? [])
  const {
    data: backups,
    isLoading: backupsLoading,
    isError: backupsError,
    refetch: refetchBackups,
  } = useBackups(instanceId, {
    refetchInterval: active ? ACTIVE_POLL_MS : false,
  })

  const createBackup = useCreateBackup(instanceId)
  const deleteBackup = useDeleteBackup()
  const restoreBackup = useRestoreBackup()
  const updateSchedule = useUpdateSchedule()
  const deleteSchedule = useDeleteSchedule()

  // 实例进程可能存活（STARTING/RUNNING/STOPPING）时禁止恢复，与后端恢复守卫一致：
  // 运行中的服务器下次自动存档会覆盖掉刚恢复的文件，恢复会静默失效。
  const instanceLive = !!instance && ['STARTING', 'RUNNING', 'STOPPING'].includes(instance.status)

  return (
    <InstanceBackupSegmentView
      backups={backups ?? []}
      backupsLoading={backupsLoading}
      backupsError={backupsError}
      onRetryBackups={() => void refetchBackups()}
      backupsActive={active}
      storages={storages ?? []}
      schedules={schedules ?? []}
      schedulesLoading={schedulesLoading}
      schedulesError={schedulesError}
      onRetrySchedules={() => void refetchSchedules()}
      instanceLive={instanceLive}
      onCreateBackup={async (payload) => {
        await createBackup.mutateAsync({
          name: `${payload.incremental ? 'inc' : 'full'}-${new Date().toISOString().slice(0, 19)}`,
          incremental: payload.incremental,
          storageId: payload.storageId,
        })
      }}
      onRestoreBackup={async (backupId) => {
        await restoreBackup.mutateAsync(backupId)
      }}
      onDeleteBackup={async (backupId) => {
        await deleteBackup.mutateAsync(backupId)
      }}
      onToggleSchedule={async (payload) => {
        await updateSchedule.mutateAsync({ id: payload.id, body: { enabled: payload.enabled } })
      }}
      onDeleteSchedule={async (scheduleId) => {
        await deleteSchedule.mutateAsync(scheduleId)
      }}
      worldBackupLink={(canRead || canWrite) && (
        <Button asChild size="sm" variant="outline" className="w-full sm:w-auto">
          <Link to={`/backups?instanceId=${instanceId}&tab=world`}>{t('worldBackup.title')}</Link>
        </Button>
      )}
      createScheduleLink={
        // 创建/编辑表单较重（cron 预设/校验/预览），v1 引导去独立页（spec §2.2）。
        <Button asChild size="sm" variant="outline">
          <Link to="/schedules">{t('serverConsole.goCreateSchedule')}</Link>
        </Button>
      }
      notify={(kind, message) => {
        if (kind === 'success') toast.success(message)
        else toast.error(message)
      }}
    />
  )
}
