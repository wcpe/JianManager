import { Link, useSearchParams } from 'react-router'
import { InstancePicker } from '@/components/instances/InstancePicker'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { GitCompareArrows, RefreshCw, ScanSearch } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { Panel } from '@jianmanager/ui/components/panel'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { importErrorCode, useDriftList, useSampleDrift, type DriftFilters, type DriftItem, type DriftState } from '@/api/gitOpsImport'
import { ImportAlert, ImportHash, ImportTime } from './ImportDetails'
import { driftState, positiveId } from './importChecks'

const STATES = ['unknown', 'mismatch', 'equivalent', 'checked'] as const
const LEVEL = { unknown: 'neutral', mismatch: 'warning', equivalent: 'success', checked: 'success' } as const
const REASONS = new Set([
  'not_sampled', 'stale', 'offline', 'read_failed', 'timeout', 'unsupported', 'cancelled', 'restarted', 'missing',
  'allowlist_violation', 'source_changed', 'invalid_digest', 'invalid_generation', 'invalid_expected_hash',
  'too_large', 'sensitive_path', 'unexpected_content', 'inconsistent', 'hash_mismatch', 'semantic_match',
])

/** 按服务端状态显示上次读数；采样失败后即使回读仍带旧值也不能据此宣布一致。 */
function DriftRow({ row, uncertain }: { row: DriftItem; uncertain: boolean }) {
  const { t } = useTranslation()
  const state = uncertain ? 'unknown' : driftState(row)
  const reason = row.reason && REASONS.has(row.reason) ? row.reason : null
  return (
    <li className="grid gap-2 py-3 text-xs text-muted-foreground md:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)]">
      <div className="min-w-0 space-y-1">
        <code className="block text-sm break-all text-foreground">{row.path}</code>
        <p className="break-all">{row.environment || '—'} · {row.sourceType} <code>{row.sourceRevision}</code></p>
      </div>
      <div className="min-w-0 space-y-1">
        <ImportHash label={t('gitOpsImport.expected')} value={row.expectedHash} />
        <ImportHash label={t('gitOpsImport.actual')} value={row.actualHash} />
      </div>
      <div className="space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <StatusBadge level={LEVEL[state]} label={t(`gitOpsImport.driftState.${state}`)} />
          {reason && <span>{t(`gitOpsImport.reason.${reason}`)}</span>}
        </div>
        <p>{t('gitOpsImport.lastSample')} {row.sampledAt ? <ImportTime value={row.sampledAt} /> : '—'}</p>
      </div>
    </li>
  )
}

export default function DriftPanel() {
  const [params, setParams] = useSearchParams()
  return <DriftResults key={params.toString()} params={params} apply={values => setParams(values)} />
}

