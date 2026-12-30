import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ChevronRight, GitCompareArrows, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { usePermissionsStore } from '@/stores/permissions'
import { useTopologyNamespaces, useTopologyOverview } from '@/api/topologyOverview'
import type { Placement, TopologyOverview, TopologyRow } from '@/api/topologyOverview'

function PlacementCell({ value, available }: { value?: Placement; available: boolean }) {
  const { t } = useTranslation()
  if (!available) return <span className="text-muted-foreground">{t('topologyCompare.unknown')}</span>
  if (!value) return <span className="text-amber-600">{t('topologyCompare.absent')}</span>
  const placement = value.lobbyClusterId
    ? t('topologyCompare.entry', { id: value.lobbyClusterId })
    : [value.cluster, value.region, value.zone].filter(Boolean).join(' / ')
  return <div className="space-y-1">
    <div>{placement}</div>
    {value.stableId && <div className="font-mono text-xs text-muted-foreground">stableId · {value.stableId}</div>}
    {value.groups?.length ? <div className="text-xs">{t('topologyCompare.groups')} · {value.groups.join(', ')}</div> : null}
    {value.pools?.length ? <div className="text-xs text-muted-foreground">{t('topologyCompare.pools')} · {value.pools.join(', ')}</div> : null}
    {value.state !== 'active' && <span className="text-xs">{value.state}</span>}
  </div>
}

function ConnectionCell({ row, live }: { row: TopologyRow; live: boolean }) {
  const { t } = useTranslation()
  if (row.kind === 'proxy') return <span className="text-muted-foreground">{t('topologyCompare.proxy')}</span>
  return <div className="space-y-1 text-xs">
    <div>JM · {row.registeredBy.join(', ') || '—'}</div>
    <div>Beacon · {live ? row.connectedTo.join(', ') || '—' : t('topologyCompare.unknown')}</div>
  </div>
}

function ComparisonRows({ data }: { data: TopologyOverview }) {
  const { t } = useTranslation()
  const [onlyIssues, setOnlyIssues] = useState(false)
  const [search, setSearch] = useState('')
  const live = data.runtimeState === 'ok'
  const affected = data.rows.filter(row => row.issues.length > 0).length
  const term = search.trim().toLowerCase()
  const matches = data.rows.filter(row =>
    (!onlyIssues || row.issues.length > 0) && [row.instanceRef, row.serverId, row.desired?.zone, ...(row.desired?.groups ?? [])]
      .some(value => value?.toLowerCase().includes(term)),
  )
  return <>
    <div className="flex flex-wrap items-center gap-3 text-xs" data-testid="topology-sources">
      <span>Git · {data.sourceCommit?.slice(0, 10) ?? t('topologyCompare.unknown')}</span>
      <span>Beacon · {data.publishedCommit?.slice(0, 10) ?? '—'} · r{data.revision}</span>
      <StatusBadge level={data.publicationState === 'matched' ? 'success' : 'warning'} label={t(`topologyCompare.publication.${data.publicationState}`)} />
      <span className="text-muted-foreground">{t('topologyCompare.sampled', { time: new Date(data.checkedAt).toLocaleTimeString() })}</span>
    </div>
    {([['Git', data.gitState], ['Beacon', data.beaconState], [t('topologyCompare.live'), data.runtimeState]] as const)
      .filter(([, state]) => state !== 'ok').map(([label, state]) => <p role="status" className="text-sm text-amber-600" key={label}>
        {label} · {t(`topologyCompare.source.${state}`)}
      </p>)}
    {data.scoped && <p className="text-xs text-muted-foreground">{t('topologyCompare.scoped')}</p>}
    <div className="flex flex-wrap items-center gap-3">
      <input type="search" className="h-8 w-full min-w-0 sm:w-72 rounded-md border bg-background px-3 text-sm"
        aria-label={t('topologyCompare.search')} placeholder={t('topologyCompare.search')} value={search} onChange={event => setSearch(event.target.value)} />
      <label className="flex cursor-pointer items-center gap-2 text-xs">
        <input type="checkbox" checked={onlyIssues} onChange={event => setOnlyIssues(event.target.checked)} />
        {t('topologyCompare.differences', { count: affected })}
      </label>
      <span className="ml-auto text-xs tabular-nums text-muted-foreground">{t('topologyCompare.summary', { shown: matches.length, total: data.rows.length })}</span>
    </div>
    <div className="max-h-[60vh] overflow-auto rounded-md border">
      <table className="w-full min-w-[880px] text-left text-sm">
        <thead className="sticky top-0 z-10 bg-muted text-xs text-muted-foreground">
          <tr>{['instance', 'desired', 'published', 'live', 'links', 'result'].map(key =>
            <th className="px-3 py-2 font-medium" key={key}>{t(`topologyCompare.${key}`)}</th>)}</tr>
        </thead>
        <tbody className="divide-y">
          {matches.map(row => <tr key={JSON.stringify([row.instanceId, row.instanceRef, row.serverId])} className="align-top hover:bg-muted/40">
            <td className="space-y-1 p-3">
              <div className="font-medium">{row.instanceRef || '—'}</div>
              <div className="font-mono text-xs text-muted-foreground">{row.serverId || '—'}</div>
              <div className="text-xs">{row.role ?? row.kind} · {row.status ?? '—'}</div>
            </td>
            <td className="p-3"><PlacementCell value={row.desired} available={data.gitState === 'ok'} /></td>
            <td className="p-3"><PlacementCell value={row.published} available={data.beaconState === 'ok'} /></td>
            <td className="space-y-1 p-3">
              <StatusBadge level={row.online === 'online' ? 'success' : row.online === 'unknown' ? 'neutral' : 'warning'} label={t(`topologyCompare.node.${row.online}`)} />
              {row.observedZone && <div className="text-xs">{row.observedZone}</div>}
              {row.identity && <div className="text-xs text-muted-foreground">{t(`topologyCompare.observation.${row.identity}`)}</div>}
            </td>
            <td className="p-3"><ConnectionCell row={row} live={live} /></td>
            <td className="p-3 text-xs">{row.issues.length === 0
              ? t(live && data.gitState === 'ok' && data.beaconState === 'ok' ? 'topologyCompare.clean' : 'topologyCompare.unknown')
              : row.issues.map(code => <div key={code} className="text-amber-600">{t(`topologyCompare.issue.${code}`)}</div>)}</td>
          </tr>)}
          {!matches.length && <tr><td colSpan={6} className="p-6 text-center text-muted-foreground">{t('topologyCompare.empty')}</td></tr>}
        </tbody>
      </table>
    </div>
  </>
}

