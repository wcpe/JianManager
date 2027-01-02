import { RuntimeValues } from '@/components/views/notifications/RuntimeValues'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Package, ShieldCheck } from 'lucide-react'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { useReleaseQuery, type Manifest } from '@/api/gitOpsReleases'
import { useCreateGitOpsDelivery, type GitOpsDeliveryBatch } from '@/api/gitOpsDeliveries'
import { hasJar, validIdentity, validLock, type JarOption, type JarHistory, type JarReceipt } from '@/api/gitOpsJars'
import { newUUID } from '@/lib/shared/uuid'
import { ImportHash } from './ImportDetails'
import { WorkspaceDialog } from './WorkspaceUI'

export function RestartConsent({ checked, change, disabled }: {
  checked: boolean; change: (checked: boolean) => void; disabled: boolean
}) {
  const { t } = useTranslation()
  return <label className="flex items-start gap-3 rounded-md bg-warning-weak p-3 text-sm text-warning-ink">
    <Checkbox data-testid="delivery-restart-consent" className="mt-0.5" disabled={disabled}
      checked={checked} onCheckedChange={v => change(v === true)} />
    <span>{t('gitJar.consent')}</span>
  </label>
}

export function HistoryScope({ row, showImpact = true }: { row: JarHistory; showImpact?: boolean }) {
  const { t } = useTranslation()
  if (!hasJar(row)) return null
  return <div className="min-w-0 space-y-2 rounded-md border p-3 text-sm">
    <div className="flex flex-wrap items-center gap-2 font-medium"><Package className="size-4" aria-hidden />
      {t('gitJar.history', { id: row.historyDeliveryId })}</div>
    {validLock(row) && <ImportHash label={t('gitJar.digest')} value={row.jarLockDigest} />}
    {showImpact && <p className="text-warning-ink">{t('gitJar.restart')}</p>}
  </div>
}

export function DeliveryRequest({ row, targets, close, complete, busy, supportsJar }: {
  row: Manifest; targets: number[]; close: () => void; complete: (id: number) => void; busy: boolean; supportsJar: boolean
}) {
  const { t } = useTranslation()
  const submit = useCreateGitOpsDelivery()
  const [selected, setSelected] = useState<JarOption>()
  const [consent, setConsent] = useState(false)
  const [key, setKey] = useState(newUUID)
  const eligible = supportsJar && row.environment === 'test' && targets.length === 1 && !row.artifactLockId.startsWith('instance-config-plugins-')
  const query = useReleaseQuery<{ items: JarOption[] }>(`manifests/${row.id}/jar-options`, undefined, eligible)
  const options = (Array.isArray(query.data?.items) ? query.data.items : []).filter(o =>
    o?.targetId === targets[0] && validLock(o) && validIdentity(o))
  const counts = new Map<string, number>()
  for (const option of options) counts.set(option.jarLockId, (counts.get(option.jarLockId) ?? 0) + 1)
  const unique = options.filter(o => counts.get(o.jarLockId) === 1)
  const active = unique.find(o => o.jarLockId === selected?.jarLockId)
  const changed = !!selected && (!eligible || !query.isSuccess || !active ||
    active.jarLockDigest !== selected.jarLockDigest || active.sha256 !== selected.sha256 ||
    active.plugin !== selected.plugin || active.version !== selected.version)
  const disabled = busy || submit.isPending || submit.isSuccess || (!!selected && (!consent || changed || query.isFetching))
  return <WorkspaceDialog title={t('gitRelease.approval')}
    description={t('gitRelease.approvalHint', { id: row.id, targets: targets.join(', ') })}
    pending={submit.isPending} onClose={close}
    submit={{ label: t('gitRelease.submit'), disabled, onClick: () => {
      if (disabled) return
      const lock = selected ? { jarLockId: selected.jarLockId, jarLockDigest: selected.jarLockDigest } : {}
      submit.mutate({ manifestId: String(row.id), targetIds: targets, mode: 'approval', idempotencyKey: key, ...lock },
        { onSuccess: created => complete(created.id) })
    } }}>
    <ImportHash label={t('gitRelease.digest')} value={row.digest} />
    {eligible && <div className="space-y-2">
      <p className="text-sm font-medium">{t('gitJar.choose')}</p>
      <Select value={selected?.jarLockId ?? 'none'} disabled={submit.isPending}
        onValueChange={value => {
          setSelected(unique.find(o => o.jarLockId === value))
          setConsent(false)
          setKey(newUUID())
          submit.reset()
        }}>
        <SelectTrigger data-testid="delivery-jar-select" className="w-full" aria-label={t('gitJar.choose')}><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="none">{t('gitJar.none')}</SelectItem>
          {unique.map(o => <SelectItem key={o.jarLockId} value={o.jarLockId} data-jar-lock={o.jarLockId}>
            {o.plugin} · {o.version} · {o.sha256.slice(0, 10)}
          </SelectItem>)}
        </SelectContent>
      </Select>
      {query.isError || changed ? <p role="alert" className="text-sm text-danger-ink">{t('gitJar.changed')}</p>
        : query.isFetching ? <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>
          : !unique.length && <p className="text-sm text-muted-foreground">{t('gitJar.empty')}</p>}
    </div>}
    {selected && !changed && <div className="space-y-3">
      <div className="space-y-2 rounded-md border p-3">
        <p className="flex items-center gap-2 break-all text-sm font-medium"><ShieldCheck className="size-4 shrink-0" aria-hidden />
          {selected.plugin} · {selected.version}</p>
        <ImportHash label="JAR SHA-256" value={selected.sha256} />
        <ImportHash label={t('gitJar.digest')} value={selected.jarLockDigest} />
      </div>
      <RestartConsent checked={consent} change={setConsent} disabled={submit.isPending} />
    </div>}
    {submit.isError && <p role="alert" className="text-sm text-danger-ink">{t('gitRelease.error')}</p>}
  </WorkspaceDialog>
}

