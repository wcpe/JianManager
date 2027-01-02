import { useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, ArrowRight, CircleCheck, CircleDashed, CircleX, ClipboardCheck, FileCheck2, History, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import { useReleaseAction, useReleaseQuery, type Manifest, type ManifestItem, type ReleaseList } from '@/api/gitOpsReleases'
import { DeliveryRequest } from './gitops/JarRelease'
import { usePermissionsStore } from '@/stores/permissions'
import { ImportHash, ImportTime } from './gitops/ImportDetails'
import { positiveId } from './gitops/importChecks'
import { ReleaseFilters, ReleaseNotice, ReleasePager, ReleaseStatus } from './gitops/ReleaseUI'

function ManifestIcon({ state }: { state: string }) {
  const [Icon, color] = state === 'verified' ? [CircleCheck, 'bg-success-weak text-success-ink'] as const
    : state === 'invalid' ? [CircleX, 'bg-danger-weak text-danger-ink'] as const
      : state === 'superseded' ? [History, 'bg-muted text-muted-foreground'] as const
        : [CircleDashed, 'bg-warning-weak text-warning-ink'] as const
  return <span className={'grid size-8 shrink-0 place-items-center rounded-lg ' + color}><Icon aria-hidden className="size-4" /></span>
}

function ManifestList() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const page = positiveId(params.get('page') ?? '') ?? 1
  const query = useReleaseQuery<ReleaseList<Manifest>>('manifests', {
    environment: params.get('environment') || undefined, state: params.get('state') || undefined, page, pageSize: 20,
  })
  const rows = query.isError ? [] : query.data?.items ?? []
  return <PageShell>
    <PageHeader title={t('nav.gitManifests')} description={t('gitRelease.manifestHint')} count={query.data?.total}
      actions={<Button size="sm" variant="outline" disabled={query.isFetching} onClick={() => void query.refetch()}>
        <RefreshCw aria-hidden />{t('common.refresh')}</Button>} />
    <Panel bodyClassName="space-y-4">
      <ReleaseFilters states={['candidate', 'verified', 'invalid', 'superseded']} />
      <ReleaseNotice loading={query.isPending} error={query.isError} empty={!rows.length} />
      {rows.length > 0 && <div className="hidden items-center gap-3 border-b px-2 pb-2 text-xs font-medium text-muted-foreground md:flex" aria-hidden>
        <span className="size-8" />
        <div className="grid flex-1 grid-cols-[1.2fr_1fr_1fr] gap-1">
          <span>{t('gitRelease.envAndId')}</span><span>{t('gitRelease.commit')}</span><span>{t('gitOpsDeliveries.createdAt')}</span>
        </div>
        <span className="w-24">{t('common.status')}</span>
      </div>}
      <ul className="divide-y">{rows.map(row => <li key={row.id}>
        <Link to={`/gitops/manifests/${row.id}?${params}`} className="group flex items-center gap-3 rounded-md px-2 py-3 hover:bg-muted/60">
          <ManifestIcon state={row.state} />
          <span className="grid min-w-0 flex-1 items-center gap-1 text-sm md:grid-cols-[1.2fr_1fr_1fr]">
            <strong className="break-all">#{row.id} · {row.environment}</strong>
            <span className="break-all text-xs"><span className="text-muted-foreground md:hidden">{t('gitRelease.commit')} </span><code>{row.sourceCommit.slice(0, 12)}</code></span>
            <span className="text-xs text-muted-foreground"><span className="md:hidden">{t('gitOpsDeliveries.createdAt')} </span><ImportTime value={row.createdAt} /></span>
          </span>
          <span className="flex shrink-0 items-center justify-between gap-2 md:w-24"><ReleaseStatus state={row.state} /><ArrowRight className="size-4 text-muted-foreground group-hover:text-primary" /></span>
        </Link>
      </li>)}</ul>
      <ReleasePager total={query.data?.total ?? 0} />
    </Panel>
  </PageShell>
}

