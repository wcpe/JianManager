// 视图已回迁应用侧（迁包已撤销）；本层只做列表取数、进行中轮询、写动作与 toast 接线。
import { useSearchParams } from 'react-router'
import { usePermissionsStore } from '@/stores/permissions'
import WorldBackupPanel from '@/components/console/WorldBackupPanel'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useBackups, useCreateBackup, useDeleteBackup, useRestoreBackup } from '@/api/backups'
import { useBackupStorages } from '@/api/backupStorages'
import { useInstance } from '@/api/instances'
import { InstancePicker } from '@/components/instances/InstancePicker'
import { hasActiveBackup } from '@/lib/backups/backup'
import type { BackupInfo } from '@/lib/backups/backup'
import { BackupsPageView } from '@/components/views/backups/BackupsPageView'

/** 进行中备份时的轮询间隔（毫秒）：刷新进度直至完成。 */
const ACTIVE_POLL_MS = 3000

/** 
 * 稳定的空数组常量：`backups ?? []` 会让「数据未到」时的每次渲染都产生新数组引用，
 * 视图侧按 `[backups]` 记忆化的派生量（汇总、id→备份映射、虚拟行高模型）因此全部失效。
 */
const EMPTY_BACKUPS: BackupInfo[] = []

/** 从 mutation 错误里取后端消息，缺省回落到兜底文案（增量缺基准 422 / 实例未停止 409 都靠它透传）。 */
function errMessage(err: unknown, fallback: string): string {
  const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
  return msg || fallback
}

/** 
 * 备份管理页容器：备份列表取数与进行中轮询、实例选择、创建/恢复/删除三个
 * 写动作与 toast 文案都在这里决定，表格、卡片、视图切换与两次二次确认交共享视图。
 *
 * 受控状态归属：`instanceId` 是备份列表与实例详情查询的键（一变即重新取数），故归本层；
 * 视图内的卡片/列表切换、创建目标存储位置与两个确认框开合是纯 UI 状态，留包内。
 * 保留同路径默认导出，路由表（route-chunks 惰性加载）与既有 DOM 测试无需改动。
 */
export default function BackupsPage() {
  const { t } = useTranslation()
  const [params, setParams] = useSearchParams()
  const id = Number(params.get('instanceId'))
  const instanceId = Number.isSafeInteger(id) && id > 0 ? id : null
  const canRead = usePermissionsStore((s) => s.hasPerm('backup.read'))
  const canWrite = usePermissionsStore((s) => s.hasPerm('backup.write'))
  const showWorld = (canRead || canWrite) && !!instanceId && params.get('tab') === 'world'
  const { data: storages } = useBackupStorages(canRead && !showWorld)
  // 切换实例时详情查询会短暂返回上一实例的占位值，不能用它判断新实例已停写。
  const detail = useInstance(instanceId ?? 0)
  const selectedInst = detail.data?.id === instanceId && !detail.isError ? detail.data : undefined
  const archiveInstanceId = !showWorld && instanceId ? instanceId : undefined

  // 先无轮询取一次以判定是否有进行中备份，再据此决定轮询间隔。
  const probe = useBackups(archiveInstanceId)
  const active = hasActiveBackup(probe.data ?? [])
  const { data: backups, isLoading, isError } = useBackups(archiveInstanceId, {
    refetchInterval: active ? ACTIVE_POLL_MS : false,
  })

  const createBackup = useCreateBackup(instanceId ?? 0)
  const deleteBackup = useDeleteBackup()
  const restoreBackup = useRestoreBackup()

  // 实例进程可能存活（STARTING/RUNNING/STOPPING）时禁止恢复，与后端恢复守卫一致：
  // 运行中的服务器下次自动存档会覆盖掉刚恢复的文件，恢复会静默失效。
  const instanceLive = !!selectedInst && ['STARTING', 'RUNNING', 'STOPPING'].includes(selectedInst.status)

  return (
    <BackupsPageView
      instanceId={instanceId}
      onInstanceChange={(next) => setParams((prev) => {
        if (next) prev.set('instanceId', String(next))
        else prev.delete('instanceId')
        return prev
      }, { replace: true })}
      showWorld={showWorld}
      onTabChange={(tab) => setParams((prev) => {
        if (tab === 'world') prev.set('tab', tab)
        else prev.delete('tab')
        return prev
      }, { replace: true })}
      worldBackups={instanceId && (canRead || canWrite) && (
        <WorldBackupPanel
          key={instanceId}
          instanceId={instanceId}
          instance={selectedInst}
          onRefreshInstance={() => void detail.refetch()}
          canRead={canRead}
          canWrite={canWrite}
        />
      )}
      storages={storages ?? []}
      backups={backups ?? EMPTY_BACKUPS}
      isLoading={isLoading}
      isError={isError}
      backupsActive={active}
      instanceLive={instanceLive}
      creating={createBackup.isPending}
      restoring={restoreBackup.isPending}
      // 实例候选走服务端搜索（千级实例不能一次拉全量）：防抖、候选窗口与请求时机都在接线层。
      // valueLabel 保证已选实例不在候选窗口内时触发器仍显示名称，而非退化成裸 id。
      renderInstancePicker={({ value, onChange }) => (
        <InstancePicker
          className="w-52"
          value={value}
          onChange={onChange}
          valueLabel={selectedInst?.name}
          placeholder={t('backups.selectInstance', '选择实例')}
        />
      )}
      onCreate={({ incremental, storageId }) => {
        if (!instanceId) return
        createBackup.mutate(
          {
            name: `${incremental ? 'inc' : 'full'}-${new Date().toISOString().slice(0, 19)}`,
            incremental,
            storageId,
          },
          {
            onSuccess: () => toast.success(t('backups.creating', '创建中...')),
            // 增量缺少基准时后端回 422 BUSINESS_ERROR，透传定向提示。
            onError: (err: unknown) => toast.error(errMessage(err, t('backups.createFailed', '创建备份失败'))),
          },
        )
      }}
      onRestore={async (backupId) => {
        try {
          await restoreBackup.mutateAsync(backupId)
          toast.success(t('backups.restoring', '恢复中...'))
        } catch (err: unknown) {
          // 实例未停止时后端回 409 INSTANCE_NOT_STOPPED，透传定向提示。错误在此吞掉：
          // 视图据 Promise 结束关窗，与原页「成败都关窗」一致。
          toast.error(errMessage(err, t('backups.restoreFailed', '恢复备份失败')))
        }
      }}
      onDelete={(backupId) => {
        deleteBackup.mutate(backupId, {
          onSuccess: () => toast.success(t('common.deleted', '已删除')),
          onError: (err: unknown) => toast.error(errMessage(err, t('backups.deleteFailed', '删除备份失败'))),
        })
      }}
    />
  )
}
