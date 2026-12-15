import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ArrowUpRight } from 'lucide-react'
import { PaginationBar } from '@jianmanager/ui/components/pagination'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { usePermissionsStore } from '@/stores/permissions'
import { useAuthStore } from '@/stores/auth'
import { isWorldBackupActive, type WorldBackupRuns } from '@/lib/backups/world-backup'
import { formatFileSize } from '@/lib/shared/format-file-size'

interface HistoryProps {
  data: WorldBackupRuns
  onPageChange: (page: number) => void
  canReadTasks: boolean
}

export default function WorldBackupHistory({ data, onPageChange, canReadTasks }: HistoryProps) {
  const { t, i18n } = useTranslation()
  // 任务详情按归属隔离：非管理员点进他人任务只能得到 404，链接必须与后端的收敛口径一致。
  const admin = usePermissionsStore((s) => s.isPlatformAdmin)
  const currentUserId = useAuthStore((s) => s.claimsUserId)
  const pages = Math.ceil(data.total / data.pageSize)
  if (!data.total) return <p className="p-3 text-sm text-muted-foreground">{t('worldBackup.noRuns')}</p>
  return (
    <>
      <ol className="divide-y text-xs">
        {data.items.map((run) => {
          const active = isWorldBackupActive(run)
          const level = active ? 'info' : run.state === 'succeeded' ? 'success' : 'danger'
          const error = run.errorCode || (run.retention === 'failed' ? 'RETENTION_FAILED' : '')
          return (
            <li className="space-y-2 p-3" key={run.runId}>
              <div className="flex flex-wrap items-center gap-2">
                <StatusBadge level={level} label={t(`worldBackup.state.${run.state}`)} pulse={active} />
                <span>{t(`worldBackup.trigger.${run.trigger}`)}</span>
                <span className="text-muted-foreground">{t('worldBackup.revision', { revision: run.revision })}</span>
                {!active && run.retention !== 'failed' && <span className="text-muted-foreground">{t(`worldBackup.cleanup.${run.retention}`)}</span>}
                {canReadTasks && run.taskId && (admin || run.createdBy === currentUserId) && (
                  <Link to={`/tasks?task=${encodeURIComponent(run.taskId)}`} className="ms-auto inline-flex items-center gap-1 text-primary hover:underline">
                    {t('worldBackup.task')}<ArrowUpRight className="size-3.5" aria-hidden />
                  </Link>
                )}
              </div>
              <dl className="grid gap-x-4 gap-y-2 tabular-nums sm:grid-cols-2 lg:grid-cols-[1fr_1fr_auto_auto_auto]">
                <div><dt className="text-muted-foreground">{t('worldBackup.started')}</dt>
                  <dd>{run.startedAt ? new Date(run.startedAt).toLocaleString(i18n.language) : '—'}</dd>
                </div>
                <div><dt className="text-muted-foreground">{t('worldBackup.finished')}</dt>
                  <dd>{run.finishedAt ? new Date(run.finishedAt).toLocaleString(i18n.language) : '—'}</dd>
                </div>
                {run.snapshotId && (
                  <>
                    <div><dt className="text-muted-foreground">{t('worldBackup.files')}</dt><dd>{run.fileCount.toLocaleString(i18n.language)}</dd></div>
                    <div><dt className="text-muted-foreground">{t('worldBackup.total')}</dt><dd>{formatFileSize(run.totalBytes)}</dd></div>
                    <div><dt className="text-muted-foreground">{t('worldBackup.added')}</dt><dd>{formatFileSize(run.addedBytes)}</dd></div>
                  </>
                )}
              </dl>
              {run.snapshotId && (
                <p className="flex flex-wrap gap-x-2"><span className="text-muted-foreground">{t('worldBackup.snapshot')}</span>
                  <code className="select-all break-all">{run.snapshotId}</code>
                </p>
              )}
              {error && <p className={run.retention === 'failed' ? 'text-warning-ink' : 'text-destructive'}>{t([`worldBackup.errors.${error}`, 'worldBackup.errors.INTERNAL_ERROR'])}</p>}
            </li>
          )
        })}
      </ol>
      {pages > 1 && (
        <PaginationBar
          className="flex-wrap border-t p-3" page={data.page} totalPages={pages} onChange={onPageChange}
          totalLabel={t('worldBackup.count', { count: data.total })} pageLabel={`${data.page} / ${pages}`}
          prevLabel={t('common.prevPage')} nextLabel={t('common.nextPage')}
        />
      )}
    </>
  )
}
