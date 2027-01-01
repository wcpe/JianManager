import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import type { ApprovalTicketInfo } from '@/api/approvals'
import { hasJar, validIdentity, validScope } from '@/api/gitOpsJars'
import { usePermissionsStore } from '@/stores/permissions'

export function DeliveryApproval({ row, link }: { row: ApprovalTicketInfo; link?: boolean }) {
  const { t } = useTranslation()
  const read = usePermissionsStore(s => s.hasPerm('release.read'))
  if (row.action !== 'gitops.delivery.apply') return null
  const scope = row.delivery
  if (!validScope(scope) || row.targetType !== 'delivery_batch' || !/^[1-9]\d{0,9}$/.test(row.targetId)) {
    return <p role="alert" className="text-sm text-danger-ink">{t('gitJar.invalidScope')}</p>
  }
  return <div className="min-w-0 space-y-2 rounded-md border p-3 text-sm whitespace-normal" data-testid="approval-delivery-scope">
    <div className="flex flex-wrap justify-between gap-2">
      <strong>{t('gitJar.reviewScope', { batch: row.targetId, manifest: scope.manifestId })}</strong>
      {read && link && <Link className="text-primary hover:underline" to={`/gitops/deliveries/${row.targetId}`}>{t('gitJar.viewBatch')}</Link>}
    </div>
    <p className="break-words">{t('gitJar.targets', { targets: scope.targetIds.map(id => '#' + id).join(', ') })}</p>
    {hasJar(scope) && <>
      {validIdentity(scope) && <p className="break-all font-medium">{scope.plugin} · {scope.version}</p>}
      {validIdentity(scope) && <p className="break-all text-xs text-muted-foreground">JAR SHA-256 <code>{scope.sha256}</code></p>}
      <p className="break-all text-xs text-muted-foreground">{t('gitJar.digest')} <code>{scope.jarLockDigest}</code></p>
      <p className="rounded-md bg-warning-weak p-2 text-warning-ink">{t('gitJar.restart')}</p>
    </>}
  </div>
}
