import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowUpRight, Box, Copy, Puzzle } from 'lucide-react'
import { Link } from 'react-router'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import { usePermissionsStore } from '@/stores/permissions'
import { useDistributeArtifact } from '@/api/artifactCatalog'
import { CacheDistribution, RuntimeCheck } from './ArtifactActions'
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
    <Table aria-label={t('artifactCatalog.title')} appearance="refined" className="max-md:block">
      <TableHeader className="max-md:sr-only">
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
      <TableBody className="max-md:block">
        {items.map((entry) => {
          const unavailable = entry.state === 'unavailable' || !SHA_PATTERN.test(entry.sha256)
          const state = unavailable ? 'unavailable' : entry.state
          const Icon = entry.type === 'plugin' ? Puzzle : Box
          return (
            <TableRow className="max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:items-center max-md:gap-x-2 max-md:border-b max-md:p-3 max-md:last:border-0 max-md:[&>td]:border-0 max-md:[&>td]:p-0" key={`${entry.assetId}-${entry.id}`}>
              <TableCell className="min-w-0 whitespace-normal md:max-w-56">
                <div className="flex items-center gap-2.5">
                  <span className="hidden size-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary lg:flex"><Icon className="size-4" /></span>
                  <div className="min-w-0">
                    <button type="button" onClick={() => onDetails(entry)}
                      className="cursor-pointer text-left font-medium break-all underline-offset-4 hover:text-primary hover:underline focus-visible:underline">
                      {entry.assetName || entry.filename || '—'}
                    </button>
                    <div className="text-xs text-muted-foreground">{t(`artifactCatalog.types.${entry.type}`)} · #{entry.assetId}</div>
                  </div>
                </div>
              </TableCell>
              <TableCell className="min-w-0 text-xs break-all whitespace-normal max-md:col-span-2 max-md:row-start-3 md:max-w-36">
                {entry.packageKey
                  ? <div>{entry.packageKey}<span className="text-muted-foreground max-md:before:content-['·'] max-md:before:mx-1 md:block">{entry.sourceKey}</span></div>
                  : <span className="hidden text-muted-foreground md:inline">—</span>}
              </TableCell>
              <TableCell className="min-w-0 break-all whitespace-normal max-md:col-span-2 max-md:row-start-2 max-md:mt-2 md:max-w-36">
                <VersionLabel entry={entry} />
                {entry.id !== null && <span className="ml-1 text-xs text-muted-foreground">#{entry.id}</span>}
              </TableCell>
              <TableCell className="max-md:col-start-2 max-md:row-start-1 max-md:text-right" title={unavailable ? t('artifactCatalog.unavailable') : undefined}>
                <StatusBadge level={STATE_LEVEL[state]} label={t(`artifactCatalog.states.${state}`)} />
              </TableCell>
              <TableCell className="max-md:col-span-2 max-md:row-start-4"><Digest sha256={entry.sha256} /></TableCell>
              <TableCell className="text-right text-xs tabular-nums max-md:row-start-5 max-md:text-left">{formatFileSize(entry.size)}</TableCell>
              <TableCell className="text-right tabular-nums max-md:row-start-5"><span className="mr-1 text-xs text-muted-foreground md:hidden">{t('artifactCatalog.references')}</span>{entry.referenceCount}</TableCell>
              <TableCell className="max-md:col-span-2 max-md:mt-2">
                <div className="flex justify-end gap-1 max-md:[&>button]:flex-1">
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
  const canRelease = usePermissionsStore(s => s.hasPerm('release.read'))
  const canInspect = usePermissionsStore(s => s.hasPerm('instance.read') && s.hasPerm('monitor.read'))
  const admin = usePermissionsStore(s => s.isPlatformAdmin)
  const distribution = useDistributeArtifact()
  const pending = distribution.isPending
  const record = detail?.versions.find(v => v.id === entry.id && v.assetId === entry.assetId
    && v.packageKey === entry.packageKey && v.sourceKey === entry.sourceKey
    && v.type === entry.type && v.version === entry.version && v.sha256 === entry.sha256)
  const canCache = admin && !error && entry.state === 'registered' && record?.state === 'registered'
    && !!record.id && record.size === entry.size && SHA_PATTERN.test(entry.sha256)
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !pending) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`} showCloseButton={!pending}>
        <DialogHeader className="gap-1">
          <DialogTitle>{t('artifactCatalog.detail')}</DialogTitle>
          <DialogDescription className="break-all">{entry.id !== null
            ? t('artifactCatalog.ops.selected', { version: entry.version, id: entry.id })
            : t(`artifactCatalog.states.${entry.state}`)}</DialogDescription>
        </DialogHeader>
        <ScrollableDialogBody className="space-y-4">
          <AssetIdentity entry={entry} />
          {(entry.state === 'unavailable' || !SHA_PATTERN.test(entry.sha256)) && <p className="text-sm text-danger-ink">{t('artifactCatalog.unavailable')}</p>}
          {error ? (
            <div role="alert" className="flex items-center gap-2 text-sm text-danger-ink">
              {error}<Button variant="outline" size="sm" onClick={onRetry}>{t('common.retry')}</Button>
            </div>
          ) : !detail ? <p role="status">{t('common.loading')}</p> : (
            <Tabs defaultValue="overview" className="min-w-0 gap-4">
              <TabsList variant="line" className="w-full justify-start border-b max-sm:[&>button]:px-1 max-sm:[&>button]:text-xs">
                <TabsTrigger value="overview" disabled={pending}>{t('artifactCatalog.ops.overview')}</TabsTrigger>
                {admin && <TabsTrigger value="cache">{t('artifactCatalog.ops.cache')}</TabsTrigger>}
                {entry.type === 'plugin' && canInspect && <TabsTrigger value="runtime" disabled={pending}>{t('artifactCatalog.ops.runtime')}</TabsTrigger>}
              </TabsList>
              <TabsContent value="overview" className="space-y-4">
                <dl className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                  {(['legacyRefCount', 'currentBindings', 'rollbackBindings', 'catalogVersions'] as const).map((key) => (
                    <div key={key}>
                      <dt className="text-xs text-muted-foreground">{t(`artifactCatalog.referenceLabels.${key}`)}</dt>
                      <dd className="text-base font-semibold tabular-nums">{detail.references[key]}</dd>
                    </div>
                  ))}
                </dl>
                <p className="text-xs leading-relaxed text-muted-foreground">{t('artifactCatalog.referencesHint')}</p>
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
              </TabsContent>
              {admin && <TabsContent value="cache">
                {canCache ? <CacheDistribution entry={record} distribution={distribution} />
                  : <p className="text-sm text-muted-foreground">{t('artifactCatalog.ops.registrationNeeded')}</p>}
              </TabsContent>}
              {entry.type === 'plugin' && canInspect && <TabsContent value="runtime"><RuntimeCheck entry={entry} /></TabsContent>}
            </Tabs>
          )}
        </ScrollableDialogBody>
        <DialogFooter className="sm:justify-between">
          {canRelease && !pending && <Button asChild variant="ghost"><Link to="/gitops/manifests">
            {t('artifactCatalog.ops.manifests')}<ArrowUpRight />
          </Link></Button>}
          <Button variant="outline" disabled={pending} onClick={onClose}>{t('common.close')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
