import { usePermissionsStore } from '@/stores/permissions'
import { useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ArrowRight, Files, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { importErrorCode, useConfirmImport, useImportConflicts, useImportPreview, type ImportEntry } from '@/api/gitOpsImport'
import { ImportAlert, ImportHash, ImportTime } from './ImportDetails'
import ImportConflictDialog from './ImportConflictDialog'
import { PluginActions, PluginFields } from './PluginConfigPanel'

/** 只显示来源、修订、作用域和摘要，不请求或持久化上游正文。 */
function EntrySources({ entry }: { entry: ImportEntry }) {
  const { t } = useTranslation()
  return (
    <div className="min-w-0 space-y-1 text-xs text-muted-foreground">
      {entry.sourceKind && <ImportHash label={t(`gitOpsImport.sourceLabel.${entry.sourceKind}`)} value={entry.sourceHash} />}
      {entry.legacyVersionId && (
        <div className="break-all">{t('gitOpsImport.layerId')} #{entry.legacyVersionId} · {entry.scopeLevel} {entry.scopeRefId}</div>
      )}
      {entry.conflictId && <details>
        <summary className="cursor-pointer hover:text-foreground">{t('gitOpsImport.inputHashes')}</summary>
        {(['git', 'legacy', 'instance', 'target'] as const).map(source => {
          const hash = entry[`${source}Hash`]
          return hash && <p key={source}>{t(`gitOpsImport.sourceLabel.${source}`)} <code className="break-all select-all">{hash}</code></p>
        })}
      </details>}
      {entry.errorCode && <ImportAlert error={entry.errorCode} />}
    </div>
  )
}

/** 批次切换时父组件重建本面板，批次内回读则保留操作员的选择。 */
interface ImportReviewProps { batchId: number; canWrite: boolean }

export default function ImportReview({ batchId, canWrite }: ImportReviewProps) {
  const canInspect = usePermissionsStore(s => s.hasPerm('instance.read'))
  const { t } = useTranslation()
  const [selected, setSelected] = useState<number[]>([])
  const [editing, setEditing] = useState<number | null>(null)
  const [resolutionError, setResolutionError] = useState('')
  const preview = useImportPreview(batchId)
  const batch = preview.data
  const conflicts = useImportConflicts(preview.isError ? undefined : batch)
  const confirm = useConfirmImport(batchId)
  const error = resolutionError || (confirm.isError && importErrorCode(confirm.error))
  const denied = error && ['FORBIDDEN', 'UNAUTHORIZED', 'NOT_FOUND'].includes(error)
  const busy = preview.isFetching || conflicts.isFetching || confirm.isPending
  const stale = error && ['SOURCE_CHANGED', 'REVISION_CONFLICT', 'CONFLICT_UNRESOLVED'].includes(error)

  if (preview.isPending) return <p role="status" className="p-3 text-sm">{t('common.loading')}</p>
  if (preview.isError || conflicts.isError || denied || !batch || batch.id !== batchId) {
    return (
      <div className="space-y-2">
        <ImportAlert error={preview.error ?? conflicts.error ?? (error || 'NOT_FOUND')} />
        {!denied && <Button variant="outline" disabled={busy} onClick={() => void (conflicts.isError ? conflicts.refetch() : preview.refetch())}>{t('common.retry')}</Button>}
      </div>
    )
  }
  const confirmed = batch.state === 'confirmed'
  const editable = canWrite && (batch.state === 'preview' || batch.state === 'draft') && !batch.errorCode
  const records = new Map(conflicts.data?.items.filter(c => c.batchId === batch.id).map(c => [c.entryId, c]))
  const chosenIds = batch.entries.filter(e => confirmed ? e.selected : selected.includes(e.id)).map(e => e.id)
  // 后端要求整个批次先完成裁决，包括未选中的冲突项，随后才允许选择性写入。
  const unresolved = batch.entries.filter(e => {
    if (!e.conflictId) return e.state === 'open'
    const row = records.get(e.id)
    return e.state !== 'resolved' || row?.state !== 'resolved' || row.id !== e.conflictId
  }).length
  const active = conflicts.data?.items.find(c => c.id === editing && c.state === 'open' && c.batchId === batch.id)
  const plugins = batch.sourceType === 'plugin_git'
  const workspaceId = batch.workspaceId
  const canConfirm = editable && chosenIds.length > 0 && !busy && !stale && !unresolved && !batch.entries.some(e => e.errorCode)

  return (
    <Panel icon={<Files className="size-4" aria-hidden />} title={t('gitOpsImport.batch', { id: batch.id, revision: batch.revision })}
      actions={<Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => {
        void preview.refetch()
        if (conflicts.isEnabled) void conflicts.refetch()
      }}><RefreshCw aria-hidden className={busy ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}</Button>}
      bodyClassName="space-y-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-muted-foreground">
        <StatusBadge level={confirmed ? 'success' : batch.state === 'failed' ? 'danger' : 'info'} label={t(`gitOpsImport.batchState.${batch.state}`)} />
        <span className="break-all">{t(`gitOpsImport.sourceLabel.${batch.sourceType}`)} #{batch.sourceId} · <code>{batch.sourceRevision}</code></span>
        <span>{batch.environment} {batch.type}</span>
        <ImportTime value={batch.createdAt} />
        {batch.collectionId && <span className="break-all">{t('gitOpsImport.collection')} <code>{batch.collectionId}</code></span>}
      </div>
      {batch.errorCode && <ImportAlert error={batch.errorCode} />}
      {error && <ImportAlert error={error} />}
      {confirmed && (
        <div role="status" className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-success-weak px-3 py-2 text-sm text-success-ink">
          {t(plugins ? 'gitOpsImport.plugins.confirmed' : 'gitOpsImport.confirmed', { count: chosenIds.length })}
          {!plugins && canInspect && batch.instanceId && <Button asChild variant="outline" size="sm">
            <Link to={`/gitops/managed?batchId=${batch.id}&instanceId=${batch.instanceId}`}>{t('nav.gitManaged')}<ArrowRight aria-hidden /></Link>
          </Button>}
          {!plugins && workspaceId != null && Number.isSafeInteger(workspaceId) && workspaceId > 0 && (
            <Button asChild variant="outline" size="sm"><Link to={`/gitops/workspaces?workspaceId=${workspaceId}`}>{t('gitOpsImport.workspace')}<ArrowRight aria-hidden /></Link></Button>
          )}
        </div>
      )}
      {plugins && confirmed && <PluginActions batch={batch} />}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3 text-sm">
        <span>{t('gitOpsImport.selection', { selected: chosenIds.length, count: batch.entries.length })}</span>
        {editable && unresolved > 0 && <span className="text-warning-ink">{t('gitOpsImport.unresolved', { count: unresolved })}</span>}
        {plugins && editable && <Button size="sm" variant="outline" disabled={busy || !!stale}
          onClick={() => setSelected(chosenIds.length === batch.entries.length ? [] : batch.entries.map(e => e.id))}>
          {t(chosenIds.length === batch.entries.length ? 'gitOpsImport.plugins.clear' : 'gitOpsImport.plugins.all')}
        </Button>}
        {editable && <Button size="sm" disabled={!canConfirm} onClick={() => confirm.mutate({ ids: chosenIds, revision: batch.revision })}>
          {t(confirm.isPending ? 'gitOpsImport.confirming' : plugins ? 'gitOpsImport.plugins.confirm' : 'gitOpsImport.confirm')}
        </Button>}
      </div>
      <ul className="divide-y border-y">
        {batch.entries.map(entry => {
          const conflict = records.get(entry.id)
          const checked = chosenIds.includes(entry.id)
          return (
            <li key={entry.id} className="grid min-w-0 items-start gap-3 py-3 sm:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)_auto]">
              <div className="flex min-w-0 items-start gap-3">
                {editable && <Checkbox className="mt-0.5" aria-label={t('gitOpsImport.select', { path: entry.targetPath })} checked={checked}
                  disabled={confirm.isPending || !!stale || !!entry.errorCode}
                  onCheckedChange={enabled => setSelected(ids => enabled ? [...ids, entry.id] : ids.filter(id => id !== entry.id))} />}
                <div className="min-w-0 space-y-1">
                  <code className="block text-sm font-medium break-all">{entry.targetPath}</code>
                  <div className="flex items-start gap-1 text-xs text-muted-foreground">
                    <ArrowRight aria-hidden className="size-3.5 shrink-0" /><code className="break-all">{entry.repoPath}</code>
                  </div>
                  <p className="text-xs text-muted-foreground">{t(`gitOpsImport.targetKind.${entry.targetKind}`)}{entry.instanceId && ` #${entry.instanceId}`}</p>
                </div>
              </div>
              <EntrySources entry={entry} />
              <div className="space-y-1 text-xs sm:text-right">
                {confirmed ? <StatusBadge level={checked ? 'success' : 'neutral'} label={t(checked ? 'gitOpsImport.included' : 'gitOpsImport.skipped')} />
                  : entry.conflictId && entry.state === 'open' ? (
                    editable ? <Button size="sm" variant="outline" disabled={busy || !!stale || conflict?.state !== 'open' || conflict.id !== entry.conflictId}
                      aria-label={t('gitOpsImport.resolve', { path: entry.targetPath })} onClick={() => setEditing(entry.conflictId ?? null)}>
                      {t('gitOpsImport.resolveAction')}
                    </Button> : <StatusBadge level="warning" label={t('gitOpsImport.open')} />
                  ) : <StatusBadge level="neutral" label={t(entry.conflictId ? 'gitOpsImport.resolved' : 'gitOpsImport.ready')} />}
                {conflict?.decision && <p>{t(`gitOpsImport.sourceLabel.${conflict.decision}`)}</p>}
                {conflict?.resolvedAt && <p className="text-muted-foreground">#{conflict.resolvedBy} · <ImportTime value={conflict.resolvedAt} /></p>}
              </div>
              {entry.plugin && <div className="min-w-0 sm:col-span-3"><PluginFields review={entry.plugin} /></div>}
            </li>
          )
        })}
      </ul>
      {active && editable && <ImportConflictDialog conflict={active} key={active.id} onClose={() => setEditing(null)}
        onInvalid={code => { setResolutionError(code); setEditing(null) }} />}
    </Panel>
  )
}
