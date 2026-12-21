import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FolderGit2, ScanSearch } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { RadioGroup, RadioGroupItem } from '@jianmanager/ui/components/radio-group'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { usePermissionsStore } from '@/stores/permissions'
import {
  importErrorCode, useCollectImport, useCollectionAllowlist, useCreateImportPreview, useCurrentImportCommit,
  type ImportSource,
} from '@/api/gitOpsImport'
import { collectionProblem, parseLegacyIds, positiveId, validSegment } from './importChecks'
import { ImportAlert, ImportHash, ImportTime } from './ImportDetails'

/** 来源输入只存在于对话框内，外层只接收服务端生成的批次编号。 */
interface ImportPreviewDialogProps {
  canReadInstances: boolean
  onClose: () => void
  onCreated: (batchId: number) => void
}

export default function ImportPreviewDialog({ canReadInstances, onClose, onCreated }: ImportPreviewDialogProps) {
  const { t } = useTranslation()
  const admin = usePermissionsStore(s => s.isPlatformAdmin)
  const [sourceType, setSourceType] = useState<ImportSource>('flat_git')
  const [file, setFile] = useState('')
  const [layer, setLayer] = useState('')
  const [commit, setCommit] = useState('')
  const [extra, setExtra] = useState('')
  const [environment, setEnvironment] = useState('')
  const [type, setType] = useState('')
  const [instance, setInstance] = useState('')
  const [attach, setAttach] = useState(false)
  const current = useCurrentImportCommit()
  const create = useCreateImportPreview()
  const collect = useCollectImport()
  const instanceId = positiveId(instance)
  const allowlist = useCollectionAllowlist(attach ? instanceId : null)
  const denied = create.isError && importErrorCode(create.error) === 'FORBIDDEN'
  const rules = !allowlist.isError && !denied ? allowlist.data : undefined
  const rulesOk = rules && rules.instanceId === instanceId && rules.revision > 0 && rules.safety?.readOnly && rules.safety.noWriteRPC && rules.safety.contentOmitted
  const snapshot = rulesOk ? collect.data : undefined
  const problem = snapshot && rules ? collectionProblem(snapshot, rules) : null
  const collectionId = problem ? undefined : snapshot?.id
  const flat = sourceType === 'flat_git'
  // 平台只有一个 Git 绑定；旧平台的来源编号是配置文件主键，不是绑定编号。
  const sourceId = flat ? 1 : positiveId(file)
  const revision = flat ? commit.trim() : layer
  const revisionOk = flat ? /^[a-f0-9]{40}$/.test(revision) : !!positiveId(revision)
  const extraIds = parseLegacyIds(extra, flat ? undefined : layer)
  const busy = create.isPending || collect.isPending || current.isPending
  const valid = !busy && sourceId && revisionOk && extraIds && validSegment(environment.trim()) &&
    (!instance || instanceId) && (instanceId || validSegment(type.trim())) && (!attach || (collectionId && !allowlist.isFetching))

  function resetCollection() {
    collect.reset()
    create.reset()
  }

  return (
    <Dialog open onOpenChange={open => { if (!open && !busy) onClose() }}>
      <DialogContent showCloseButton={!busy} className={`${scrollableDialogContentClass} sm:max-w-2xl`}>
        <DialogHeader className="text-left">
          <DialogTitle>{t('gitOpsImport.new')}</DialogTitle>
          <DialogDescription>{t('gitOpsImport.newHint')}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody>
          <form id="import-preview" onSubmit={event => {
            event.preventDefault()
            if (!valid || !sourceId || !extraIds) return
            create.mutate({
              sourceType, sourceId, revision,
              environment: environment.trim() || undefined, type: instanceId ? undefined : type.trim() || undefined,
              instanceId: instanceId ?? undefined, legacyVersionIds: extraIds.length ? extraIds : undefined,
              collectionId: attach ? collectionId : undefined,
            }, { onSuccess: batch => onCreated(batch.id) })
          }}>
            <fieldset className="min-w-0 space-y-4 pb-1" disabled={busy}>
              <RadioGroup aria-label={t('gitOpsImport.source')} className="flex flex-wrap gap-5" value={sourceType} disabled={busy}
                onValueChange={value => { setSourceType(value === 'legacy' ? 'legacy' : 'flat_git'); create.reset(); current.reset() }}>
                <Label htmlFor="import-git"><RadioGroupItem id="import-git" value="flat_git" />{t('gitOpsImport.sourceLabel.git')}</Label>
                {canReadInstances && <Label htmlFor="import-legacy"><RadioGroupItem id="import-legacy" value="legacy" />{t('gitOpsImport.sourceLabel.legacy')}</Label>}
              </RadioGroup>
              {flat ? (
                <div className="space-y-1.5">
                  <Label htmlFor="import-commit">{t('gitHubSource.commit')}</Label>
                  <div className="flex flex-wrap gap-2">
                    <Input id="import-commit" className="min-w-40 flex-1 font-mono" required value={commit} autoComplete="off"
                      placeholder={t('gitOpsImport.commitHint')} aria-invalid={!!commit && !revisionOk}
                      onChange={e => { setCommit(e.target.value); current.reset(); create.reset() }} />
                    {admin && (
                      <Button type="button" variant="outline" disabled={busy} onClick={() => {
                        create.reset()
                        current.mutate(undefined, { onSuccess: setCommit })
                      }}><FolderGit2 aria-hidden />{t('gitOpsImport.currentCommit')}</Button>
                    )}
                  </div>
                  {(current.isError || (current.isSuccess && !current.data)) && <ImportAlert error={current.error ?? 'SOURCE_UNAVAILABLE'} />}
                </div>
              ) : (
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="import-file">{t('gitOpsImport.fileId')}</Label>
                    <Input id="import-file" required inputMode="numeric" value={file} aria-invalid={!!file && !sourceId}
                      onChange={e => { setFile(e.target.value); create.reset() }} />
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="import-layer">{t('gitOpsImport.layerId')}</Label>
                    <Input id="import-layer" required inputMode="numeric" value={layer} aria-invalid={!!layer && !revisionOk}
                      onChange={e => { setLayer(e.target.value); create.reset() }} />
                  </div>
                </div>
              )}
              {canReadInstances && (
                <div className="space-y-1.5">
                  <Label htmlFor="import-extra">{t('gitOpsImport.extra')}</Label>
                  <Input id="import-extra" value={extra} aria-invalid={!extraIds} placeholder={t('gitOpsImport.extraHint')}
                    onChange={e => { setExtra(e.target.value); create.reset() }} />
                  {!extraIds && <p className="text-xs text-danger-ink">{t('gitOpsImport.invalidIds')}</p>}
                </div>
              )}
              <div className="grid gap-3 border-t pt-4 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="import-environment">{t('gitOpsImport.environment')}</Label>
                  <Input id="import-environment" maxLength={128} placeholder="default" value={environment} aria-invalid={!validSegment(environment.trim())}
                    onChange={e => { setEnvironment(e.target.value); create.reset() }} />
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="import-type">{t('gitOpsImport.type')}</Label>
                  <Input id="import-type" maxLength={128} placeholder={t('gitOpsImport.typeHint')} value={instanceId ? '' : type}
                    disabled={!!instanceId} aria-invalid={!instanceId && !validSegment(type.trim())} onChange={e => { setType(e.target.value); create.reset() }} />
                </div>
                {canReadInstances && (
                  <>
                    <div className="space-y-1.5">
                      <Label htmlFor="import-instance">{t('gitOpsImport.instance')}</Label>
                      <Input id="import-instance" inputMode="numeric" value={instance} placeholder={t('gitOpsImport.instanceHint')}
                        aria-invalid={!!instance && !instanceId} onChange={e => { setInstance(e.target.value); resetCollection() }} />
                    </div>
                    <Label htmlFor="import-attach" className="sm:mt-5">
                      <Checkbox id="import-attach" checked={attach} disabled={busy} onCheckedChange={v => { setAttach(v === true); resetCollection() }} />
                      {t('gitOpsImport.attach')}
                    </Label>
                  </>
                )}
              </div>
              {attach && (
                <div className="space-y-2 rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground" aria-live="polite">
                  {!instanceId ? t('gitOpsImport.instanceRequired') : allowlist.isError ? (
                    <><ImportAlert error={allowlist.error} /><Button type="button" variant="outline" size="sm" onClick={() => void allowlist.refetch()}>{t('common.retry')}</Button></>
                  ) : allowlist.isPending ? t('common.loading') : rulesOk ? (
                    <>
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <strong className="text-sm text-foreground">{t('gitOpsImport.allowlist', { revision: rules.revision })}</strong>
                          <Button type="button" variant="ghost" size="sm" disabled={busy || allowlist.isFetching} onClick={() => {
                            resetCollection()
                            void allowlist.refetch()
                          }}>{t('common.refresh')}</Button>
                        </div>
                        <Button size="sm" type="button" variant="outline" disabled={busy || allowlist.isFetching} onClick={() => { create.reset(); collect.mutate(rules) }}>
                          <ScanSearch aria-hidden />{t(collect.isPending ? 'gitOpsImport.collecting' : 'gitOpsImport.collect')}
                        </Button>
                      </div>
                      <div className="flex flex-wrap gap-2">{rules.paths.map(path => <code key={path} className="rounded bg-muted px-2 py-1 break-all">{path}</code>)}</div>
                      {rules.rules.map(rule => <p key={rule}>{rule}</p>)}
                      {collect.isError && <ImportAlert error={collect.error} />}
                      {problem && <ImportAlert error={problem} />}
                      {snapshot && <>
                        <p>{t('gitOpsImport.collection')} <code className="break-all">{snapshot.id}</code></p>
                        {snapshot.snapshots.map((row, i) => (
                          <div key={i} className="flex flex-wrap items-baseline justify-between gap-2 border-t pt-2">
                            <code className="break-all text-foreground">{row.path || '—'}</code>
                            <ImportHash label="SHA-256" value={row.sha256} />
                            <ImportTime value={row.sampledAt} />
                          </div>
                        ))}
                      </>}
                    </>
                  ) : !denied && <ImportAlert error="ALLOWLIST_VIOLATION" />}
                </div>
              )}
            </fieldset>
          </form>
        </ScrollableDialogBody>
        {create.isError && <ImportAlert error={create.error} />}
        <DialogFooter>
          <Button type="button" variant="outline" disabled={busy} onClick={onClose}>{t('common.cancel')}</Button>
          <Button type="submit" form="import-preview" disabled={!valid}>{t(create.isPending ? 'gitOpsImport.preparing' : 'gitOpsImport.generate')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
