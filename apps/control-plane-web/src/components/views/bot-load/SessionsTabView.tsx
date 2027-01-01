import { useEffect, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { RefreshCw, Search } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { PaginationBar } from '@jianmanager/ui/components/pagination'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import type { BotStressSession, BotStressSessionListResponse } from '@/api/bots'
import type { SessionsFilterState } from '@/lib/bot-load/bot-load-url-state'
import { useNarrowWorkspace } from '@/lib/hooks/use-narrow-workspace'
import { RunProgress, RunState } from './RunSummary'

export const SESSIONS_TAB_PAGE_SIZE = 20

interface Props {
  data?: BotStressSessionListResponse
  filter: SessionsFilterState
  isLoading: boolean
  isError: boolean
  onRefresh: () => void
  onFilter: (patch: Partial<SessionsFilterState>) => void
  renderActions: (session: BotStressSession) => ReactNode
}

export function SessionsTabView({ data, filter, isLoading, isError, onRefresh, onFilter, renderActions }: Props) {
  const { t } = useTranslation()
  const narrow = useNarrowWorkspace()
  const [q, setQ] = useState(filter.q ?? '')
  const [prevQuery, setPrevQuery] = useState(filter.q)
  if (prevQuery !== filter.q) {
    setPrevQuery(filter.q)
    setQ(filter.q ?? '')
  }
  useEffect(() => {
    if (q.trim() === (filter.q ?? '')) return
    const timer = setTimeout(() => onFilter({ q: q.trim() || undefined }), 300)
    return () => clearTimeout(timer)
  }, [q, filter.q, onFilter])
  const page = filter.page ?? 1
  const total = data?.total ?? 0
  const totalPages = Math.max(1, Math.ceil(total / SESSIONS_TAB_PAGE_SIZE))
  const filtered = !!(filter.q || filter.instanceId || filter.runState || page > 1)

  return <div className="@container/list space-y-3">
    <div className="flex flex-wrap items-center gap-2">
      <div className="relative min-w-40 flex-1">
        <Search className="absolute top-2.5 left-3 size-4 text-muted-foreground" />
        <Input value={q} onChange={e => setQ(e.target.value)} maxLength={128} className="h-9 pl-9"
          placeholder={t('botOps.search')} aria-label={t('botsLoad.searchSessions')} />
      </div>
      <Button size="icon" variant="outline" onClick={onRefresh} aria-label={t('common.refresh')}><RefreshCw className="size-4" /></Button>
      <div className="flex flex-wrap gap-1 max-sm:w-full">
        {['all', 'active', 'waiting', 'failed', 'ended'].map(state => <Button key={state}
          variant={(filter.runState || 'all') === state ? 'secondary' : 'ghost'} size="sm" className="px-2 max-sm:flex-1"
          aria-pressed={(filter.runState || 'all') === state} onClick={() => onFilter({ runState: state === 'all' ? undefined : state })}>
          {t('botOps.' + state)}
        </Button>)}
      </div>
      {filter.instanceId && <Button variant="outline" size="sm" onClick={() => onFilter({ instanceId: undefined })}>{t('bots.instance')} #{filter.instanceId} ×</Button>}
      {filtered && <Button variant="ghost" size="sm" onClick={() => { setQ(''); onFilter({ q: undefined, runState: undefined, instanceId: undefined }) }}>{t('botOps.reset')}</Button>}
    </div>
    {isError && <p className="text-sm text-destructive" role="alert">{t('botsLoad.sessionsLoadFailed')}</p>}
    {isLoading ? <p>{t('common.loading')}</p> : !data?.items.length ? (
      !isError && <p className="rounded-xl border py-10 text-center text-muted-foreground">{t(filtered ? 'botOps.noMatch' : 'botsLoad.sessionsEmpty')}</p>
    ) : (
      <Table className="@max-[760px]/list:block">
        <TableHeader className="bg-muted/50 @max-[760px]/list:hidden">
          <TableRow>
            <TableHead>{t('botOps.session')}</TableHead>
            <TableHead>{t('bots.instance')}</TableHead>
            <TableHead>{t('bots.status')}</TableHead>
            <TableHead>{t('botOps.progress')}</TableHead>
            <TableHead className="text-right">{t('bots.actions')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody className="@max-[760px]/list:block @max-[760px]/list:space-y-3">
          {data.items.map(run => <TableRow key={run.id} className="bg-card @max-[760px]/list:grid @max-[760px]/list:grid-cols-[minmax(0,1fr)_auto] @max-[760px]/list:items-center @max-[760px]/list:rounded-xl @max-[760px]/list:border @max-[760px]/list:p-3 @max-[760px]/list:[&>td]:border-0 @max-[760px]/list:[&>td]:px-0 @max-[760px]/list:[&>td]:py-1">
            <TableCell className="min-w-0">
              <Link className="block max-w-52 truncate font-medium hover:text-primary" to={'/bots/sessions/' + run.id + '?tab=overview'}>{run.name || run.namePrefix}</Link>
              <p className="text-xs text-muted-foreground">#{run.id} {run.name && run.name !== run.namePrefix && <span>{run.namePrefix}</span>}</p>
            </TableCell>
            <TableCell className="@max-[760px]/list:col-span-2">
              <Link className="block max-w-44 truncate text-primary hover:underline" to={'/instances/' + run.instanceId + (narrow ? '?tab=bot' : '?tab=terminal&side=bot')}>{run.instanceName || '#' + run.instanceId}</Link>
            </TableCell>
            <TableCell className="@max-[760px]/list:col-start-2 @max-[760px]/list:row-start-1 @max-[760px]/list:text-right"><RunState run={run} /></TableCell>
            <TableCell className="whitespace-normal @max-[760px]/list:col-span-2"><RunProgress run={run} /></TableCell>
            <TableCell className="@max-[760px]/list:col-span-2">{renderActions(run)}</TableCell>
          </TableRow>)}
        </TableBody>
      </Table>
    )}
    {data && <PaginationBar page={page} totalPages={totalPages} total={total} onChange={next => onFilter({ page: next > 1 ? next : undefined })}
      totalLabel={t('bots.stressSessionCount', { count: total })} pageLabel={t('bots.pageOf', { page, totalPages })}
      prevLabel={t('bots.prevPage')} nextLabel={t('bots.nextPage')} className="text-xs" />}
  </div>
}
