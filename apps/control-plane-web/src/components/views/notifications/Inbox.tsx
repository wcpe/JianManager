import { RuntimeValues } from './RuntimeValues'
import { useEffect, useState } from 'react'
import { useAuthStore } from '@/stores/auth'
import { claimInboxSignal, inboxPath } from '@/lib/console/inbox-signal'
import { usePermissionsStore } from '@/stores/permissions'
import { toast } from 'sonner'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { AlertTriangle, Archive, ArchiveRestore, ArrowRight, Bell, Check, ChevronDown, CircleCheck, CircleDot, Clock3, GitBranch, Inbox, ListChecks, LoaderCircle, Settings2, ShieldCheck, X } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@jianmanager/ui/components/sheet'
import { Progress } from '@jianmanager/ui/components/progress'
import { useInbox, useInboxAction, type InboxView, type InboxEntry, type InboxPreferences, type InboxPage } from '@/api/inbox'
import { TASK_KIND_LABEL_KEYS } from '@/lib/tasks/task-status'
import { formatRelativeTime } from '@/lib/console/attention'

const style = ['bg-danger-weak text-danger-ink', 'bg-warning-weak text-warning-ink', 'bg-primary/10 text-primary', 'bg-muted text-muted-foreground']
const icons: Record<string, typeof Inbox> = { alert: AlertTriangle, task: ListChecks, rollback: GitBranch, delivery: GitBranch, approval: ShieldCheck }
function useEntryText() {
  const { t } = useTranslation()
  return {
    title: (name: string) => t([`inbox.names.${name}`, TASK_KIND_LABEL_KEYS[name] ?? 'inbox.names.task']),
    status: (state: string) => t([`inbox.states.${state}`, 'inbox.unknown']),
  }
}