function ComparisonPanel() {
  const { t } = useTranslation()
  const spaces = useTopologyNamespaces(true)
  const [choice, setChoice] = useState('')
  const namespace = spaces.data?.includes(choice) ? choice : (spaces.data?.[0] ?? '')
  const overview = useTopologyOverview(namespace)
  return <div className="space-y-3 p-3" data-testid="topology-comparison">
    <div className="flex flex-wrap items-center gap-2">
      {spaces.data?.map(ns => <Button key={ns} size="sm" variant={ns === namespace ? 'default' : 'outline'}
        aria-pressed={ns === namespace} onClick={() => setChoice(ns)}>{ns}</Button>)}
      <Button size="sm" variant="outline" className="ml-auto" disabled={overview.isFetching || spaces.isFetching}
        onClick={() => { if (namespace) void overview.refetch(); else void spaces.refetch() }}>
        <RefreshCw className="size-3.5" />{t('topologyCompare.refresh')}
      </Button>
    </div>
    {spaces.isError || overview.isError
      ? <p role="alert" className="text-sm text-destructive">{t('topologyCompare.error')}</p>
      : spaces.isLoading || overview.isFetching
        ? <p role="status" className="text-sm text-muted-foreground">{t('topologyCompare.loading')}</p>
        : overview.data ? <ComparisonRows key={namespace} data={overview.data} /> : <p>{t('topologyCompare.empty')}</p>}
  </div>
}

export default function TopologyComparison() {
  const { t } = useTranslation()
  const allowed = usePermissionsStore(s => s.loaded && s.hasPerm('instance.read') && s.hasPerm('release.read'))
  const [open, setOpen] = useState(false)
  if (!allowed) return null
  return <section className="mb-4 rounded-lg border border-border bg-card">
    <button type="button" data-testid="topology-toggle" className="flex w-full items-center gap-2 p-3 text-left text-sm font-medium hover:bg-muted/40"
      aria-expanded={open} onClick={() => setOpen(v => !v)}>
      <GitCompareArrows className="size-4" />{t('topologyCompare.title')}
      {open ? <ChevronDown className="ml-auto size-4" /> : <ChevronRight className="ml-auto size-4" />}
    </button>
    {open && <ComparisonPanel />}
  </section>
}
