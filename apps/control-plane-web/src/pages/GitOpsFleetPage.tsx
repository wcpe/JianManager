import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ArrowRight, RefreshCw, X } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { NativeSelect, NativeSelectOption } from '@jianmanager/ui/components/native-select'
import { Panel } from '@jianmanager/ui/components/panel'
import { InstancePicker } from '@/components/instances/InstancePicker'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { useInstance } from '@/api/instances'
import { useGitOpsWorkspace, useGitOpsWorkspaces, validConfigText } from '@/api/gitOpsWorkspace'
import { deskError, useDeskQuery, waveAction, orderAction, type Deployment, type Wave, type WaveDetail } from '@/api/releaseDesk'
import { Files } from './GitOpsDeskPage'
import { Field } from './gitops/WorkspaceUI'

function batchIndex(w: WaveDetail, index: number) {
  let batch = 2
  const seen = new Set<number>()
  for (let j=1; j<=index; j++) {
    const node = w.nodes?.[j] ?? -j
    if (seen.size >= w.size || (w.spread && seen.has(node))) { batch++; seen.clear() }
    seen.add(w.spread ? node : -j)
  }
  return batch
}

function WaveView({ id }: { id: number }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const cache = useQueryClient()
  const viewer = useAuthStore(s => s.claimsUserId)
  const reviewer = usePermissionsStore(s => s.hasPerm('approval.decide') && s.hasPerm('release.write'))
  const [runAt, setRunAt] = useState('')
  const [confirm, setConfirm] = useState('')
  const [reason, setReason] = useState('')
  const [checked, setChecked] = useState(false)
  const query = useDeskQuery<WaveDetail>('waves/' + id)
  const act = useMutation({
    retry: false, gcTime: 0,
    mutationFn: (action: string) => {
      const w = query.data
      if (!w || w.id !== id) throw Error()
      if (action === 'schedule' && !(Date.parse(runAt) > Date.now())) throw Error('invalid time')
      if (action === 'rollback') return waveAction('', { kind: 'rollback', parentId: id, size: w.size, reason })
      return waveAction('/' + id + '/' + action, { position: w.position, digest: w.digest, confirmation: confirm, runAt: action === 'schedule' ? new Date(runAt).toISOString() : undefined })
    },
    onSuccess: w => {
      if (w.id !== id) navigate('?wave=' + w.id)
    },
    onSettled: () => {
      setConfirm(''); setChecked(false)
      return cache.invalidateQueries({ queryKey: ['release-desk'] })
    },
  })
  const w = query.data
  if (!w || w.id !== id || query.isError) return <p role="status">{t(query.isPending ? 'common.loading' : deskError(query.error))}</p>
  const mine = viewer === w.ownerId
  const selfReview = mine && w.orders.length > 0 && w.orders.every(row => row.canSelfReview === true)
  const busy = query.isFetching || act.isPending
  const executable = mine && ['ready', 'paused', 'blocked'].includes(w.state) && w.orders[w.position]?.state === 'ready'
  const inverse = mine && w.kind !== 'rollback' && ['verified', 'paused', 'blocked', 'cancelled'].includes(w.state) && w.orders.some(x => ['verified', 'failed'].includes(x.state))
  return <Panel title={'#' + w.id + ' · ' + w.environment + ' · ' + t('desk.kind.' + w.kind)} bodyClassName="space-y-4 text-sm"
    actions={<Button variant="outline" size="sm" disabled={query.isFetching} onClick={() => void query.refetch()}><RefreshCw />{t('common.refresh')}</Button>}>
    <div className="flex flex-wrap items-center gap-3">
      <strong>{w.state === 'scheduled' ? t('fleet.scheduled') : t(['guide.' + w.state, 'desk.state.' + w.state, 'gitRelease.unknown'])}</strong>
      <progress className="max-w-full flex-1" value={w.position} max={w.orders.length} />
      <span>{w.position} / {w.orders.length}</span>
      {!!w.parentId && <Link className="underline" to={'?wave=' + w.parentId}>{t('desk.sourceOrder')} #{w.parentId}</Link>}
    </div>
    <p className="break-words">{w.orders[0]?.reason} · {t('gitRelease.requester')} #{w.ownerId} · {w.digest.slice(0, 12)}</p>
    {w.runAt && w.state === 'scheduled' && <p role="status">{t('fleet.nextTime')} · {new Date(w.runAt).toLocaleString()} · {Intl.DateTimeFormat().resolvedOptions().timeZone}</p>}
    <ol className="divide-y rounded-lg border px-4">
      {w.orders.map((o, index) => <li key={o.id} className="space-y-2 py-3">
        <div className="flex flex-wrap items-center gap-3">
          <strong>{index + 1}. {o.instanceName}</strong>
          {w.nodes?.[index] && <span>Worker #{w.nodes[index]}</span>}
          <span className="text-muted-foreground">{!index ? t('guide.canary') : t('guide.batch') + ' ' + batchIndex(w,index)}</span>
          <span>{t(['desk.state.' + o.state, 'gitRelease.unknown'])}</span>
          {o.needsSync && <span className="rounded bg-warning-weak px-2 py-1 text-warning-ink">{t('desk.needsSync')}</span>}
          <Link className="ml-auto underline" to={'/gitops/workbench?target=' + o.instanceId + '&order=' + o.id}>#{o.id} · {t('desk.open')}</Link>
        </div>
        {o.state === 'verified' && o.receipt && <div className="font-mono text-xs break-all">{t('guide.receipt')} · {o.receipt.slice(0, 16)}</div>}
        <Files order={o} />
      </li>)}
    </ol>
    {w.state === 'review' && (mine && !selfReview ? <p>{t('desk.waitReview')}</p> : reviewer && <>
      {selfReview && <p className="text-warning-ink">{t('approvals.selfReview')}</p>}
      <label className="flex items-center gap-2"><input type="checkbox" checked={checked} onChange={e => setChecked(e.target.checked)} />{t('desk.reviewSafe')}</label>
      <Button disabled={busy || !checked} onClick={() => act.mutate('approve')}>{t('desk.approve')}</Button>{' '}
      <Button variant="outline" disabled={busy} onClick={() => act.mutate('reject')}>{t('desk.reject')}</Button>
    </>)}
    {w.state === 'blocked' && <p role="alert" className="text-danger-ink">{t('guide.failed')}</p>}
    {executable && <div className="space-y-3 rounded-md bg-warning-weak p-4 text-warning-ink">
      <p>{t('guide.warning')}</p>
      {w.environment==='test' && w.kind==='test' && w.orders[w.position]?.reviewerId && w.state!=='blocked' &&
        <div className="flex flex-wrap items-end gap-2">
          <label className="grid gap-1">{t('fleet.nextTime')} · {Intl.DateTimeFormat().resolvedOptions().timeZone}
            <Input type="datetime-local" step="1" value={runAt} onChange={e => setRunAt(e.target.value)}/>
          </label>
          <Button variant="outline" disabled={busy || !w.confirmation || confirm!==w.confirmation || !Number.isFinite(Date.parse(runAt))} onClick={() => act.mutate('schedule')}>{t('fleet.schedule')}</Button>
        </div>}
      <Field label={t('desk.typeName', { name: w.confirmation })} value={confirm} onChange={setConfirm} disabled={busy} />
      <Button disabled={busy || !w.confirmation || confirm !== w.confirmation} variant={w.environment === 'prod' ? 'destructive' : 'default'}
        onClick={() => act.mutate('next')}>{t(w.position ? 'guide.next' : 'guide.first')}<ArrowRight /></Button>
    </div>}
    {mine && <div className="flex flex-wrap gap-2">
      {['running','ready','scheduled'].includes(w.state) && <Button variant="outline" disabled={busy} onClick={() => act.mutate('pause')}>{t('guide.pause')}</Button>}
      {['ready','review','paused','blocked','scheduled'].includes(w.state) && <Button variant="ghost" disabled={busy} onClick={() => act.mutate('cancel')}>{t('guide.cancel')}</Button>}
    </div>}
    {inverse && <div className="space-y-2 border-t pt-4">
      <p>{t('guide.inverseHint')}</p>
      <Field label={t('desk.reason')} value={reason} onChange={setReason} />
      <Button variant="outline" disabled={busy || reason.trim().length < 4 || !validConfigText(reason)} onClick={() => act.mutate('rollback')}>{t('guide.inverse')}</Button>
    </div>}
    {act.isPending && <p role="status">{t('guide.wait')}</p>}
    {act.isError && <p role="alert">{t(deskError(act.error))}</p>}
  </Panel>
}

function Composer({ plane, target, workspace }: { plane: Deployment; target: number; workspace: number }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [pinned, setPinned] = useState(false)
  const [spread, setSpread] = useState(false)
  const [paths,setPaths] = useState('')
  const source = useDeskQuery<{ state:string; mirror:boolean; revision:number; commit:string }>('revision', pinned)
  const names = paths.split(/\r?\n/).map(x => x.trim()).filter(Boolean)
  const [stage, setStage] = useState(false)
  const prod = stage || plane.role === 'production'
  const [anchor, setAnchor] = useState(target)
  const [rest, setRest] = useState<{ id: number; name: string; nodeId: number }[]>([])
  const first = useInstance(anchor)
  const list = useGitOpsWorkspaces(1)
  const [selected, setSelected] = useState(workspace)
  const branch = useGitOpsWorkspace(selected)
  const [size, setSize] = useState(1)
  const [file, setFile] = useState<File>()
  const [reason, setReason] = useState('')
  const history = useDeskQuery<{ items: Wave[] }>('waves?target=' + anchor, !!anchor)
  const targets = [...(first.data?.id === anchor ? [first.data] : []), ...rest]
  const create = useMutation({
    gcTime: 0, retry: false, mutationFn: async () => {
      const ids = targets.map(x => x.id)
      if (prod) {
        if (!file || file.size > 262144) throw Error()
        const proof = JSON.parse(await file.text())
        if (proof?.claims?.format !== (stage ? 'jm-test-receipt-v1' : 'jm-staging-receipt-v1') || !proof.signature) throw Error()
        if (ids.length === 1) {
          const row = await orderAction('orders', { kind: 'promote', proof, target: anchor, reason })
          return '/gitops/workbench?target=' + anchor + '&order=' + row.id
        }
        return '?wave=' + (await waveAction('', { targets: ids, kind: 'promote', proof, size, reason, spread })).id
      }
      if (pinned) {
        const req = { kind:'test', reason, commit:source.data?.commit, sourceRevision:source.data?.revision, paths:names }
        if (ids.length===1) {
          const row=await orderAction('orders',{ ...req,target:anchor })
          return '/gitops/workbench?target='+anchor+'&order='+row.id
        }
        return '?wave='+(await waveAction('',{...req,targets:ids,spread,size})).id
      }
      return '?wave=' + (await waveAction('', { targets: ids, kind: 'test', size, reason, spread, workspaceId: selected, commit: branch.data?.headCommit })).id
    }, onSuccess: url => navigate(url),
  })
  const ready = prod ? (stage || plane.trusted) && !!file : pinned ? !source.isFetching && !source.isError && source.data?.state==='ready' && !!source.data?.commit && names.length>0 && names.length<=256 : branch.data?.id === selected && branch.data?.state === 'ready' && rest.length > 0 && !branch.isError
  return <>
    <Panel title={t('guide.scope')} bodyClassName="space-y-4 text-sm">
      {plane.role === 'development' && <label className="flex items-center gap-2">
        <input type="checkbox" checked={stage} disabled={create.isPending} onChange={e => { setStage(e.target.checked); setRest([]); setFile(undefined) }} />
        {t('privateAccess.stage')}
      </label>}
      {!prod && <label className="flex items-center gap-2"><input type="checkbox" checked={pinned} disabled={create.isPending} onChange={e => setPinned(e.target.checked)} />{t('fleet.pinned')}</label>}
      <p>{t(prod ? 'guide.proofHelp' : pinned ? 'fleet.pinnedHint' : 'guide.shared')}</p>
      <fieldset disabled={create.isPending} className="min-w-0 space-y-4">
        <InstancePicker ariaLabel={t('guide.canary')} value={anchor || null} valueLabel={first.data?.name}
          placeholder={t('guide.canary')} onChange={id => { setAnchor(id || 0); setRest([]) }} />
        <ol className="divide-y">{targets.map((x, index) => <li key={x.id} className="flex items-center gap-3 py-2">
          <strong>{index + 1}. {x.name}</strong><span className="text-muted-foreground">Worker #{x.nodeId}</span>
          {!index ? <span>{t('guide.canary')}</span> : <Button size="sm" variant="ghost" aria-label={t('guide.remove') + x.name} onClick={() => setRest(rest.filter(y => y.id !== x.id))}><X /></Button>}
        </li>)}</ol>
        {!!anchor && targets.length < 32 && <InstancePicker ariaLabel={t('guide.add')} value={null} placeholder={t('guide.add')}
          onChange={(_, x) => { if (x && !targets.some(y => y.id === x.id)) setRest([...rest, { id: x.id, name: x.name, nodeId: x.nodeId }]) }} />}
        {prod ? <label className="block">{t(stage || plane.trusted ? 'guide.proof' : 'guide.untrusted')}
          <Input type="file" accept=".json" disabled={!stage && !plane.trusted} onChange={e => setFile(e.target.files?.[0])} /></label> :
          pinned ? <div className="space-y-3 rounded-md border p-3">
            <div className="flex flex-wrap items-center gap-2">
              <strong>{t(source.data?.mirror ? 'fleet.mirror' : 'fleet.origin')}</strong>
              <code className="break-all">{source.data?.commit || source.data?.state}</code>
              <Button variant="outline" size="sm" onClick={() => void source.refetch()}>{t('common.refresh')}</Button>
            </div>
            <label className="grid gap-1">{t('fleet.paths')}
              <textarea className="min-h-24 w-full rounded-md border bg-background p-2 font-mono text-sm" value={paths} onChange={e => setPaths(e.target.value)} />
            </label>
          </div> :
          <div className="flex flex-wrap items-center gap-2"><NativeSelect aria-label={t('desk.baseWorkspace')} value={selected} onChange={e => setSelected(Number(e.target.value))}>
            <NativeSelectOption value={0}>{t('desk.baseWorkspace')}</NativeSelectOption>
            {list.data?.items.map(w => <NativeSelectOption key={w.id} value={w.id}>#{w.id} · {w.branch}</NativeSelectOption>)}
          </NativeSelect><span>{branch.data?.headCommit.slice(0, 12)}</span></div>}
        {targets.length>1 && <label className="flex gap-2"><input type="checkbox" checked={spread} onChange={e=>setSpread(e.target.checked)}/>{t('fleet.spread')}</label>}
        <label className="flex flex-wrap items-center gap-3">{t('guide.size')}
          <NativeSelect value={size} onChange={e => setSize(Number(e.target.value))}>{Array.from({length:10}, (_, i) => <NativeSelectOption key={i} value={i+1}>{i+1}</NativeSelectOption>)}</NativeSelect>
        </label>
        <Field label={t('desk.reason')} value={reason} onChange={setReason} placeholder={t('desk.reasonHint')} />
        <Button disabled={!ready || !anchor || first.isError || first.data?.id !== anchor || reason.trim().length < 4 || !validConfigText(reason)} onClick={() => create.mutate()}>{t('guide.plan')}</Button>
      </fieldset>
      {create.isError && <p role="alert">{t(deskError(create.error))}</p>}
    </Panel>
    {!!anchor && <Panel title={t('guide.history')} bodyClassName="grid gap-2 text-sm">
      {history.isError ? <p role="alert">{t(deskError(history.error))}</p> : !history.data?.items.length && <p>{t('desk.empty')}</p>}
      {history.data?.items.map(w => <Link className="underline" key={w.id} to={'?wave=' + w.id}>#{w.id} · {t('desk.kind.' + w.kind)} · {t(['guide.' + w.state, 'desk.state.' + w.state, 'gitRelease.unknown'])}</Link>)}
    </Panel>}
  </>
}

export default function GitOpsFleetPage() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const plane = useDeskQuery<Deployment>('deployment')
  const wave = Number(params.get('wave'))
  return <PageShell>
    <PageHeader title={t('nav.gitFleet')} description={t('guide.fleetHint')} />
    <div className="flex gap-4 text-sm"><Link className="underline" to="/gitops/guide">{t('nav.gitGuide')}</Link>
      {!!wave && <Link className="underline" to="/gitops/fleet">{t('guide.scope')}</Link>}</div>
    {plane.isError ? <p role="alert">{t(deskError(plane.error))}</p> : !plane.data ? <p>{t('common.loading')}</p>
      : wave ? <WaveView key={wave} id={wave} /> : <Composer plane={plane.data} target={Number(params.get('target')) || 0} workspace={Number(params.get('workspace')) || 0} />}
  </PageShell>
}
