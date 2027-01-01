import { useTranslation } from 'react-i18next'
import { Link, useLocation, useSearchParams } from 'react-router'
import { ChevronLeft, ChevronRight, RefreshCw, Settings2 } from 'lucide-react'
import { useInbox, useInboxAction, type InboxEntry, type InboxView } from '@/api/inbox'
import { Entry, InboxBlank, InboxSettings } from '@/components/views/notifications/Inbox'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { Button } from '@jianmanager/ui/components/button'
import { NativeSelect, NativeSelectOption } from '@jianmanager/ui/components/native-select'
import { Input } from '@jianmanager/ui/components/input'
import { usePermissionsStore } from '@/stores/permissions'
import NotificationCenterPage from './NotificationCenterPage'

function groupUpdates(items: InboxEntry[], now: number) {
  const result: InboxEntry[] = []
  const groups = new Map<string, InboxEntry[]>()
  const members = new Map<string, InboxEntry[]>()
  const today = new Date(now)
  const yesterday = new Date(now)
  yesterday.setDate(yesterday.getDate() - 1)
  const day = (s: string) => new Date(s).toDateString()
  for (const item of items) {
    const key = JSON.stringify([day(item.at), item.environment, item.targets, item.label, item.state, item.mine])
    if (item.kind === 'task' && item.priority === 3 && !item.running && !item.archived) {
      const existing = groups.get(key)
      if (existing) {
        existing.push(item)
        continue
      }
      groups.set(key, [item])
    }
    result.push(item)
  }
  for (const rows of groups.values()) {
    if (rows.length > 1) members.set(rows[0]!.key, rows)
  }
  return { result, members, day: (s: string) => day(s) === today.toDateString() ? 'today' : day(s) === yesterday.toDateString() ? 'yesterday' : 'earlier' }
}

