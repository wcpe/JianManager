import { ArchiveCenter } from './gitops/ArchiveCenter'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useSearchParams } from 'react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, ArrowRight, Clock, FileDiff, GitBranch, Inbox, RefreshCw, ShieldCheck } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Input } from '@jianmanager/ui/components/input'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { NativeSelect, NativeSelectOption } from '@jianmanager/ui/components/native-select'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { Archives, OperationBoard } from './gitops/OperationBoard'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import { InstancePicker } from '@/components/instances/InstancePicker'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { type InstanceInfo, useInstance } from '@/api/instances'
import { useGitOpsWorkspaces, useGitOpsWorkspace, validConfigPath, validConfigText } from '@/api/gitOpsWorkspace'
import { deskError, deskRoot, orderAction, type Order, type Value, useDeskQuery } from '@/api/releaseDesk'
import api from '@/api/client'
import { DeskDiff, DeskImport } from './gitops/DeskImport'
import WorkspaceFiles from './gitops/WorkspaceFiles'
import { ServiceWindow } from './gitops/ServiceWindow'
import { Field, ManagedText, WorkspaceDialog, WorkspaceError } from './gitops/WorkspaceUI'

type Target = { id: number; name: string; environment: string }
type Job = { target: number; kind: Order['kind']; reason: string; workspaceId?: number; commit?: string; parentId?: number; live?: boolean; before?: string; path?: string; content?: string }
function targetInfo(instance?: InstanceInfo) {
  if (!instance) return
  let tags: unknown
  try { tags = typeof instance.tags === 'string' ? JSON.parse(instance.tags) : instance.tags } catch { return }
  if (!Array.isArray(tags)) return
  const environment = ['prod', 'test', 'dev', 'staging'].filter(env => tags.includes('environment:' + env) && tags.includes('namespace:' + env))
  return environment.length === 1 ? { id: instance.id, name: instance.name, environment: environment[0]! } : undefined
}

function ErrorNote({ error }: { error: unknown }) {
  const { t } = useTranslation()
  return error ? <p role="alert" className="rounded-md bg-danger-weak p-3 text-sm text-danger-ink">{t(deskError(error))}</p> : null
}
function useExpired(expires: string | undefined) {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (!expires) return
    const timer = window.setTimeout(() => setNow(Date.now()), Math.max(0, Date.parse(expires) - Date.now()) + 1)
    return () => window.clearTimeout(timer)
  }, [expires])
  return !expires || !(Date.parse(expires) > now)
}

function State({ row }: { row: Order }) {
  const { t } = useTranslation()
  const timedOut = useExpired(row.expiresAt)
  const expired = ['review', 'ready'].includes(row.state) && timedOut
  const status = expired ? 'expired' : row.state
  const level = status === 'verified' ? 'success' : status === 'failed' ? 'danger'
    : ['review', 'pending_restart'].includes(status) ? 'warning' : ['ready', 'running'].includes(status) ? 'info' : 'neutral'
  return <StatusBadge level={level} label={t(['desk.state.' + status, 'gitRelease.unknown'])} />
}

export function Files({ order }: { order: Order }) {
  const { t } = useTranslation()
  return <div className="min-w-0 divide-y">
    {order.files?.map(f => <details key={f.path} className="min-w-0 py-2" open={order.files?.length === 1}>
      <summary className="cursor-pointer font-mono text-xs break-all">{f.path} · {f.after.missing ? t('desk.retire') : f.before.missing ? t('desk.added') : f.before.sha256 === f.after.sha256 ? t('desk.unchanged') : t('desk.modified')}</summary>
      {f.after.jar ? <div className="grid gap-2 pt-3 font-mono text-xs break-all sm:grid-cols-2">
        {[f.before, f.after].map((v, index) => <div key={index} className="rounded bg-muted p-2">
          <div>{t(index ? 'gitOps.after' : 'gitOps.before')}</div>
          <strong>{v.jar?.plugin} · {v.jar?.version}</strong><p>SHA256 {v.sha256}</p>
        </div>)}
      </div> : <DeskDiff before={f.before.text ?? ''} after={f.after.text ?? ''} />}
    </details>)}
  </div>
}
function useDeskWrite(onResult: (row: Order) => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: ({ path, body }: { path: string; body: object }) => orderAction(path, body),
    onSuccess: onResult, onSettled: () => client.invalidateQueries({ queryKey: ['release-desk'] }), retry: false, gcTime: 0,
  })
}

