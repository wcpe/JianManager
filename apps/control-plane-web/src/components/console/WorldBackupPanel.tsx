import { useEffect, useId, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { CalendarClock, History, LockKeyhole, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { Progress } from '@jianmanager/ui/components/progress'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { usePermissionsStore } from '@/stores/permissions'
import { useBackupStorages } from '@/api/backupStorages'
import type { InstanceInfo } from '@/api/instances'
import { useTask } from '@/api/tasks'
import { useStartWorldBackup, useWorldBackupPolicy, useWorldBackupRuns, worldBackupErrorCode } from '@/api/worldBackups'
import { isWorldBackupActive, type WorldBackupPolicy, worldBackupPath } from '@/lib/backups/world-backup'
import WorldBackupHistory from '@/components/views/backups/WorldBackupHistory'
import WorldBackupPolicyDialog from './WorldBackupPolicyDialog'

interface WorldBackupPanelProps {
  instanceId: number
  instance?: Pick<InstanceInfo, 'name' | 'uuid' | 'status'>
  onRefreshInstance: () => void
  canRead: boolean
  canWrite: boolean
}

export default function WorldBackupPanel({ instanceId, instance, canRead, canWrite, onRefreshInstance }: WorldBackupPanelProps) {
  const { t, i18n } = useTranslation()
  const hintId = useId()
  const client = useQueryClient()
  const admin = usePermissionsStore((s) => s.isPlatformAdmin)
  const canReadTasks = usePermissionsStore((s) => s.hasPerm('task.read'))
  const canEdit = admin && canRead && canWrite
  const storages = useBackupStorages(canEdit)
  const choices = (storages.data ?? []).filter((s) => s.type === 's3')
  const [page, setPage] = useState(1)
  // 保留打开时的原修订，后台更新不能把过期表单变成基于最新版本的覆盖写。
  const [draft, setDraft] = useState<WorldBackupPolicy | null | undefined>()
  const policyQuery = useWorldBackupPolicy(instanceId, canRead, admin)
  const policy = canRead ? policyQuery.data : undefined
  const storage = canEdit ? choices.find((choice) => choice.id === policy?.storageId) : undefined
  const start = useStartWorldBackup(instanceId)
  // 翻到历史页仍要观察首条，防止旧页没有在途记录时重复提交。
  const first = useWorldBackupRuns(instanceId, 1, canRead, !!policy?.enabled)
  const older = useWorldBackupRuns(instanceId, page, canRead && page > 1, false)
  const history = page === 1 ? first : older
  const active = canRead ? first.data?.items.find(isWorldBackupActive) : undefined
  const taskId = canRead ? active?.taskId : start.data?.taskId
  const ownTask = !!taskId && taskId === start.data?.taskId
  const task = useTask(canReadTasks && (admin || ownTask) ? taskId : undefined)
  const taskActive = task.data?.task.state === 'pending' || task.data?.task.state === 'running'
  const busy = start.isPending || !!active || taskActive
  const stopped = instance?.status === 'STOPPED'
  const canStart = stopped && !busy && (!canRead || (!!policy && !policyQuery.isError && first.isSuccess))
  const lastRun = canRead ? first.data?.items[0] : undefined
  useEffect(() => {
    if (!lastRun?.finishedAt) return
    void client.invalidateQueries({ queryKey: ['world-backups', instanceId, 'policy'] })
  }, [client, instanceId, lastRun?.finishedAt])

  function refresh() {
    onRefreshInstance()
    if (!canRead) return
    void policyQuery.refetch()
    void first.refetch()
    if (page > 1) void older.refetch()
    if (canEdit) void storages.refetch()
  }

  return (
    <div className="min-w-0 space-y-3">
      <Panel
        icon={<LockKeyhole aria-hidden className="size-4" />}
        title={t('worldBackup.policy')}
        actions={
          <Button size="sm" variant="ghost" onClick={refresh} aria-label={t('common.refresh')}>
            <RefreshCw aria-hidden className="size-4" />
          </Button>
        }
        bodyClassName="space-y-3 text-sm"
      >
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="break-all font-medium">{instance?.name ?? `#${instanceId}`}</span>
              <StatusBadge level={stopped ? 'success' : 'warning'} label={t(stopped ? 'worldBackup.stopped' : 'worldBackup.notStopped')} />
              {policy && <StatusBadge level={policy.enabled ? 'info' : 'neutral'} label={t(policy.enabled ? 'worldBackup.scheduled' : 'worldBackup.manualOnly')} />}
            </div>
            <p id={hintId} className={stopped ? 'text-xs text-muted-foreground' : 'text-xs text-warning-ink'}>
              {t(stopped ? 'worldBackup.stopHint' : 'worldBackup.errors.INSTANCE_NOT_STOPPED')}
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            {canEdit && policy !== undefined && !policyQuery.isError && (
              <Button size="sm" variant="outline" disabled={!instance?.uuid} onClick={() => setDraft(policy)}>
                {t(policy ? 'worldBackup.edit' : 'worldBackup.configure')}
              </Button>
            )}
            {canWrite && (
              <Button size="sm" aria-describedby={hintId} disabled={!canStart} onClick={() => {
                setPage(1)
                start.mutate()
              }}>
                {t('worldBackup.run')}
              </Button>
            )}
          </div>
        </div>
        {canRead && (policyQuery.isError ? (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive">
            {t('worldBackup.policyFailed')}
            <Button size="sm" variant="outline" onClick={() => void policyQuery.refetch()}>{t('common.retry')}</Button>
          </div>
        ) : policy === undefined ? <p role="status">{t('common.loading')}</p> : !policy ? (
          <p className="text-muted-foreground">{t('worldBackup.noPolicy')}</p>
        ) : (
          <>
            <dl className="grid gap-3 border-y py-3 text-xs sm:grid-cols-2 xl:grid-cols-4">
              <div><dt className="text-muted-foreground">{t('worldBackup.lastSuccess')}</dt>
                <dd className="mt-1 font-medium tabular-nums">{policy.lastSuccessAt ? new Date(policy.lastSuccessAt).toLocaleString(i18n.language) : t('backups.neverSuccess')}</dd>
              </div>
              <div><dt className="text-muted-foreground">{t('worldBackup.nextRun')}</dt>
                <dd className="mt-1 font-medium tabular-nums">{policy.enabled && policy.nextRunAt ? new Date(policy.nextRunAt).toLocaleString(i18n.language) : '—'}</dd>
              </div>
              <div><dt className="text-muted-foreground">{t('worldBackup.schedule')}</dt>
                <dd className="mt-1 flex items-center gap-1 font-medium"><CalendarClock aria-hidden className="size-3.5" />
                  {policy.enabled ? t('worldBackup.every', { minutes: policy.intervalMinutes }) : t('worldBackup.manualOnly')}
                </dd>
              </div>
              <div><dt className="text-muted-foreground">{t('worldBackup.retention')}</dt>
                <dd className="mt-1 font-medium">{policy.keepLast ? t('worldBackup.keep', { count: policy.keepLast }) : t('worldBackup.keepAll')}</dd>
              </div>
            </dl>
            <dl className="grid min-w-0 gap-3 break-all text-xs md:grid-cols-3">
              <div><dt className="text-muted-foreground">{t('worldBackup.storage')}</dt>
                <dd className="mt-1">{storage?.name ?? `#${policy.storageId}`}</dd>
                {storage && instance && <dd className="mt-1 font-mono text-muted-foreground">{worldBackupPath(storage.prefix, instance.uuid)}</dd>}
              </div>
              <div><dt className="text-muted-foreground">{t('worldBackup.worlds')}</dt>
                <dd className="mt-1 space-y-1 font-mono">{policy.worldDirs.map((dir) => <p key={dir}>{dir}</p>)}</dd>
              </div>
              <div><dt className="text-muted-foreground">{t('worldBackup.plugins')}</dt>
                <dd className="mt-1 space-y-1 font-mono">{policy.pluginDirs?.length ? policy.pluginDirs.map((dir) => <p key={dir}>{dir}</p>) : '—'}</dd>
              </div>
            </dl>
          </>
        ))}
        {start.isError && <p role="alert" className="text-destructive">{t([`worldBackup.errors.${worldBackupErrorCode(start.error)}`, 'worldBackup.errors.INTERNAL_ERROR'])}</p>}
        {(busy || (!canRead && start.data)) && (
          <div role="status" className="flex flex-wrap items-center gap-2 border-t pt-3 text-xs">
            {t(busy ? 'worldBackup.running' : 'worldBackup.accepted')}
            {task.data && <><Progress value={task.data.task.progress} className="max-w-40" aria-label={t('tasks.progress')} /><span>{task.data.task.progress}%</span></>}
            {!canRead && canReadTasks && taskId && <Link className="text-primary underline" to={`/tasks?task=${encodeURIComponent(taskId)}`}>{t('tasks.openCenter')}</Link>}
          </div>
        )}
      </Panel>
      {canRead && (
        <Panel icon={<History aria-hidden className="size-4" />} title={t('worldBackup.history')} bodyClassName="px-0 py-0">
          {history.isError ? (
            <div role="alert" className="flex flex-wrap items-center gap-2 p-3 text-sm text-destructive">
              {t('worldBackup.historyFailed')}
              <Button size="sm" variant="outline" onClick={() => void history.refetch()}>{t('common.retry')}</Button>
            </div>
          ) : history.data ? (
            <WorldBackupHistory data={history.data} onPageChange={setPage} canReadTasks={canReadTasks} />
          ) : <p className="p-3 text-sm" role="status">{t('common.loading')}</p>}
        </Panel>
      )}
      {canEdit && instance && draft !== undefined && (
        <WorldBackupPolicyDialog
          instanceId={instanceId} instance={instance} existing={draft} choices={choices}
          storageError={storages.isError} loading={storages.isLoading}
          onRetry={() => void storages.refetch()} onClose={() => setDraft(undefined)}
        />
      )}
    </div>
  )
}