export function JarRuntime({ batch, receipt }: { batch: GitOpsDeliveryBatch; receipt?: JarReceipt }) {
  const { t } = useTranslation()
  return <div className="min-w-0 space-y-3 rounded-lg border p-3 text-sm">
    <div className="flex flex-wrap items-center gap-2 font-medium">
      <Package className="size-4" aria-hidden />{t('gitJar.scope')}
      {receipt ? <span className="text-success-ink" data-testid="jar-activated">{t('gitJar.active')}</span>
        : <span className="text-warning-ink">{t('gitJar.unconfirmed')}</span>}
    </div>
    {!receipt && validIdentity({ plugin: batch.jarPlugin, version: batch.jarVersion, sha256: batch.jarSha256 }) &&
      <p className="break-all">{t('gitJar.planned')} · {batch.jarPlugin} · {batch.jarVersion}</p>}
    {validLock(batch) && <ImportHash label={t('gitJar.digest')} value={batch.jarLockDigest} />}
    {receipt && <>
      <p className="break-all font-medium">{receipt.plugin} · {receipt.version} · {t('gitOpsImport.instance')} #{receipt.targetId}</p>
      {receipt.runtime && <div data-testid="plugin-runtime" className="space-y-1 break-words text-sm">
        <p className="text-success-ink">{t('gitOpsDeliveries.enabledPlugin')} · {receipt.runtime.plugin} · {receipt.runtime.version}</p>
        {receipt.runtime.observedMax && <p><RuntimeValues {...receipt.runtime} /></p>}
        <p className="text-xs text-muted-foreground">
          {receipt.runtime.processStartedAt && <>{t('gitOpsDeliveries.processStart')} {new Date(receipt.runtime.processStartedAt).toLocaleString()} · </>}
          {t('gitOpsDeliveries.proofTime')} {new Date(receipt.runtime.checkedAt).toLocaleString()}</p>
        <p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.runtimeScope')}</p>
      </div>}
      <div className="grid min-w-0 gap-2 sm:grid-cols-3">
        <ImportHash label={t('gitOpsDeliveries.diskJar')} value={receipt.sha256} />
        <ImportHash label={t('gitJar.configDigest')} value={receipt.configDigest} />
        <ImportHash label={t('gitJar.generation')} value={receipt.generation} />
      </div>
    </>}
  </div>
}
