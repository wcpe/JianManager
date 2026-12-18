import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Copy } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import type { CatalogDetail, CatalogEntry, CatalogRegistration } from '@/api/artifactCatalog'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { formatFileSize } from '@/lib/shared/format-file-size'
import { shortSha } from '@/lib/runtime-assets/runtime-assets-view'

const STATE_LEVEL = { registered: 'success', pending: 'warning', unavailable: 'danger' } as const
const KEY_PATTERN = /^[a-z0-9][a-z0-9._-]{0,63}$/
const SHA_PATTERN = /^[0-9a-f]{64}$/i

/** 列表展示前缀，弹窗展示全文。复制始终取原始摘要。 */
function Digest({ sha256, full = false }: { sha256: string; full?: boolean }) {
  const { t } = useTranslation()
  async function copy() {
    if (await copyToClipboard(sha256)) toast.success(t('common.copied'))
    else toast.error(t('common.copyFailedManual'))
  }
  return (
    <div className="flex min-w-0 items-center gap-1">
      <code className="select-all text-xs break-all whitespace-normal" title={sha256}>
        {sha256 ? (full ? sha256 : shortSha(sha256)) : '—'}
      </code>
      {sha256 && <Button type="button" size="icon-xs" variant="ghost" aria-label={t('artifactCatalog.copy')} title={t('artifactCatalog.copy')} onClick={copy}><Copy /></Button>}
    </div>
  )
}

function VersionLabel({ entry }: { entry: CatalogEntry }) {
  const { t } = useTranslation()
  if (!entry.version) return <span className="text-muted-foreground">{t('artifactCatalog.unknown')}</span>
  return entry.id === null
    ? <span className="text-muted-foreground">{t('artifactCatalog.originalVersion', { version: entry.version })}</span>
    : <code>{entry.version}</code>
}

/** 使用资产编号区分重名的历史文件，登记项另按版本记录编号区分。 */
interface CatalogTableProps {
  items: CatalogEntry[]
  onDetails: (entry: CatalogEntry) => void
  onRegister: (entry: CatalogEntry) => void
}

