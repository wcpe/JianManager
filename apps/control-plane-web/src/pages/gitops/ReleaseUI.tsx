import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router'
import { RefreshCw, SearchX } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Input } from '@jianmanager/ui/components/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { positiveId } from './importChecks'

export function ReleaseStatus({ state }: { state: string }) {
  const { t } = useTranslation()
  const level = ['verified', 'approved', 'activated'].includes(state) ? 'success'
    : ['invalid', 'failed', 'rejected'].includes(state) ? 'danger'
      : ['paused', 'awaiting_approval', 'pending', 'unverified', 'disk_written_pending_restart'].includes(state) ? 'warning'
        : ['candidate', 'running', 'succeeded'].includes(state) ? 'info' : 'neutral'
  if (state === 'unverified') return <StatusBadge level={level} label={t('gitJar.unconfirmed')} />
  return <StatusBadge level={level} label={state === 'succeeded' ? t('gitRelease.orderFinished') : t([`gitRelease.states.${state}`, 'gitRelease.unknown'])} />
}

export function ReleaseNotice({ loading, error, empty, retry }: {
  loading?: boolean; error?: boolean; empty?: boolean; retry?: () => void
}) {
  const { t } = useTranslation()
  if (error) return <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-md bg-danger-weak px-3 py-2 text-sm text-danger-ink">
    {t('gitRelease.error')}
    {retry && <Button size="sm" variant="outline" onClick={retry}><RefreshCw aria-hidden />{t('common.refresh')}</Button>}
  </div>
  if (loading) return <p role="status" className="py-4 text-sm text-muted-foreground">{t('common.loading')}</p>
  return empty ? <EmptyState icon={<SearchX />} title={t('gitRelease.empty')} description={t('gitRelease.emptyHint')} /> : null
}

export function ReleasePager({ total, name = 'page', size = 20 }: { total: number; name?: string; size?: number }) {
  const { t } = useTranslation()
  const [params, set] = useSearchParams()
  const page = positiveId(params.get(name) ?? '') ?? 1
  const move = (next: number) => {
    const query = new URLSearchParams(params)
    query.set(name, String(next))
    set(query)
  }
  if (total <= size && page === 1) return null
  return <div className="flex flex-wrap items-center justify-end gap-2 text-sm">
    <Button size="sm" variant="outline" disabled={page === 1} onClick={() => move(page - 1)}>{t('common.prevPage')}</Button>
    <span className="tabular-nums">{t('gitHubSource.page', { page })}</span>
    <Button size="sm" variant="outline" disabled={page * size >= total} onClick={() => move(page + 1)}>{t('common.nextPage')}</Button>
  </div>
}

export function ReleaseFilters({ states }: { states: string[] }) {
  const { t } = useTranslation()
  const [params, set] = useSearchParams()
  return <form key={params.toString()} className="flex flex-wrap items-end gap-2" onSubmit={event => {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    const query = new URLSearchParams()
    for (const key of ['environment', 'state']) {
      const value = String(values.get(key) ?? '').trim()
      if (value && !(key === 'state' && value === 'all')) query.set(key, value)
    }
    set(query)
  }}>
    <label className="grid min-w-32 flex-1 gap-1 text-xs text-muted-foreground">
      {t('gitOpsImport.environment')}
      <Input name="environment" className="text-foreground" defaultValue={params.get('environment') ?? ''} maxLength={128} placeholder={t('common.all')} />
    </label>
    <label className="grid min-w-36 flex-1 gap-1 text-xs text-muted-foreground">
      {t('common.status')}
      <Select name="state" defaultValue={params.get('state') || 'all'}>
        <SelectTrigger aria-label={t('common.status')} className="w-full text-foreground"><SelectValue /></SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{t('common.all')}</SelectItem>
          {states.map(state => <SelectItem key={state} value={state}>{t(`gitRelease.states.${state}`)}</SelectItem>)}
        </SelectContent>
      </Select>
    </label>
    <Button type="submit" variant="outline">{t('gitOpsImport.filter')}</Button>
    <Button type="button" variant="ghost" onClick={() => set({})}>{t('gitRelease.clear')}</Button>
  </form>
}

/** Disk readback and process activation are separate facts, including on rollback. */
export function TargetProgress({ states, total }: { states: string[]; total: number }) {
  const { t } = useTranslation()
  const activated = states.filter(state => state === 'activated').length
  const checked = states.filter(state => state === 'readback_ok' || state === 'disk_written_pending_restart').length
  const failed = states.filter(state => state === 'failed').length
  const skipped = states.filter(state => state === 'skipped').length
  const count = states.length
  if (!count) return null
  const percent = (n: number) => `${n / count * 100}%`
  return <div className="space-y-2 text-xs text-muted-foreground" data-testid="delivery-progress">
    <div className="flex flex-wrap justify-between gap-2">
      <span>{count < total && t('gitRelease.pageScope')}{t('gitRelease.checkedCount', { n: activated + checked, total: count })}</span>
      <div className="flex flex-wrap gap-x-4 gap-y-1">
        <span>{t('gitRelease.activationCount', { n: activated })}</span>
        {checked > 0 && <span className="text-warning-ink">{t('gitRelease.noActivationCount', { n: checked })}</span>}
        {failed > 0 && <span className="text-danger-ink">{t('gitOpsDeliveries.failedCount', { count: failed })}</span>}
        {skipped > 0 && <span>{t('gitOpsDeliveries.skippedCount', { count: skipped })}</span>}
      </div>
    </div>
    <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
      <span className="bg-success-ink" style={{ width: percent(activated) }} />
      <span className="bg-warning-ink" style={{ width: percent(checked) }} />
      <span className="bg-danger-ink" style={{ width: percent(failed) }} />
    </div>
  </div>
}