function DriftResults({ params, apply }: { params: URLSearchParams; apply: (next: URLSearchParams) => void }) {
  const { t } = useTranslation()
  const selected = STATES.find(s => s === params.get('state'))
  const [instance, setInstance] = useState(params.get('instanceId') ?? '')
  const [environment, setEnvironment] = useState(params.get('environment') ?? '')
  const [state, setState] = useState<DriftState | 'all'>(selected ?? 'all')
  const filters: DriftFilters = { instanceId: positiveId(params.get('instanceId') ?? '') ?? undefined,
    environment: params.get('environment') || undefined, state: selected }
  const [cursors, setCursors] = useState<string[]>([])
  const instanceId = positiveId(instance)
  const query = useDriftList({ ...filters, cursor: cursors.at(-1) })
  const sample = useSampleDrift()
  const busy = sample.isPending || query.isFetching
  const denied = sample.isError && ['UNAUTHORIZED', 'FORBIDDEN'].includes(importErrorCode(sample.error))
  const data = denied || query.isError ? undefined : query.data
  const groups = new Map<number, DriftItem[]>()
  for (const row of data?.items ?? []) {
    const list = groups.get(row.instanceId) ?? []
    list.push(row)
    groups.set(row.instanceId, list)
  }
  const next = data?.nextCursor

  return (
    <Panel title={t('gitOpsImport.drift')} icon={<GitCompareArrows className="size-4" aria-hidden />} bodyClassName="space-y-3"
      actions={<Button size="sm" variant="outline" disabled={busy} onClick={() => { sample.reset(); void query.refetch() }}>
        <RefreshCw className={query.isFetching ? 'motion-safe:animate-spin' : ''} aria-hidden />{t('common.refresh')}
      </Button>}
      footer={<div className="flex w-full flex-wrap items-center justify-end gap-2">
        <Button size="sm" variant="outline" disabled={busy || !cursors.length} onClick={() => setCursors(values => values.slice(0, -1))}>{t('common.prevPage')}</Button>
        <span className="tabular-nums">{t('gitHubSource.page', { page: cursors.length + 1 })}</span>
        <Button size="sm" variant="outline" disabled={busy || !next} onClick={() => { if (next) setCursors(values => [...values, next]) }}>{t('common.nextPage')}</Button>
      </div>}>
      <form className="flex flex-wrap items-end gap-3" onSubmit={event => {
        event.preventDefault()
        if (busy || (instance && !instanceId)) return
        sample.reset()
        setCursors([])
        const next = new URLSearchParams()
        if (instanceId) next.set('instanceId', String(instanceId))
        if (environment.trim()) next.set('environment', environment.trim())
        if (state !== 'all') next.set('state', state)
        apply(next)
      }}>
        <div className="min-w-40 flex-1 space-y-1.5">
          <Label htmlFor="drift-picker">{t('gitRelease.findInstance')}</Label>
          <InstancePicker id="drift-picker" value={instanceId} onChange={value => setInstance(value ? String(value) : '')} allowAll />
        </div>
        <div className="min-w-32 flex-1 space-y-1.5">
          <Label htmlFor="drift-instance">{t('gitOpsImport.instance')}</Label>
          <Input id="drift-instance" inputMode="numeric" placeholder={t('common.all')} value={instance} onChange={e => setInstance(e.target.value)} aria-invalid={!!instance && !instanceId} />
        </div>
        <div className="min-w-32 flex-1 space-y-1.5">
          <Label htmlFor="drift-environment">{t('gitOpsImport.environment')}</Label>
          <Input id="drift-environment" maxLength={128} placeholder={t('common.all')} value={environment} onChange={e => setEnvironment(e.target.value)} />
        </div>
        <div className="min-w-32 flex-1 space-y-1.5">
          <Label htmlFor="drift-state">{t('common.status')}</Label>
          <Select value={state} onValueChange={value => setState(value as typeof state)}>
            <SelectTrigger id="drift-state" className="w-full"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t('common.all')}</SelectItem>
              {STATES.map(s => <SelectItem key={s} value={s}>{t(`gitOpsImport.driftState.${s}`)}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <Button type="submit" disabled={busy || (!!instance && !instanceId)}>{t('gitOpsImport.filter')}</Button>
        {params.size > 0 && <Button type="button" variant="ghost" disabled={busy} onClick={() => apply(new URLSearchParams())}>{t('gitRelease.clear')}</Button>}
      </form>
      <p className="text-xs text-muted-foreground">{t('gitOpsImport.driftHint')}</p>
      {sample.isError && <ImportAlert error={sample.error} />}
      {query.isError && !denied && <ImportAlert error={query.error} />}
      {query.isPending && <p role="status" className="text-sm">{t('common.loading')}</p>}
      {data && groups.size === 0 && <EmptyState icon={<ScanSearch />} title={t('gitOpsImport.noDriftRows')} />}
      {[...groups].map(([id, rows]) => (
        <section key={id}>
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/50 px-3 py-2">
            <Link className="text-sm font-medium text-primary hover:underline" to={'/gitops/managed?instanceId=' + id}>{t('gitOpsImport.instance')} #{id}</Link>
            <Button size="sm" variant="outline" disabled={busy} aria-label={t('gitOpsImport.sampleFor', { id })} onClick={() => sample.mutate(id)}>
              <ScanSearch aria-hidden />{t(sample.isPending && sample.variables === id ? 'gitOpsImport.sampling' : 'gitOpsImport.sample')}
            </Button>
          </div>
          <ul className="divide-y px-3">
            {rows.map(row => <DriftRow key={row.id} row={row} uncertain={sample.isError && sample.variables === id} />)}
          </ul>
        </section>
      ))}
    </Panel>
  )
}