export default function InboxPage() {
  const { t } = useTranslation()
  const path = useLocation().pathname
  const [params, set] = useSearchParams()
  const settings = params.get('settings') === '1'
  const history = usePermissionsStore(s => s.hasPerm('notification.read') || s.hasPerm('alert.read') || s.hasPerm('alert.manage'))
  const pipelines = path === '/pipelines'
  const messages = path === '/notifications'
  const tabs: InboxView[] = pipelines ? ['pipelines', 'active'] : messages ? ['all','unread','updates','archive'] : ['todo','active']
  const selected = tabs.find(k => k === params.get('view')) ?? tabs[0]!
  const showHistory = history && messages && params.get('view') === 'history'
  const filters: Record<string,string | number> = {}
  for (const k of ['instance', 'environment', 'kind', 'priority', 'page', 'key']) if (params.get(k)) filters[k] = params.get(k)!
  const page = Number(filters.page ?? 1)
  const mark = useInboxAction()
  const list = useInbox(selected, filters, !showHistory)
  function patch(k: string, value: string) {
    const next = new URLSearchParams(params)
    if (k !== 'page' && k !== 'settings') next.delete('page')
    if (value) next.set(k, value)
    else next.delete(k)
    set(next)
  }
  const items = list.data?.items ?? []
  const grouped = groupUpdates(items, list.dataUpdatedAt)
  const rows = messages ? grouped.result : items
  const unread = items.filter(i => !i.read && !i.archived)
  if (showHistory) return <><Link className="inline-flex px-5 pt-3 text-sm text-primary" to="/notifications"><ChevronLeft className="size-4" />{t('nav.notifications')}</Link><NotificationCenterPage /></>
  return <PageShell>
    <PageHeader title={t(pipelines ? 'nav.pipelines' : messages ? 'nav.notifications' : 'nav.inbox')}
      description={t(pipelines ? 'inbox.trace' : messages ? 'inbox.scope' : 'inbox.attention')}
      actions={<div className="flex flex-wrap gap-2">
        {history && messages && <Button asChild variant="outline" size="sm"><Link to="/notifications?view=history">{t('inbox.history')}</Link></Button>}
        <Button variant="outline" size="sm" aria-label={t('inbox.prefs')} aria-pressed={settings} onClick={() => patch('settings', settings ? '' : '1')}><Settings2 /></Button>
        <Button variant="outline" size="sm" onClick={() => void list.refetch()} disabled={list.isFetching}><RefreshCw />{t('common.refresh')}</Button>
      </div>} />
    {mark.isError && <div role="alert">{t('inbox.changed')}</div>}
    {settings && list.data && <InboxSettings prefs={list.data.preferences} />}
    <div className="rounded-xl border bg-card">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b px-4">
        {tabs.map(tab => <button key={tab} type="button" className="border-b-2 border-transparent py-3 text-sm font-medium text-muted-foreground aria-pressed:border-primary aria-pressed:text-primary" aria-pressed={selected === tab} onClick={() => patch('view',tab)}>
          {t('inbox.'+tab)} {tab === 'active' ? list.data?.active : tab === 'todo' ? list.data?.pending : null}
        </button>)}
        {messages && !!unread.length && <Button variant="ghost" size="sm" className="ml-auto text-xs" disabled={mark.isPending || list.isFetching} onClick={() => mark.mutate(unread.map(({ key, version }) => ({ key, version, archived: false })))}>{t('inbox.readPage')}</Button>}
        <span className="ml-auto text-xs text-muted-foreground">{t('inbox.count', { count: list.data?.total ?? 0 })}</span>
      </div>
      <div className="grid grid-cols-2 items-end gap-3 p-4 md:grid-cols-[repeat(4,minmax(0,1fr))_auto]">
        {([['kind','source',['delivery','rollback','approval','task','alert','message','config','rolling']],['environment','env',['prod','gateway','dev','test']],['priority','priority',['0','1','2','3']]] as const).map(([key,label,options]) =>
          <label key={key} className="grid gap-1.5 text-xs text-muted-foreground">{t('inbox.' + label)}
            <NativeSelect className="w-full text-foreground" value={params.get(key) ?? ''} onChange={e => patch(key,e.target.value)}>
              <NativeSelectOption value="">{t('common.all')}</NativeSelectOption>
              {options.map(k => <NativeSelectOption key={k} value={k}>{key === 'environment' ? k : key === 'priority' ? t('inbox.levels.' + k) : t('inbox.names.' + k)}</NativeSelectOption>)}
            </NativeSelect>
          </label>)}
        <form key={params.get('instance')} onSubmit={e => { e.preventDefault(); patch('instance',String(new FormData(e.currentTarget).get('instance') ?? '')) }}>
          <label className="grid gap-1.5 text-xs text-muted-foreground">{t('inbox.instance')}
            <div className="flex gap-1"><Input className="min-w-0 text-foreground" placeholder={t('common.all')} inputMode="numeric" name="instance" pattern="[1-9][0-9]{0,9}" defaultValue={params.get('instance') ?? ''} /><Button type="submit" variant="secondary" size="sm">{t('inbox.filters')}</Button></div>
          </label>
        </form>
        <Button size="sm" variant="ghost" onClick={() => set({ view: selected })}>{t('inbox.reset')}</Button>
      </div>
    </div>
    <div className="divide-y overflow-hidden rounded-xl border bg-card">
      {list.isError || !rows.length ? <InboxBlank error={list.isError} loading={list.isPending} view={selected} /> :
        rows.map((item,i) => <div key={item.key}>
          {messages && (!i || grouped.day(item.at) !== grouped.day(rows[i-1]!.at)) && <h3 className="bg-muted/50 px-4 py-2 text-xs font-medium text-muted-foreground">{t('inbox.'+grouped.day(item.at))}</h3>}
          <Entry item={item} pipeline={pipelines} members={messages ? grouped.members.get(item.key) : undefined} />
        </div>)}
    </div>
    {(page > 1 || (list.data?.total ?? 0) > 30) && <div className="flex items-center justify-end gap-3">
      <Button variant="outline" size="sm" disabled={page <= 1} onClick={() => patch('page', String(page-1))}><ChevronLeft />{t('common.prevPage')}</Button>
      <span className="text-xs">{page}</span>
      <Button variant="outline" size="sm" disabled={page*30 >= (list.data?.total ?? 0)} onClick={() => patch('page',String(page+1))}>{t('common.nextPage')}<ChevronRight /></Button>
    </div>}
  </PageShell>
}