export function Entry({ item: source, members, compact, pipeline, close }: { item: InboxEntry; members?: InboxEntry[]; compact?: boolean; pipeline?: boolean; close?: () => void }) {
  const item = members ? {
    ...source,
    count: members.length,
    read: members.every(row => row.read),
    steps: members.map(({ label, state, at, href }) => ({ label, state, at, href, target: undefined })),
  } : source
  const { t, i18n } = useTranslation()
  const { title, status } = useEntryText()
  const [expanded, setExpanded] = useState(() => pipeline && item.kind === 'rollback' && item.href === '/pipelines?key=' + item.key)
  const mark = useInboxAction()
  const Icon = icons[item.kind] ?? Bell
  const review = !item.mine && item.priority === 1 && (item.href.startsWith('/approvals') || item.state === 'awaiting_approval' || item.state === 'review')
  const go = inboxPath(item.href) ?? '/inbox'
  const time = (date: string) => new Date(date).toLocaleTimeString(i18n.language, { hour: '2-digit', minute: '2-digit', second: '2-digit' })
  const id = item.key.split('-').at(-1)
  const steps = [...item.steps ?? []].sort((a,b) => {
    const queued = (s: string) => ['pending', 'not_started'].includes(s) && item.kind === 'delivery' ? 1 : 0
    return queued(a.state) - queued(b.state) || Date.parse(a.at) - Date.parse(b.at)
  })
  const path = ['prepare', 'apply', 'readback', 'activate'].flatMap(label => {
    const group = steps.filter(s => s.label === label)
    if (!group.length) return []
    const state = ['failed', 'unconfirmed', 'running', 'pending', 'not_started', 'skipped'].find(st => group.some(s => s.state === st))
      ?? (group.every(s => s.state === 'succeeded') ? 'succeeded' : 'unconfirmed')
    return [{ label, state }]
  })
  const duration = Math.max(0, Math.round((Date.parse(item.at) - Date.parse(item.started)) / 1000))
  const action = (archived: boolean) => mark.mutate(members
    ? members.map(({ key, version }) => ({ key, version, archived }))
    : { key: item.key, version: item.version, archived })
  return <article className="group min-w-0 bg-card px-4 py-3" data-entry={item.key}>
    <div className="flex flex-wrap items-center gap-3">
      <span className={cn('grid size-8 shrink-0 place-items-center rounded-lg', style[item.priority])}><Icon className="size-4" aria-hidden /></span>
      <div className="min-w-36 flex-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <Link className="text-sm font-semibold hover:text-primary hover:underline" to={go} onClick={close}>
            {title(item.label)} {id && /^\d{1,9}$/.test(id) && <span className="font-normal text-muted-foreground">#{id}</span>}
          </Link>
          {item.priority <= 1 && <span className={cn('rounded px-1.5 py-0.5 text-xs font-medium', style[item.priority])}>{t(`inbox.levels.${item.priority}`)}</span>}
          {!item.read && !pipeline && item.priority >= 2 && <span className="size-1.5 rounded-full bg-primary" aria-label={t('notificationCenter.unread')} />}
        </div>
        <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
          {item.environment && <span className="font-medium uppercase">{item.environment}</span>}
          {item.targets?.length ? <span>{t('inbox.instance')} {item.targets.slice(0, 3).join(', ')}{item.targets.length > 3 && ' +' + (item.targets.length - 3)}</span> : null}
          {item.mine && <span>{t('inbox.mine')}</span>}
          {(item.count ?? 0) > 1 && <span>{t('inbox.repeats', { count: item.count })}</span>}
          <time dateTime={item.at} title={new Date(item.at).toLocaleString()}>{formatRelativeTime(item.at, i18n.language)}</time>
        </div>
        {item.expires && <div className="mt-1 flex items-center gap-1 text-xs text-warning-ink"><Clock3 className="size-3" />{t('inbox.due')} · {new Date(item.expires).toLocaleString(i18n.language, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</div>}
        {item.running && item.progress !== undefined && <div className="mt-2 flex max-w-md items-center gap-3">
          <Progress className="h-1.5" value={item.progress} aria-label={t('inbox.progress')} />
          <span className="text-xs tabular-nums">{item.progress}%</span></div>}
      </div>
      {!compact && path.length > 0 && <ol className="ml-11 flex w-full flex-wrap gap-x-2 gap-y-1 text-xs lg:ml-auto lg:w-auto lg:gap-x-3">
        {path.map(({ label, state }, i) => {
          const Marker = state === 'succeeded' ? CircleCheck : state === 'failed' ? AlertTriangle : state === 'running' ? LoaderCircle : CircleDot
          return <li key={label} className={cn('inline-flex items-center gap-1', state === 'succeeded' ? 'text-success-ink' : state === 'failed' ? 'text-danger-ink' : state === 'running' ? 'text-primary' : 'text-muted-foreground')}>
            {i > 0 && <span className="mr-1 hidden h-px w-3 bg-border sm:block" />}
            <Marker className={cn('size-3.5', state === 'running' && 'animate-spin')} aria-hidden />
            {title(label)}<span className="sr-only">{status(state)}</span>
          </li>
        })}
      </ol>}
    </div>
    <div className="ml-11 mt-2 flex flex-wrap items-center gap-2">
      <span className={cn('text-xs', item.state === 'failed' || item.priority === 0 ? 'text-danger-ink' : item.state === 'runtime_verified' || item.state === 'activated' || item.state === 'resolved' ? 'text-success-ink' : item.priority === 1 || item.state === 'pending_restart' ? 'text-warning-ink' : 'text-muted-foreground')}>{status(item.state)}
        {(item.state === 'runtime_verified' || item.state === 'activated') && !!item.observedMax &&
          <> · <RuntimeValues platform={item.runtimePlatform} observedMax={item.observedMax} motdVerified={item.motdVerified} /></>}
        {item.state === 'activated' && item.runtimePlugin && item.runtimeVersion &&
          <span className="break-all"> · {item.runtimePlugin} {item.runtimeVersion}</span>}
      </span>
      {!compact && !item.running && duration > 0 && ['activated','failed','succeeded','resolved','pending_restart'].includes(item.state) &&
        <span className="text-xs tabular-nums text-muted-foreground">{t('inbox.elapsed', { seconds: duration })}</span>}
      {!compact && <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{t('inbox.timeline')}<ChevronDown className={cn('size-3', expanded && 'rotate-180')} /></Button>}
      <div className="ml-auto flex items-center gap-1">
        {!compact && !pipeline && <>
          {!item.read && <Button size="sm" variant="ghost" aria-label={t('inbox.mark')} title={t('inbox.mark')} disabled={mark.isPending} onClick={() => action(false)}><Check /></Button>}
          {item.priority >= 2 && !item.running && <Button size="sm" variant="ghost" aria-label={t(item.archived ? 'inbox.restore' : 'inbox.archiveItem')} title={t(item.archived ? 'inbox.restore' : 'inbox.archiveItem')} disabled={mark.isPending} onClick={() => action(!item.archived)}>{item.archived ? <ArchiveRestore /> : <Archive />}</Button>}
        </>}
        <Link to={go} onClick={close} className="inline-flex min-h-7 items-center gap-1 text-xs font-medium text-primary hover:underline">{t(review ? 'inbox.review' : 'inbox.open')}<ArrowRight className="size-3.5" /></Link>
      </div>
    </div>
    {mark.isError && <div role="alert" className="text-sm text-danger-ink">{t('inbox.changed')}</div>}
    {expanded && <ol className="ml-4 mt-3 border-l pl-5 text-xs">
      {[{ label: 'start', state: '', at: item.started, target: 0, href: '' }, ...steps, { label: 'latest', state: item.state, at: item.at, target: 0, href: '' }].map((step, i) =>
        <li key={i} className="relative flex flex-wrap items-center gap-2 py-2">
          <CircleDot className={cn('absolute -left-[27px] size-3.5 bg-card', step.state === 'failed' ? 'text-danger-ink' : step.state === 'succeeded' || step.state === 'activated' ? 'text-success-ink' : 'text-muted-foreground')} />
          <span className="w-16 tabular-nums text-muted-foreground">{['pending','not_started'].includes(step.state) && step.target ? '—' : time(step.at)}</span>
          {step.target ? <span>#{step.target}</span> : null}
          {step.href && inboxPath(step.href) ? <Link className="text-primary hover:underline" to={step.href}>{title(step.label)}</Link> :
            <strong className="font-medium">{['start', 'latest'].includes(step.label) ? t('inbox.' + step.label) : title(step.label)}</strong>}
          {step.state && <span className="text-muted-foreground">{status(step.state)}</span>}
        </li>)}
    </ol>}
  </article>
}

export function InboxSettings({ prefs }: { prefs: InboxPreferences }) {
  const { t } = useTranslation()
  const save = useInboxAction()
  const quiet = !!prefs.quietUntil && new Date(prefs.quietUntil) > new Date()
  return <div className="space-y-3 rounded-xl border bg-card p-4 text-sm">
    <h3 className="font-medium">{t('inbox.prefs')}</h3>
    {(['muteSuccess', 'muteTasks', 'muteAlerts'] as const).map(k =>
      <label className="flex cursor-pointer items-center justify-between gap-4" key={k}>{t('inbox.' + k)}
        <input type="checkbox" className="size-4 accent-primary" disabled={save.isPending} checked={prefs[k]} onChange={e => save.mutate({ ...prefs, [k]: e.target.checked })} />
      </label>)}
    <Button variant="outline" size="sm" disabled={save.isPending} onClick={() => save.mutate({ ...prefs, quietUntil: quiet ? null : new Date(Date.now() + 3600000).toISOString() })}>{t(quiet ? 'inbox.resume' : 'inbox.quiet')}</Button>
    {quiet && <time className="ml-2 text-xs">{new Date(prefs.quietUntil!).toLocaleTimeString()}</time>}
    <p className="text-xs leading-relaxed text-muted-foreground">{t('inbox.quietHint')}</p>
    {save.isError && <div role="alert">{t('inbox.changed')}</div>}
  </div>
}

export function InboxBlank({ view, error, loading }: { view: InboxView; error: boolean; loading: boolean }) {
  const { t } = useTranslation()
  const Icon = loading ? LoaderCircle : error ? AlertTriangle : view === 'todo' ? CircleCheck : Inbox
  return <div role={error ? 'alert' : 'status'} className="flex flex-col items-center gap-3 p-8 text-center text-sm text-muted-foreground">
    <Icon className={cn('size-6', loading && 'animate-spin', error && 'text-warning-ink', !error && !loading && view === 'todo' && 'text-success-ink')} />
    {t(loading ? 'common.loading' : error ? 'inbox.loadError' : view === 'todo' ? 'inbox.clear' : view === 'active' ? 'inbox.idle' : 'inbox.empty')}
  </div>
}

export function InboxTools({ summary }: { summary?: InboxPage }) {
  const { t } = useTranslation()
  const [view, setView] = useState<'todo' | 'active' | 'updates'>('todo')
  const [open, setOpen] = useState(false)
  const [prefs, setPrefs] = useState(false)
  const list = useInbox(view, { size: 3 }, open && !prefs)
  const pending = summary?.pending ?? 0
  const active = summary?.active ?? 0
  function show(tab: typeof view) { setView(tab); setPrefs(false); setOpen(true) }
  const viewer = useAuthStore(s => s.claimsUserId)
  const canTasks = usePermissionsStore(s => s.hasPerm('task.read'))
  const canMessages = usePermissionsStore(s => s.hasPerm('notification.read') || s.hasPerm('alert.read') || s.hasPerm('alert.manage'))
  const signal = summary?.signal
  useEffect(() => () => { if (viewer) toast.dismiss('inbox-signal-' + viewer) }, [viewer])
  const urgent = summary?.urgent ?? 0
  useEffect(() => {
    if (!viewer || !signal || !pending || (open && !prefs && view === 'todo')) return
    try {
      if (!claimInboxSignal(localStorage, viewer, signal)) return
    } catch { return }
    const message = t(urgent ? 'inbox.urgentNotice' : 'inbox.pendingNotice', { count: urgent || pending })
    toast(message, { id: 'inbox-signal-' + viewer, duration: 5000, action: { label: t('inbox.open'), onClick: () => { setView('todo'); setPrefs(false); setOpen(true) } } })
  }, [signal, viewer, pending, urgent, t, open, prefs, view])
  const close = () => setOpen(false)
  return <>
    <Button variant="ghost" size="sm" className="gap-1 px-2 text-muted-foreground" aria-label={t('header.tasks')} onClick={() => show('active')}>
      {active ? <><LoaderCircle className="animate-spin text-primary" />{active}</> : <ListChecks />}
    </Button>
    <Button variant="ghost" size="sm" className="relative px-2" aria-label={t('header.notifications')} onClick={() => show(pending ? 'todo' : active ? 'active' : 'updates')}>
      <Bell />
      {pending > 0 && <span aria-live="polite" className={cn('absolute -right-0.5 -top-0.5 min-w-4 rounded-full px-1 text-center text-[10px] font-semibold leading-4', summary?.urgent ? 'bg-destructive text-destructive-foreground' : 'bg-warning-weak text-warning-ink ring-1 ring-warning-ink/30')}>{pending > 99 ? '99+' : pending}</span>}
      {!summary && <span className="absolute -right-0.5 -top-0.5 text-xs text-muted-foreground">?</span>}
    </Button>
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetContent showCloseButton={false} className="gap-0 p-0 sm:max-w-[420px]">
        <SheetHeader className="gap-1 border-b px-5 pb-0 pt-4">
          <div className="flex items-center justify-between">
            <SheetTitle className="text-base">{t('inbox.title')}</SheetTitle>
            <div className="flex">
              <Button aria-label={t('inbox.prefs')} variant="ghost" size="sm" aria-pressed={prefs} onClick={() => setPrefs(!prefs)}><Settings2 /></Button>
              <Button aria-label={t('common.close')} variant="ghost" size="sm" onClick={close}><X /></Button>
            </div>
          </div>
          <SheetDescription className="text-left text-xs">{t(view === 'todo' ? 'inbox.attention' : 'inbox.scope')}</SheetDescription>
          <div className="mt-2 flex gap-5">
            {(['todo', 'active', 'updates'] as const).map(key =>
              <button key={key} type="button" aria-pressed={view === key && !prefs} onClick={() => show(key)} className={cn('border-b-2 py-3 text-sm', view === key && !prefs ? 'border-primary font-medium text-primary' : 'border-transparent text-muted-foreground')}>
                {t('inbox.' + key)} {key === 'todo' ? pending || '' : key === 'active' ? active || '' : ''}
              </button>)}
          </div>
        </SheetHeader>
        <div className="flex-1 overflow-y-auto bg-muted/20">
          {prefs && summary ? <div className="p-4"><InboxSettings prefs={summary.preferences} /></div> :
            list.isError || !list.data?.items?.length ? <InboxBlank view={view} error={list.isError} loading={list.isPending} /> :
            <div className="divide-y border-b">{list.data.items.map(item => <Entry key={item.key} compact item={item} close={close} />)}</div>}
          {!prefs && (list.data?.total ?? 0) > 3 && <div className="mt-4 text-center text-xs text-muted-foreground">{t('inbox.more', { count: list.data!.total - 3 })}</div>}
        </div>
        <div className="flex items-center justify-between gap-3 border-t p-4 text-sm">
          {(view === 'active' ? canTasks : canMessages) && <Link to={view === 'active' ? '/tasks' : '/notifications'} className="text-muted-foreground hover:underline" onClick={close}>{t(view === 'active' ? 'nav.tasks' : 'nav.notifications')}</Link>}
          <Button asChild size="sm"><Link to={view === 'todo' ? '/inbox' : view === 'active' ? '/pipelines?view=active' : '/notifications?view=updates'} onClick={close}>{t('inbox.openAll')}<ArrowRight /></Link></Button>
        </div>
      </SheetContent>
    </Sheet>
  </>
}