function ManifestDetail({ id }: { id: number }) {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const scope = params.get('environment')
  const canPublish = usePermissionsStore(s => s.hasPerm('release.write'))
  const canRollback = usePermissionsStore(s => s.hasPerm('release.rollback'))
  const manifest = useReleaseQuery<Manifest>(`manifests/${id}`)
  const items = useReleaseQuery<ReleaseList<ManifestItem>>(`manifests/${id}/items`)
  const verify = useReleaseAction<{ manifestId: number; state: string; reasons?: { code: string }[] }>()
  const [filter, setFilter] = useState('')
  const [confirm, setConfirm] = useState(false)
  const row = manifest.data
  const rows = items.data?.items ?? []
  const targets = [...new Set(rows.map(i => i.targetId).filter(n => n > 0))]
  const busy = items.isFetching || manifest.isFetching || verify.isPending
  const valid = row?.state === 'verified' && !verify.isError && (!verify.data || (verify.data.manifestId === id && verify.data.state === 'verified'))
  const canRequest = canPublish && valid && row?.artifactLockId.startsWith('instance-config-') &&
    !items.isError && rows.length > 0 && rows.length === items.data?.total && rows.every(i => i.kind === 'config' && i.targetId > 0)
  const matches = rows.filter(i => [i.path, i.kind, String(i.targetId)].some(value => value.toLowerCase().includes(filter.trim().toLowerCase())))
  const reload = () => { void items.refetch(); void manifest.refetch() }
  return <PageShell>
    <PageHeader title={t('gitRelease.manifestId', { id })} description={t('gitRelease.manifestDetail')}
      actions={<Button asChild variant="outline" size="sm"><Link to={`/gitops/manifests?${params}`}><ArrowLeft aria-hidden />{t('nav.gitManifests')}</Link></Button>} />
    {manifest.isError || !row || row.id !== id || (scope && scope !== row.environment)
      ? <ReleaseNotice loading={manifest.isPending} error={!manifest.isPending} retry={reload} />
      : <>
        <Panel bodyClassName="space-y-4">
          <div className="flex flex-wrap items-center gap-2">
            <strong className="break-all">{row.environment}</strong><ReleaseStatus state={row.state} />
            <span className="text-sm text-muted-foreground">{t('gitRelease.revision', { n: row.revision })}</span>
            <div className="ml-auto flex flex-wrap gap-2">
              <Button size="sm" variant="outline" disabled={busy} onClick={reload}><RefreshCw aria-hidden />{t('common.refresh')}</Button>
              {row.state !== 'superseded' && <Button size="sm" variant="outline" disabled={busy}
                onClick={() => verify.mutate({ path: `manifests/${id}/verify` })}><FileCheck2 aria-hidden />{t('gitRelease.verify')}</Button>}
              {canRequest && <Button size="sm" disabled={busy} onClick={() => setConfirm(true)}><ClipboardCheck aria-hidden />{t('gitRelease.approval')}</Button>}
            </div>
          </div>
          <div className="grid gap-3 border-y py-3 sm:grid-cols-2 lg:grid-cols-3">
            <ImportHash label={t('gitHubSource.commit')} value={row.sourceCommit} />
            <ImportHash label={t('gitHubSource.tree')} value={row.sourceTree} />
            <ImportHash label={t('gitRelease.digest')} value={row.digest} />
          </div>
          <ReleaseNotice error={verify.isError} loading={verify.isPending} />
          {verify.data && <p role="status" className="text-sm">{verify.data.state === 'verified' && verify.data.manifestId === id
            ? t('gitRelease.verified') : t('gitRelease.invalid')}</p>}
          <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
            <span className="text-muted-foreground">{t('gitRelease.targetCount', { n: targets.length })}</span>
            <div className="flex flex-wrap gap-3">
              <Link className="text-primary hover:underline" to={`/gitops/deliveries?manifestId=${id}`}>{t('gitRelease.viewDeliveries')}</Link>
              {canRollback && <Link className="text-primary hover:underline" to={`/gitops/rollback?environment=${encodeURIComponent(row.environment)}`}>{t('nav.gitRollback')}</Link>}
            </div>
          </div>
        </Panel>
        <Panel title={t('gitRelease.items')} wrapActions actions={<Input className="w-full sm:max-w-72" value={filter}
          onChange={event => setFilter(event.target.value)} aria-label={t('gitRelease.findItem')} placeholder={t('gitRelease.findItem')} />}>
          <ReleaseNotice loading={items.isPending} error={items.isError} empty={!matches.length} retry={reload} />
          {!items.isError && <ul className="divide-y">{matches.map(item => <li key={item.id} className="grid items-center gap-2 py-3 text-sm md:grid-cols-[7rem_1fr_auto]">
            <span className="text-muted-foreground">{item.targetId ? '#' + item.targetId : t('gitOpsImport.environment')}</span>
            <div className="min-w-0"><code className="break-all">{item.path}</code><p className="text-xs text-muted-foreground">{item.kind}</p></div>
            <ImportHash label="SHA-256" value={item.digest} />
          </li>)}</ul>}
        </Panel>
        {confirm && canRequest && <DeliveryRequest key={row.digest} row={row} targets={targets} busy={busy}
          supportsJar={(rows.length === 1 && rows[0]?.path === 'velocity.toml') ||
            (rows.some(i => i.path === 'server.properties') && rows.every(i =>
              ['server.properties', 'config/paper-global.yml', 'config/paper-world-defaults.yml'].includes(i.path)))}
          close={() => setConfirm(false)} complete={batch => { setConfirm(false); navigate('/gitops/deliveries/' + batch) }} />}
      </>}
  </PageShell>
}

export default function GitOpsManifestsPage() {
  const { t } = useTranslation()
  const { id } = useParams()
  const loaded = usePermissionsStore(s => s.loaded)
  const canRead = usePermissionsStore(s => s.hasPerm('release.read') && s.hasPerm('instance.read'))
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!canRead) return <p role="alert">{t('gitOpsDeliveries.denied')}</p>
  if (!id) return <ManifestList />
  const selected = positiveId(id)
  return selected ? <ManifestDetail key={selected} id={selected} /> : <ReleaseNotice error />
}
