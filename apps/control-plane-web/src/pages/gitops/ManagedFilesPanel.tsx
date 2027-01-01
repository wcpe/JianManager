import { InstancePicker } from '@/components/instances/InstancePicker'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useReleaseAction, type Manifest } from '@/api/gitOpsReleases'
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
import { managedFileErrorCode, managedUpdateUncertain, useAdoptManagedFile, useManagedFiles, useReleaseManagedFile, type ManagedFile } from '@/api/gitOpsManagedFiles'
import { useImportPreview, type ImportEntry } from '@/api/gitOpsImport'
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
  const [params, update] = useSearchParams()
  const draftInstance = params.get('instanceId') ?? (instanceId ? String(instanceId) : '')
  const [keyword, filter] = useState('')
  const navigate = useNavigate()
  const canPublish = usePermissionsStore(s => s.hasPerm('release.read') && s.hasPerm('release.write'))
  const create = useReleaseAction<Manifest>()
  const [building, setBuilding] = useState(false)
  function setDraftInstance(value: string) {
    const query = new URLSearchParams(params)
    if (value) query.set('instanceId', value)
    else query.delete('instanceId')
    filter('')
    setBuilding(false)
    update(query, { replace: true })
  }
  const [confirming, setConfirming] = useState<{
    instanceId: number; path: string; batchId: number; entryId: number
    sourceCommit: string; expectedHash: string; previous?: ManagedFile
  } | null>(null)
  const [releasing, setReleasing] = useState<ManagedFile | null>(null)
  const id = Number(draftInstance)
  const validId = /^[1-9]\d{0,9}$/.test(draftInstance) && id <= 0xffffffff
  const files = useManagedFiles(validId ? id : null)
  const adopt = useAdoptManagedFile()
  const release = useReleaseManagedFile()
  const error = adopt.error ?? release.error ?? files.error ?? batchQuery.error ?? create.error
  const all = files.isError ? [] : files.data?.items ?? []
  const rows = all.filter(file => file.path.toLowerCase().includes(keyword.trim().toLowerCase()))
  const base = all.filter(file => !file.path.startsWith('plugins/'))
  const first = base[0]
  const ready = canPublish && !!first && !files.isFetching && base.every(f => f.instanceId === id &&
    f.environment === first.environment && f.bindingRevision === first.bindingRevision && f.sourceCommit === first.sourceCommit)
  const candidates = batch?.sourceType === 'plugin_git' ? [] : batch?.entries.filter(entry => entry.instanceId === id && entry.selected && entry.state === 'confirmed' && batch.sourceCommit && entry.sourceHash) ?? []
  const batchCommit = batch?.sourceCommit ?? ''
  const busy = adopt.isPending || release.isPending || create.isPending

  function candidateAction(entry: ImportEntry) {
    if (!batch || !canWrite) return <StatusBadge level="neutral" label={t('gitOpsImport.managedReadOnly')} />
    const current = all.find(file => file.instanceId === id && file.path === entry.targetPath)
    const previous = current && current.expectedHash !== entry.sourceHash ? current : undefined
    const canRefresh = !previous || (batch.sourceType === 'instance_git' && batch.state === 'confirmed' &&
      (batch.environment === 'test' || batch.environment === 'dev') && previous.environment === batch.environment &&
      previous.repoPath === entry.repoPath && previous.sourceId === batch.sourceId &&
      previous.bindingRevision === batch.bindingRevision && previous.batchId < batch.id && previous.sourceCommit !== batchCommit)
    return <Button size="sm" disabled={busy || batchCommit.length !== 40 || !files.isSuccess || files.isFetching || !canRefresh}
      onClick={() => setConfirming({ instanceId: id, path: entry.targetPath, batchId: batch.id, entryId: entry.id,
        sourceCommit: batchCommit, expectedHash: entry.sourceHash, previous })}>
      {t(previous ? 'gitOpsImport.refreshBaseline' : 'gitOpsImport.adopt')}
    </Button>
  }

  return (
    <Panel title={t('gitOpsImport.managedTitle')} icon={<FileCheck2 className="size-4" aria-hidden />} bodyClassName="space-y-3"
      actions={<Button size="sm" variant="outline" disabled={files.isFetching || !validId} onClick={() => void files.refetch()}>
        <RefreshCw aria-hidden className={files.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}
      </Button>}>
      <div className="flex flex-wrap items-end gap-3">
        <div className="min-w-40 flex-1 space-y-1.5">
          <Label htmlFor="managed-picker">{t('gitRelease.findInstance')}</Label>
          <InstancePicker id="managed-picker" enabled={canReadInstances} value={validId ? id : null} disabled={busy}
            onChange={value => setDraftInstance(value ? String(value) : '')} placeholder={t('gitRelease.findInstance')} />
        </div>
        <div className="min-w-32 flex-1 space-y-1.5">
          <Label htmlFor="managed-instance">{t('gitOpsImport.instance')}</Label>
          <Input id="managed-instance" inputMode="numeric" disabled={busy} value={draftInstance} aria-invalid={!!draftInstance && !validId}
            onChange={e => setDraftInstance(e.target.value)} placeholder={t('gitOpsImport.instanceHint')} />
        </div>
        {!canReadInstances && <ImportAlert error="FORBIDDEN" />}
      </div>
      {!canWrite && <p className="text-xs text-muted-foreground">{t('gitOpsImport.managedReadOnly')}</p>}
      {managedUpdateUncertain(adopt.error)
        ? <p role="alert" className="text-sm text-warning-ink">{t('gitOpsImport.refreshUncertain')}</p>
        : error && <ImportAlert error={managedFileErrorCode(error)} />}
      {!draftInstance && <EmptyState icon={<FileCheck2 />} title={t('gitRelease.chooseInstance')} description={t('gitRelease.chooseInstanceHint')} />}
      {validId && all.length > 0 && <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
        <Input placeholder={t('gitRelease.findFiles')} aria-label={t('gitRelease.findFiles')} className="min-w-36 flex-1 sm:max-w-sm"
          value={keyword} onChange={e => filter(e.target.value)} />
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" asChild><Link to={'/gitops/drift?instanceId=' + id}>{t('nav.gitDrift')}</Link></Button>
          {ready && <Button size="sm" disabled={busy} onClick={() => setBuilding(true)}>{t('gitRelease.createManifest')}</Button>}
        </div>
      </div>}
      {validId && files.isPending && <p role="status" className="text-sm">{t('common.loading')}</p>}
      {validId && files.isSuccess && !all.length && <EmptyState icon={<FileCheck2 />} title={t('gitOpsImport.managedEmpty')} description={t('gitOpsImport.managedEmptyHint')} />}
      {all.length > 0 && !rows.length && <p className="text-sm text-muted-foreground">{t('gitRelease.empty')}</p>}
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
              {candidateAction(entry)}
            </li>)}
          </ul>
        </div>
      )}
      {building && ready && first && <DangerConfirm open title={t('gitRelease.createManifest')}
        description={t('gitRelease.createHint', { count: base.length, id, env: first.environment, commit: first.sourceCommit.slice(0, 12) })}
        confirmLabel={t('gitRelease.createManifest')} pending={create.isPending} onCancel={() => setBuilding(false)}
        onConfirm={() => create.mutate({ path: 'manifests', body: {
          targetIds: [id], environment: first.environment, sourceCommit: first.sourceCommit, expectedRevision: first.bindingRevision,
        } }, { onSuccess: result => navigate('/gitops/manifests/' + result.id), onSettled: () => setBuilding(false) })} />}
      {confirming && confirming.instanceId === id && confirming.batchId === batch?.id && <DangerConfirm open scope="group"
        title={t(confirming.previous ? 'gitOpsImport.refreshBaseline' : 'gitOpsImport.adoptConfirmTitle')}
        description={confirming.previous ? t('gitOpsImport.refreshBaselineHint', {
          path: confirming.path, id, from: confirming.previous.sourceCommit.slice(0, 12), to: confirming.sourceCommit.slice(0, 12),
          before: confirming.previous.expectedHash.slice(0, 12), after: confirming.expectedHash.slice(0, 12),
        }) : t('gitOpsImport.adoptConfirmHint', { path: confirming.path })}
        confirmLabel={t(confirming.previous ? 'gitOpsImport.confirmBaseline' : 'gitOpsImport.adoptConfirm')}
        pending={adopt.isPending} onCancel={() => setConfirming(null)} onConfirm={() => adopt.mutate(confirming, {
          onSettled: () => setConfirming(null),
        })} />}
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
      <p className="break-all">{t('gitOpsImport.managedSource')} <code>{file.sourceCommit}</code> · <ImportTime value={file.createdAt} /></p>
      <ImportHash label="SHA-256" value={file.expectedHash} />
    </div>
    {canWrite && <Button size="sm" variant="outline" disabled={busy} onClick={() => onRelease(file)}>{t('gitOpsImport.release')}</Button>}
  </li>
}