export function CatalogTable({ items, onDetails, onRegister }: CatalogTableProps) {
  const { t } = useTranslation()
  return (
    <Table aria-label={t('artifactCatalog.title')}>
      <TableHeader>
        <TableRow>
          <TableHead>{t('artifactCatalog.asset')}</TableHead>
          <TableHead>{t('artifactCatalog.identity')}</TableHead>
          <TableHead>{t('runtimeAssets.version')}</TableHead>
          <TableHead>{t('common.status')}</TableHead>
          <TableHead>SHA-256</TableHead>
          <TableHead className="text-right">{t('runtimeAssets.size')}</TableHead>
          <TableHead className="text-right" title={t('artifactCatalog.referencesHint')}>{t('artifactCatalog.references')}</TableHead>
          <TableHead className="text-right">{t('common.actions')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {items.map((entry) => {
          const unavailable = entry.state === 'unavailable' || !SHA_PATTERN.test(entry.sha256)
          const state = unavailable ? 'unavailable' : entry.state
          return (
            <TableRow key={`${entry.assetId}-${entry.id}`}>
              <TableCell className="max-w-56 whitespace-normal">
                <div className="font-medium break-all">{entry.assetName || entry.filename || '—'}</div>
                <span className="text-xs text-muted-foreground">{t(`artifactCatalog.types.${entry.type}`)} · #{entry.assetId}</span>
              </TableCell>
              <TableCell className="max-w-44 text-xs break-all whitespace-normal">
                <div>{entry.packageKey || '—'}</div>
                <div className="text-muted-foreground">{entry.sourceKey || '—'}</div>
              </TableCell>
              <TableCell className="max-w-44 break-all whitespace-normal"><VersionLabel entry={entry} /></TableCell>
              <TableCell title={unavailable ? t('artifactCatalog.unavailable') : undefined}>
                <StatusBadge level={STATE_LEVEL[state]} label={t(`artifactCatalog.states.${state}`)} />
              </TableCell>
              <TableCell><Digest sha256={entry.sha256} /></TableCell>
              <TableCell className="text-right tabular-nums">{formatFileSize(entry.size)}</TableCell>
              <TableCell className="text-right tabular-nums">{entry.referenceCount}</TableCell>
              <TableCell>
                <div className="flex items-center justify-end gap-1">
                  <Button size="xs" variant="ghost" onClick={() => onDetails(entry)}>{t('common.details')}</Button>
                  <Button size="xs" variant="outline" disabled={unavailable} onClick={() => onRegister(entry)}>{t('artifactCatalog.register')}</Button>
                </div>
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}

function AssetIdentity({ entry }: { entry: CatalogEntry }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1 rounded-md bg-muted/60 p-3 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-1">
        <span className="font-medium break-all">{entry.assetName || entry.filename || '—'}</span>
        <span className="text-xs text-muted-foreground">{t(`artifactCatalog.types.${entry.type}`)} · #{entry.assetId} · {formatFileSize(entry.size)}</span>
      </div>
      {entry.assetName !== entry.filename && <p className="break-all text-muted-foreground">{entry.filename}</p>}
      {entry.id === null && <VersionLabel entry={entry} />}
      <div className="pt-1 text-xs text-muted-foreground">SHA-256</div>
      <Digest full sha256={entry.sha256} />
    </div>
  )
}

/** 登记时只允许填写逻辑身份，资产类型、编号和摘要均从选中的行取得。 */
interface RegisterDialogProps {
  entry: CatalogEntry
  pending: boolean
  error?: string
  onSubmit: (registration: CatalogRegistration) => void
  onClose: () => void
}

export function RegisterDialog({ entry, pending, error, onSubmit, onClose }: RegisterDialogProps) {
  const { t } = useTranslation()
  const id = useId()
  const [packageKey, setPackageKey] = useState(entry.packageKey)
  const [sourceKey, setSourceKey] = useState(entry.sourceKey)
  const [version, setVersion] = useState(entry.version)
  const versionValid = /^[ -~]{1,128}$/.test(version) && version === version.trim()
  const valid = KEY_PATTERN.test(packageKey) && KEY_PATTERN.test(sourceKey) && versionValid
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending) onClose() }}>
      <DialogContent className={scrollableDialogContentClass} showCloseButton={!pending}>
        <DialogHeader>
          <DialogTitle>{t('artifactCatalog.register')}</DialogTitle>
          <DialogDescription>{t('artifactCatalog.registerHint')}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody className="space-y-4">
          <AssetIdentity entry={entry} />
          <form id={id} className="space-y-3" onSubmit={(event) => {
            event.preventDefault()
            if (!valid || pending) return
            onSubmit({ assetId: entry.assetId, type: entry.type, sha256: entry.sha256.toLowerCase(), packageKey, sourceKey, version })
          }}>
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="space-y-1 text-sm font-medium">
                <span>{t('artifactCatalog.packageKey')}</span>
                <Input required disabled={pending} value={packageKey} onChange={(e) => setPackageKey(e.target.value)}
                  aria-invalid={!!packageKey && !KEY_PATTERN.test(packageKey)} aria-describedby={`${id}-keys`} autoCapitalize="none" spellCheck={false} />
              </label>
              <label className="space-y-1 text-sm font-medium">
                <span>{t('artifactCatalog.sourceKey')}</span>
                <Input required disabled={pending} value={sourceKey} onChange={(e) => setSourceKey(e.target.value)}
                  aria-invalid={!!sourceKey && !KEY_PATTERN.test(sourceKey)} aria-describedby={`${id}-keys`} autoCapitalize="none" spellCheck={false} />
              </label>
            </div>
            <p id={`${id}-keys`} className="text-xs text-muted-foreground">{t('artifactCatalog.keyHint')}</p>
            <label className="block space-y-1 text-sm font-medium">
              <span>{t('runtimeAssets.version')}</span>
              <Input required disabled={pending} value={version} onChange={(e) => setVersion(e.target.value)}
                aria-invalid={!!version && !versionValid} aria-describedby={`${id}-version`} autoCapitalize="none" spellCheck={false} />
            </label>
            <p id={`${id}-version`} className="text-xs text-muted-foreground">{t('artifactCatalog.versionHint')}</p>
          </form>
          {error && <p role="alert" className="text-sm text-danger-ink">{error}</p>}
        </ScrollableDialogBody>
        <DialogFooter>
          <Button variant="outline" disabled={pending} onClick={onClose}>{t('common.cancel')}</Button>
          <Button type="submit" form={id} disabled={!valid || pending}>{pending ? t('common.saving') : t('artifactCatalog.confirm')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** 资产详情的引用数来自不同渠道，不能相加推算实例总数。 */
interface CatalogDetailDialogProps {
  entry: CatalogEntry
  detail?: CatalogDetail
  error?: string
  onRetry: () => void
  onClose: () => void
}

export function CatalogDetailDialog({ entry, detail, error, onRetry, onClose }: CatalogDetailDialogProps) {
  const { t, i18n } = useTranslation()
  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`}>
        <DialogHeader className="gap-0.5">
          <DialogTitle>{t('artifactCatalog.detail')}</DialogTitle>
          <DialogDescription>{t('artifactCatalog.referencesHint')}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody className="space-y-4">
          <AssetIdentity entry={entry} />
          {(entry.state === 'unavailable' || !SHA_PATTERN.test(entry.sha256)) && <p className="text-sm text-danger-ink">{t('artifactCatalog.unavailable')}</p>}
          {error ? (
            <div role="alert" className="flex items-center gap-2 text-sm text-danger-ink">
              {error}<Button variant="outline" size="sm" onClick={onRetry}>{t('common.retry')}</Button>
            </div>
          ) : !detail ? <p role="status">{t('common.loading')}</p> : (
            <>
              <dl className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                {(['legacyRefCount', 'currentBindings', 'rollbackBindings', 'catalogVersions'] as const).map((key) => (
                  <div key={key}>
                    <dt className="text-xs text-muted-foreground">{t(`artifactCatalog.referenceLabels.${key}`)}</dt>
                    <dd className="text-base font-semibold tabular-nums">{detail.references[key]}</dd>
                  </div>
                ))}
              </dl>
              {detail.versions.length === 0 ? (
                <p className="text-sm text-muted-foreground">{t('artifactCatalog.noVersions')}</p>
              ) : (
                <section className="space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-1">
                    <h3 className="text-sm font-medium">{t('artifactCatalog.versions')}</h3>
                    <span className="text-xs text-muted-foreground">{t('artifactCatalog.method')}</span>
                  </div>
                  <ul className="divide-y rounded-md border px-3">
                    {detail.versions.map((record) => (
                      <li key={record.id} className="space-y-1 py-2 text-sm">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <code className="break-all">{record.version}</code>
                          <StatusBadge level={STATE_LEVEL[record.state]} label={t(`artifactCatalog.states.${record.state}`)} />
                        </div>
                        <p className="break-all">{record.packageKey} · {record.sourceKey}</p>
                        <p className="text-xs text-muted-foreground">#{record.id} · {t('artifactCatalog.registeredAt')} {new Date(record.createdAt).toLocaleString(i18n.language)}</p>
                        {record.sha256 !== entry.sha256 && <Digest full sha256={record.sha256} />}
                      </li>
                    ))}
                  </ul>
                </section>
              )}
            </>
          )}
        </ScrollableDialogBody>
        <DialogFooter><Button variant="outline" onClick={onClose}>{t('common.close')}</Button></DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