function Backport({ row }: { row: Order }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const workspaces = useGitOpsWorkspaces(1)
  const [selected, setSelected] = useState(0)
  const ws = workspaces.data?.items.find(v => v.id === selected && v.state === 'ready')
  const save = useMutation({
    retry: false,
    mutationFn: async () => {
      if (!ws) throw Error('WORKSPACE_REQUIRED')
      const { data } = await api.post<{ id: number }>(deskRoot + 'orders/' + row.id + '/backport', {
        workspaceId: ws.id, revision: ws.revision, digest: row.digest,
      }, { timeout: 120_000 })
      if (data.id !== ws.id) throw Error('UNCONFIRMED')
      return data.id
    },
    onSuccess: () => client.invalidateQueries({ queryKey: ['gitops', 'workspaces'] }),
  })
  return <div className="flex flex-wrap items-center gap-2">
    <NativeSelect value={selected} onChange={e => setSelected(Number(e.target.value))} aria-label={t('desk.baseWorkspace')}>
      <NativeSelectOption value={0}>{t('desk.baseWorkspace')}</NativeSelectOption>
      {workspaces.data?.items.filter(w => w.state === 'ready').map(w => <NativeSelectOption key={w.id} value={w.id}>#{w.id} · {w.branch}</NativeSelectOption>)}
    </NativeSelect>
    <Button variant="outline" size="sm" disabled={!ws || workspaces.isError || save.isPending} onClick={() => save.mutate()}>{t('desk.backport')}</Button>
    {save.isSuccess && <Link className="underline" to={'/gitops/workspaces?workspaceId=' + save.data}>{t('desk.reviewDraft')}</Link>}
    <ErrorNote error={save.error} />
  </div>
}

function Detail({ orderId, target, close }: { orderId: number; target: Target; close: () => void }) {
  const { t } = useTranslation()
  const viewer = useAuthStore(s => s.claimsUserId)
  const review = usePermissionsStore(s => s.hasPerm('approval.decide') && s.hasPerm('release.write'))
  const [confirmation, setConfirmation] = useState('')
  const [reviewed, setReviewed] = useState(false)
  const [restoreReason, setRestoreReason] = useState('')
  const [follow, setFollow] = useState(orderId)
  const path = 'orders/' + follow
  const query = useDeskQuery<Order>(path)
  const write = useDeskWrite(row => { setConfirmation(''); setReviewed(false); setRestoreReason(''); setFollow(row.id) })
  const row = query.data
  const expired = useExpired(row?.expiresAt)
  if (!row || query.isError || row.id !== follow || row.instanceId !== target.id || row.environment !== target.environment) {
    return <WorkspaceDialog title={t('desk.orders')} description={t('desk.readOrder')} onClose={close}>
      {query.isPending ? t('common.loading') : <ErrorNote error={query.error ?? true} />}
    </WorkspaceDialog>
  }
  const applicant = viewer != null && viewer === row.ownerId
  const owner = !row.waveId && applicant
  const pending = write.isPending || query.isFetching
  const act = (action: string) => write.mutate({ path: path + '/' + action, body: { digest: row.digest, confirmation } })
  const canReview = !row.waveId && (!owner || row.canSelfReview === true) && viewer != null && review && row.state === 'review' && !expired
  const canApply = owner && row.state === 'ready' && !expired
  const impact = row.live ? 'desk.liveHint' : row.kind === 'stop' ? 'desk.stopHint' : row.kind === 'start' ? 'desk.startHint' : 'desk.restartHint'
  return <WorkspaceDialog wide title={t('desk.kind.' + row.kind) + ' #' + row.id}
    description={row.environment + ' · ' + row.instanceName + ' #' + row.instanceId} pending={write.isPending} onClose={close}>
    <div className="flex flex-wrap items-center gap-3 text-sm">
      <State row={row} />
      <span>{t('gitRelease.requester')} #{row.ownerId}</span>
      {!!row.reviewerId && <span>{t('gitRelease.approver')} #{row.reviewerId}</span>}
      {!!row.parentId && <span>{t('desk.sourceOrder')} #{row.parentId}</span>}
      <Button className="ml-auto" size="sm" variant="ghost" disabled={pending} onClick={() => void query.refetch()}><RefreshCw />{t('common.refresh')}</Button>
    </div>
    <p className="break-words text-sm">{row.reason}</p>
    <details className="text-xs text-muted-foreground"><summary className="cursor-pointer">{t('desk.identity')} · {row.digest.slice(0, 12)}</summary>
      <div className="mt-2 space-y-1 font-mono break-all"><p>SHA256 {row.digest}</p><p>{row.commit}</p><p>{row.receipt}</p></div>
    </details>
    {!!row.waveId && <Link className="underline" to={'/gitops/fleet?wave=' + row.waveId}>{t('nav.gitFleet')} #{row.waveId}</Link>}
    <Files order={row} />
    {row.windowId && <p className="rounded bg-warning-weak p-3 text-sm text-warning-ink">{t('window.inverse')}</p>}
    {['ready', 'review'].includes(row.state) && <div className="space-y-2 rounded-md bg-warning-weak p-3 text-sm text-warning-ink">
      <p>{t(impact)}</p><p>{t('desk.expires')} {new Date(row.expiresAt).toLocaleString()}</p>
    </div>}
    {row.state === 'review' && owner && !canReview && !expired && <p className="text-sm">{t('desk.waitReview')}</p>}
    {canReview && <div className="space-y-3">
      {owner && <p className="text-sm text-warning-ink">{t('approvals.selfReview')}</p>}
      <label className="flex items-center gap-2 text-sm"><Checkbox checked={reviewed} onCheckedChange={v => setReviewed(v === true)} />{t('desk.reviewSafe')}</label>
      <div className="flex gap-2"><Button disabled={pending || !reviewed} onClick={() => act('approve')}>{t('desk.approve')}</Button>
        <Button variant="outline" disabled={pending} onClick={() => act('reject')}>{t('desk.reject')}</Button></div>
    </div>}
    {canApply && <div className="space-y-3">
      <Field label={t('desk.typeName', { name: row.instanceName })} value={confirmation} onChange={setConfirmation} disabled={pending} />
      <Button className="max-w-full" variant={row.environment === 'prod' ? 'destructive' : 'default'}
        disabled={pending || confirmation !== row.instanceName} onClick={() => act('execute')}>
        {t(row.live ? 'desk.writeLive' : ['stop', 'start', 'restart'].includes(row.kind) ? 'desk.kind.' + row.kind : 'desk.execute')}
      </Button>
    </div>}
    {owner && ['ready', 'review'].includes(row.state) && <Button variant="ghost" disabled={pending} onClick={() => act('cancel')}>{t('desk.cancel')}</Button>}
    {row.recoveryId && <Button variant="outline" onClick={() => setFollow(row.recoveryId!)}>{t('window.recovery')} #{row.recoveryId}</Button>}
    {row.failure === 'AUTO_RESTORED' && <p role="status">{t('window.restoredRelease')}</p>}
    {row.failure && row.failure !== 'AUTO_RESTORED' && <p role="alert" className="text-sm text-danger-ink">{t(row.failure === 'PLAYERS_ONLINE' ? 'privateAccess.playersOnline' : row.failure === 'PLAYER_COUNT_UNAVAILABLE' ? 'privateAccess.countUnknown' : 'desk.failed')}</p>}
    {row.needsSync && <div className="space-y-2 rounded-md bg-warning-weak p-3 text-sm text-warning-ink">
      <p>{t('desk.syncHint')}</p>
      {applicant && !row.failure && !row.files?.some(f => f.after.missing) && <Backport row={row} />}
      {applicant && <Button variant="outline" size="sm" disabled={pending} onClick={() => act('sync')}>{t('desk.sync')}</Button>}
    </div>}
    {owner && !!row.files?.length && ['verified', 'pending_restart', 'failed'].includes(row.state) && <details className="border-t pt-3 text-sm">
      <summary className="cursor-pointer font-medium">{t('desk.restore')}</summary>
      <div className="mt-3 space-y-2"><Field label={t('desk.reason')} value={restoreReason} onChange={setRestoreReason} />
        <Button variant="outline" disabled={pending || restoreReason.trim().length < 4} onClick={() => write.mutate({
          path: 'orders', body: { target: row.instanceId, parentId: row.id, kind: 'rollback', reason: restoreReason, live: row.live },
        })}>{t('desk.requestRestore')}</Button></div>
    </details>}
    <ErrorNote error={write.error} />
  </WorkspaceDialog>
}

function Prepare({ initial, close, done }: { initial: Job; close: () => void; done: (row: Order) => void }) {
  const { t } = useTranslation()
  const [job, setJob] = useState(initial)
  const write = useDeskWrite(done)
  const submit = () => write.mutate({ path: 'orders', body: job })
  return <WorkspaceDialog title={t('desk.kind.' + job.kind)} description={t('desk.prepareHint')} onClose={close}
    submit={{ label: t('desk.prepare'), onClick: submit, disabled: job.reason.trim().length < 4 || !validConfigText(job.reason) || !job.target }} pending={write.isPending}>
    {job.kind === 'promote' && <><p className="text-sm">{t('desk.promoteHint', { id: job.parentId })}</p>
      <InstancePicker value={job.target || null} onChange={v => setJob({ ...job, target: v ?? 0 })} ariaLabel={t('desk.prodTarget')} placeholder={t('desk.prodTarget')} />
    </>}
    {job.kind === 'emergency' && <p className="text-sm text-warning-ink">{t('desk.urgentHint')}</p>}
    <p className="text-sm">{t('desk.target')} #{job.target || '—'} {job.path}</p>
    <Field label={t('desk.reason')} value={job.reason} onChange={reason => setJob({ ...job, reason })} placeholder={t('desk.reasonHint')} />
    <ErrorNote error={write.error} />
  </WorkspaceDialog>
}

function Urgent({ target, prepare }: { target: Target; prepare: (job: Job) => void }) {
  const { t } = useTranslation()
  const [path, setPath] = useState('')
  const [text, setText] = useState('')
  const [live, setLive] = useState(false)
  const read = useMutation({
    retry: false, gcTime: 0,
    mutationFn: async (name: string) => (await api.get<Value>(deskRoot + 'live/' + target.id, { params: { path: name } })).data,
    onSuccess: value => setText(value.text ?? ''),
  })
  const base = read.data
  return <Panel title={t('desk.urgent')} bodyClassName="space-y-3">
    <p className="text-sm text-warning-ink">{t('desk.urgentHint')}</p>
    <div className="flex flex-wrap items-center gap-2">
      <Input className="min-w-44 flex-1 font-mono" value={path} aria-label={t('gitOps.path')} placeholder="config/paper-global.yml" disabled={read.isPending}
        onChange={e => { setPath(e.target.value); read.reset(); setLive(false) }} />
      <Button variant="outline" disabled={read.isPending || !validConfigPath(path)} onClick={() => read.mutate(path)}>{t('desk.load')}</Button>
    </div>
    <ErrorNote error={read.error} />
    {base && base.sha256 && <div className="space-y-4">
      <ManagedText label={t('desk.editLive')} value={text} onChange={setText} />
      <DeskDiff before={base.text ?? ''} after={text} />
      <label className="flex items-start gap-2 text-sm"><Checkbox checked={live} onCheckedChange={v => setLive(v === true)} />{t('desk.liveHint')}</label>
      <Button variant="outline" disabled={!validConfigText(text) || !text || text === base.text} onClick={() => prepare({
        target: target.id, kind: 'emergency', reason: '', path, content: text, before: base.sha256, live,
      })}>{t('desk.requestEmergency')}</Button>
    </div>}
  </Panel>
}

function Drafts({ target, prepare }: { target: Target; prepare: (job: Job) => void }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const [chosen, setChosen] = useState<number>()
  const list = useGitOpsWorkspaces(page)
  const id = chosen ?? list.data?.items?.[0]?.id
  const workspace = useGitOpsWorkspace(id ?? 0)
  const ws = workspace.data
  const versions = useDeskQuery<{ items: { commit: string; snapshotDigest: string }[] }>('versions/' + id + '?revision=' + ws?.revision, !!id && !!ws)
  const snapshot = versions.data?.items.find(v => v.commit === ws?.headCommit)
  return <div className="min-w-0 space-y-4">
    <div className="flex flex-wrap items-center gap-2">
      <GitBranch className="size-4" aria-hidden />
      <NativeSelect aria-label={t('gitOps.choose')} value={id ?? ''} onChange={e => setChosen(Number(e.target.value))}>
        {(list.data?.items ?? []).map(w => <NativeSelectOption key={w.id} value={w.id}>#{w.id} · {w.branch}</NativeSelectOption>)}
      </NativeSelect>
      {page > 1 && <Button variant="outline" size="sm" onClick={() => { setPage(page - 1); setChosen(undefined) }}>{t('common.prevPage')}</Button>}
      {page * 20 < (list.data?.total ?? 0) && <Button variant="outline" size="sm" onClick={() => { setPage(page + 1); setChosen(undefined) }}>{t('common.nextPage')}</Button>}
      <Button variant="outline" asChild size="sm"><Link to={id ? '/gitops/workspaces?workspaceId=' + id : '/gitops/workspaces'}>{t('desk.branch')}<ArrowRight /></Link></Button>
      {target.environment === 'test' && snapshot && ws?.state === 'ready' && !versions.isError &&
        <Button variant="outline" asChild size="sm"><Link to={'/gitops/fleet?target=' + target.id + '&workspace=' + ws.id}>{t('nav.gitFleet')}</Link></Button>}
      {snapshot && ws && ws.state === 'ready' && !versions.isError && ['prod','test'].includes(target.environment) &&
        <Button size="sm" className="ml-auto" onClick={() => prepare({ kind: target.environment === 'test' ? 'test' : 'emergency', target: target.id, workspaceId: ws.id, commit: snapshot.commit, reason: '' })}>
          {t(target.environment === 'test' ? 'desk.kind.test' : 'desk.requestEmergency')} · {snapshot.commit.slice(0, 8)}
        </Button>}
    </div>
    <ErrorNote error={versions.error} />
    <WorkspaceError error={list.error ?? (id ? workspace.error : null)} />
    {!id && list.isSuccess && <p className="text-sm text-muted-foreground">{t('gitOps.empty')}</p>}
    {!!ws && ws.id === id && !workspace.isError && !list.isError && <div key={ws.id} className="space-y-4">
      {ws.state !== 'conflict' && <DeskImport target={target.id} ws={ws} />}
      <WorkspaceFiles ws={ws} write={ws.state !== 'conflict'} />
    </div>}
  </div>
}

type Proposal = { workspaceId?: number; commit?: string; parentId?: number; id: number; kind: string; state: string; orderId?: number; orderState?: string; expiresAt: string }
function Handoff({ target, open }: { target: Target; open: (id: number) => void }) {
  const { t } = useTranslation()
  const requests = useDeskQuery<{items:Proposal[]}>('maintenance/' + target.id)
  const [reason, setReason] = useState('')
  const cache = useQueryClient()
  const take = useMutation({ retry: false, gcTime: 0, mutationFn: async (data: {row:Proposal; action:string}) => {
    const out = (await api.post<Proposal>(deskRoot + 'maintenance/' + target.id, {
      requestId: data.row.id, kind: data.row.kind, action: data.action, reason,
    }, {timeout: 120000})).data
    if (out?.id !== data.row.id || (data.action === 'accept' && !out.orderId)) throw Error()
    return out
  }, onSuccess: row => {
    setReason('')
    void cache.invalidateQueries({ queryKey:['release-desk'] })
    if (row.orderId) open(row.orderId)
  } })
  const rows = requests.data?.items ?? []
  return <Panel title={t('privateAccess.handoff')} bodyClassName="space-y-3 text-sm" actions={
    <Button variant="outline" size="sm" disabled={requests.isFetching} onClick={() => void requests.refetch()}><RefreshCw />{t('common.refresh')}</Button>}>
    <p>{t('privateAccess.handoffHint')}</p>
    <ErrorNote error={requests.error || take.error} />
    {rows.some(r => r.state === 'proposed') && <Field label={t('desk.reason')} value={reason} onChange={setReason} />}
    {!rows.length && !requests.isFetching && !requests.isError && <p>{t('desk.empty')}</p>}
    {rows.map(row => <div key={row.id} className="flex flex-wrap items-center gap-3 border-t pt-3">
      <strong>#{row.id} · {t('desk.kind.' + row.kind)}</strong>
      <span>{t('privateAccess.' + row.state)}</span>
      {row.workspaceId && <code className="text-xs break-all">{t('desk.drafts')} #{row.workspaceId} · {row.commit}</code>}
      {row.parentId && <span>{t('desk.orders')} #{row.parentId}</span>}
      {row.state === 'proposed' && <>
        <span>{new Date(row.expiresAt).toLocaleString()}</span>
        <Button size="sm" disabled={take.isPending || reason.trim().length < 4 || requests.isError} onClick={() => take.mutate({row,action:'accept'})}>{t('privateAccess.take')}</Button>
        <Button size="sm" variant="outline" disabled={take.isPending} onClick={() => take.mutate({row,action:'reject'})}>{t('desk.reject')}</Button>
      </>}
      {!!row.orderId && <Button size="sm" variant="outline" onClick={() => open(row.orderId!)}>#{row.orderId} · {t('desk.state.' + row.orderState)}</Button>}
    </div>)}
  </Panel>
}

function Desk({ target, publish, order }: { target: Target; publish: boolean; order?: number }) {
  const { t } = useTranslation()
  const viewer = useAuthStore(s => s.claimsUserId)
  const download = useMutation({ retry: false, mutationFn: async (id: number) => {
    const data = (await api.get(deskRoot + 'orders/' + id + '/proof')).data
    if (!data?.signature || !data.claims) throw Error()
    const link = document.createElement('a')
    link.href = URL.createObjectURL(new Blob([JSON.stringify(data)], { type: 'application/json' }))
    link.download = target.environment + '-receipt-' + id + '.json'
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  } })
  const orders = useDeskQuery<{ items: Order[] }>('orders?target=' + target.id)
  const [open, setOpen] = useState<{ id: number; target: Target } | undefined>(order ? { id: order, target } : undefined)
  const [job, setJob] = useState<Job>()
  const prod = target.environment === 'prod'
  const stage = target.environment === 'staging'
  const mayApprove = usePermissionsStore(s => s.hasPerm('approval.decide') && s.hasPerm('release.write'))
  const windows = target.environment === 'test' && (publish || mayApprove)
  const [tab, setTab] = useState(publish && !prod && !stage && !order ? 'drafts' : 'orders')
  const rows = orders.isError ? [] : orders.data?.items ?? []
  return <div className="space-y-4">
    {prod && <div className="flex items-start gap-2 rounded-md bg-warning-weak p-3 text-sm text-warning-ink"><ShieldCheck className="size-5 shrink-0" />{t('desk.production')}</div>}
    <Tabs value={tab} onValueChange={setTab} className="gap-4">
      <div className="overflow-x-auto">
        <TabsList>
          {publish && <TabsTrigger value="drafts"><FileDiff />{t('desk.drafts')}</TabsTrigger>}
          {publish && target.environment !== 'dev' && <TabsTrigger value="handoff">{t('privateAccess.handoff')}</TabsTrigger>}
          {windows && <TabsTrigger value="window">{t('window.title')}</TabsTrigger>}
          {windows && <TabsTrigger value="operations">{t('opsBoard.title')}</TabsTrigger>}
          <TabsTrigger value="orders"><Inbox />{t('desk.orders')} · {rows.length}</TabsTrigger>
          {publish && prod && <TabsTrigger value="emergency"><AlertTriangle />{t('desk.urgent')}</TabsTrigger>}
        </TabsList>
      </div>
      {publish && <TabsContent value="drafts"><Drafts target={target} prepare={setJob} /></TabsContent>}
      {publish && prod && <TabsContent value="emergency"><Urgent target={target} prepare={setJob} /></TabsContent>}
      {publish && tab === 'handoff' && <TabsContent value="handoff"><Handoff target={target} open={id => setOpen({id,target})} /></TabsContent>}
      {tab === 'window' && windows && <TabsContent value="window">
        <ServiceWindow target={target.id} publish={publish} open={id => setOpen({id,target})} />
      </TabsContent>}
      {tab==='operations'&&windows&&<TabsContent value="operations"><OperationBoard target={target.id} publish={publish} review={mayApprove}/></TabsContent>}
      <TabsContent value="orders">
        <Panel title={t('desk.orders')} actions={<Button variant="outline" size="sm" disabled={orders.isFetching} onClick={() => void orders.refetch()}><RefreshCw />{t('common.refresh')}</Button>} bodyClassName="space-y-3">
          {target.environment !== 'dev' && publish && <div className="flex flex-wrap items-center gap-2 border-b pb-3">
            <span className="mr-auto text-sm text-muted-foreground">{t('desk.maintenance')}</span>
            {(['stop', 'start', 'restart'] as const).map(kind => <Button key={kind} size="sm" variant="outline" onClick={() => setJob({ kind, target: target.id, reason: '' })}>{t('desk.kind.' + kind)}</Button>)}
          </div>}
          <ErrorNote error={download.error || orders.error} />
          {!rows.length && <p className="text-sm text-muted-foreground">{t(orders.isPending ? 'common.loading' : 'desk.empty')}</p>}
          {rows.map(o => <div key={o.id} className="flex flex-wrap items-center gap-3 border-b py-3 last:border-0">
            <div className="min-w-44 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2 text-sm"><strong>#{o.id} · {t('desk.kind.' + o.kind)}</strong><State row={o} />
                {o.needsSync && <StatusBadge level="warning" label={t('desk.needsSync')} />}</div>
              <p className="break-all text-sm">{o.reason}</p>
              <p className="flex items-center gap-1 text-xs text-muted-foreground"><Clock className="size-3" />{new Date(o.createdAt).toLocaleString()} · {o.digest.slice(0, 12)}</p>
            </div>
            {publish && o.ownerId === viewer && o.state === 'verified' && (o.kind === 'test' || stage && o.kind === 'promote') && <Button size="sm" variant="outline" disabled={download.isPending} onClick={() => download.mutate(o.id)}>{t('guide.export')}</Button>}
            <Button size="sm" onClick={() => setOpen({ id: o.id, target })}>{t('desk.open')}</Button>
          </div>)}
        </Panel>
      </TabsContent>
    </Tabs>
    {job && <Prepare initial={job} close={() => setJob(undefined)} done={row => {
      setJob(undefined); setTab('orders')
      setOpen({ id: row.id, target: { id: row.instanceId, name: row.instanceName, environment: row.environment } })
    }} />}
    {open && <Detail orderId={open.id} target={open.target} close={() => setOpen(undefined)} />}
  </div>
}

export default function GitOpsDeskPage() {
  const { t } = useTranslation()
  const owner = useAuthStore(s => s.claimsUserId)
  const loaded = usePermissionsStore(s => s.loaded)
  const allowed = usePermissionsStore(s => s.hasPerm('release.read') && s.hasPerm('instance.read'))
  const publish = usePermissionsStore(s => s.isPlatformAdmin && s.hasPerm('workspace.write') && s.hasPerm('release.write'))
  const reviewArchive = usePermissionsStore(s=>s.hasPerm("release.write")&&s.hasPerm("approval.decide"))
  const [instance, setInstance] = useState<InstanceInfo>()
  const [params, setParams] = useSearchParams()
  const targetId = Number(params.get('target'))
  const orderId = Number(params.get('order'))
  const lookup = useInstance(allowed && loaded && Number.isSafeInteger(targetId) && targetId > 0 ? targetId : 0)
  const linked = !lookup.isError && lookup.data?.id === targetId ? lookup.data : undefined
  const selected = targetId ? linked : instance
  const simulation = selected?.labels?.purpose === 'simulation'
  const target = simulation ? undefined : targetInfo(selected)
  const order = target && linked && Number.isSafeInteger(orderId) && orderId > 0 ? orderId : undefined
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!allowed) return <p role="alert">{t('desk.denied')}</p>
  return <PageShell>
    <PageHeader title={t('nav.releaseDesk')} description={t('desk.description')} />
    <div className="flex flex-wrap items-center gap-3">
      <Button asChild size="sm" variant="outline"><Link to="/gitops/guide">{t('nav.gitGuide')}</Link></Button>
      <Button asChild size="sm" variant="outline"><Link to={'/gitops/fleet' + (target ? '?target=' + target.id : '')}>{t('nav.gitFleet')}</Link></Button>
      <InstancePicker ariaLabel={t('desk.target')} value={selected?.id ?? null} valueLabel={selected?.name}
        placeholder={t('desk.choose')} className="w-full sm:w-80" onChange={(_, item) => { setParams({}); setInstance(item) }} />
      {target && <span className="font-mono text-sm">{target.environment} · #{target.id}</span>}
      {(lookup.isError || (selected && !target && !simulation)) && <p role="alert" className="text-sm text-danger-ink">{t('desk.noBinding')}</p>}
    </div>
    {publish&&<Archives key={owner}/>}
    {(reviewArchive||publish)&&<ArchiveCenter key={"archive-"+owner} admin={publish}/>}
    {simulation ? <p role="status" className="text-sm text-muted-foreground">{t('grouping.simulationDesk')}</p> : target ? <Desk key={[owner, target.id, publish, order].join(':')} target={target} publish={publish} order={order} /> :
      <Panel title={t('desk.startHere')} bodyClassName="grid gap-4 text-sm sm:grid-cols-3">
        {['flowDrafts', 'flowTest', 'flowProd'].map((key, index) => <div key={key} className="flex items-start gap-3">
          <span className="flex size-7 shrink-0 items-center justify-center rounded-full bg-muted font-medium">{index + 1}</span>
          <p className="pt-1 leading-5">{t('desk.' + key)}</p></div>)}
      </Panel>}
  </PageShell>
}
