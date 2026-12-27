import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FileCheck2, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { usePermissionsStore } from '@/stores/permissions'
import { managedFileErrorCode, useAdoptManagedFile, useManagedFiles, useReleaseManagedFile, type ManagedFile } from '@/api/gitOpsManagedFiles'
import { useImportPreview } from '@/api/gitOpsImport'
import { ImportAlert, ImportHash, ImportTime } from './ImportDetails'

interface ManagedFilesPanelProps {
  batchId?: number
  instanceId?: number
}

/** 显式接管面板只消费已确认的导入条目；渲染本身不会发起接管写操作。 */
export default function ManagedFilesPanel({ batchId, instanceId }: ManagedFilesPanelProps) {
  const { t } = useTranslation()
  const canReadInstances = usePermissionsStore(s => s.hasPerm('instance.read'))
  const canWrite = usePermissionsStore(s => s.hasPerm('workspace.write') && s.hasPerm('instance.write'))
  const batchQuery = useImportPreview(batchId ?? null)
  const batch = batchQuery.data
  const [draftInstance, setDraftInstance] = useState(instanceId ? String(instanceId) : '')
  const [confirming, setConfirming] = useState<ManagedFile | null>(null)
  const [releasing, setReleasing] = useState<ManagedFile | null>(null)
  const id = Number(draftInstance)
  const validId = /^[1-9]\d{0,9}$/.test(draftInstance) && Number.isSafeInteger(id)
  const files = useManagedFiles(validId ? id : null)
  const adopt = useAdoptManagedFile()
  const release = useReleaseManagedFile()
  const error = adopt.error ?? release.error ?? files.error
  const rows = files.data?.items ?? []
  const candidates = batch?.entries.filter(entry => entry.instanceId === id && entry.selected && entry.state === 'confirmed' && batch.sourceCommit && entry.sourceHash) ?? []
  const batchCommit = batch?.sourceCommit ?? ''
  const busy = adopt.isPending || release.isPending

  return (
    <Panel title={t('gitOpsImport.managedTitle')} icon={<FileCheck2 className="size-4" aria-hidden />} bodyClassName="space-y-3"
      actions={<Button size="sm" variant="outline" disabled={files.isFetching || !validId} onClick={() => void files.refetch()}>
        <RefreshCw aria-hidden className={files.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}
      </Button>}>
      <div className="flex flex-wrap items-end gap-3">
        <div className="min-w-32 flex-1 space-y-1.5">
          <Label htmlFor="managed-instance">{t('gitOpsImport.instance')}</Label>
          <Input id="managed-instance" inputMode="numeric" value={draftInstance} aria-invalid={!!draftInstance && !validId}
            onChange={e => setDraftInstance(e.target.value)} placeholder={t('gitOpsImport.instanceHint')} />
        </div>
        {!canReadInstances && <ImportAlert error="FORBIDDEN" />}
      </div>
      {!canWrite && <p className="text-xs text-muted-foreground">{t('gitOpsImport.managedReadOnly')}</p>}
      {error && <ImportAlert error={managedFileErrorCode(error)} />}
      {files.isPending && <p role="status" className="text-sm">{t('common.loading')}</p>}
      {validId && !files.isPending && !rows.length && <EmptyState icon={<FileCheck2 />} title={t('gitOpsImport.managedEmpty')} description={t('gitOpsImport.managedEmptyHint')} />}
      {rows.length > 0 && <ul className="divide-y border-y">
        {rows.map(file => <ManagedRow key={file.id} file={file} canWrite={canWrite} busy={busy} onRelease={setReleasing} />)}
      </ul>}
      {batch && validId && candidates.length > 0 && (
        <div className="space-y-2 border-t pt-3">
          <p className="text-sm font-medium">{t('gitOpsImport.adoptCandidates')}</p>
          <p className="text-xs text-muted-foreground">{t('gitOpsImport.adoptHint')}</p>
          <ul className="divide-y rounded-md border">
            {candidates.map(entry => <li key={entry.id} className="flex flex-wrap items-center justify-between gap-2 p-2 text-xs">
              <div className="min-w-0"><code className="block break-all text-foreground">{entry.targetPath}</code><code className="break-all text-muted-foreground">{entry.repoPath}</code></div>
              {canWrite ? <Button size="sm" disabled={busy || batchCommit.length !== 40} onClick={() => setConfirming({
                id: 0, instanceId: id, path: entry.targetPath, environment: '', repoPath: entry.repoPath, batchId: batch.id, entryId: entry.id,
                sourceId: 1, bindingRevision: 0, sourceCommit: batchCommit, sourceTree: batch.sourceTree, expectedHash: entry.sourceHash, createdBy: 0, createdAt: '',
              })}>{t('gitOpsImport.adopt')}</Button> : <StatusBadge level="neutral" label={t('gitOpsImport.managedReadOnly')} />}
            </li>)}
          </ul>
        </div>
      )}
      {confirming && <DangerConfirm open scope="group" title={t('gitOpsImport.adoptConfirmTitle')} description={t('gitOpsImport.adoptConfirmHint', { path: confirming.path })}
        confirmLabel={t('gitOpsImport.adoptConfirm')} pending={adopt.isPending} onCancel={() => setConfirming(null)} onConfirm={() => adopt.mutate({
          instanceId: confirming.instanceId, batchId: confirming.batchId, entryId: confirming.entryId, sourceCommit: confirming.sourceCommit,
        }, { onSettled: () => setConfirming(null) })} />}
      {releasing && <DangerConfirm open scope="group" title={t('gitOpsImport.releaseConfirmTitle')} description={t('gitOpsImport.releaseConfirmHint', { path: releasing.path })}
        confirmLabel={t('gitOpsImport.releaseConfirm')} pending={release.isPending} onCancel={() => setReleasing(null)} onConfirm={() => release.mutate({ instanceId: releasing.instanceId, id: releasing.id }, { onSettled: () => setReleasing(null) })} />}
    </Panel>
  )
}

function ManagedRow({ file, canWrite, busy, onRelease }: { file: ManagedFile; canWrite: boolean; busy: boolean; onRelease: (file: ManagedFile) => void }) {
  const { t } = useTranslation()
  return <li className="flex flex-wrap items-start justify-between gap-3 py-3">
    <div className="min-w-0 space-y-1 text-xs text-muted-foreground">
      <code className="block break-all text-sm text-foreground">{file.path}</code>
      <code className="block break-all">{file.repoPath}</code>
      <p>{t('gitOpsImport.managedSource')} <code>{file.sourceCommit}</code> · <ImportTime value={file.createdAt} /></p>
      <ImportHash label="SHA-256" value={file.expectedHash} />
    </div>
    {canWrite && <Button size="sm" variant="outline" disabled={busy} onClick={() => onRelease(file)}>{t('gitOpsImport.release')}</Button>}
  </li>
}
