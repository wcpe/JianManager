import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { RefreshCw, Archive, ShieldCheck, FileDiff } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { InstancePicker } from '@/components/instances/InstancePicker'
import { useAuthStore } from '@/stores/auth'
import api from '@/api/client'
import { deskRoot, useDeskQuery, droppedFiles, type Uploaded, type Value } from '@/api/releaseDesk'
import { Field } from './WorkspaceUI'
import { DeskDiff } from './DeskImport'

type WindowRecord = {
  canSelfReview?: boolean
  id: number; instanceId: number; gatewayId: number; revision: number; ownerId: number; reviewerId?: number
  busy?: string; targetName: string; gateName: string; reason: string; failure?: string; state: string
  fresh: boolean; blocked: boolean; rollable: boolean; joined: number; denied: number
  edgeOnline: number | null; online: number | null; closedAt?: string; createdAt: string; finishedAt?: string
  snapshotId?: number; restorePoint?: number; orderId?: number
}
type Bundle = {digest: string; files: {path: string; before: Value; after: Value}[]; orderId?: number}

function BundleForm({ row, open }: { row: WindowRecord; open: (id: number) => void }) {
  const { t } = useTranslation()
  const [files, setFiles] = useState<Uploaded[]>([])
  const [selectionFailed, setSelectionFailed] = useState(false)
  const cache = useQueryClient()
  const upload = useMutation({
    retry: false, gcTime: 0,
    mutationFn: async (digest: string) => {
      const data = new FormData()
      data.append('meta', JSON.stringify({ target: row.instanceId, revision: row.revision, paths: files.map(x => x.path), digest }))
      for (const f of files) data.append('file', f.file, f.file.name)
      const out = (await api.post<Bundle>(deskRoot + 'windows/' + row.id + '/bundle', data, { timeout: 300000 })).data
      if (!out?.digest || !out.files?.length || (digest && (digest !== out.digest || !out.orderId))) throw Error()
      return out
    },
    onSuccess: out => {
      if (out.orderId) {
        void cache.invalidateQueries({queryKey:['release-desk']})
        open(out.orderId)
      }
    },
  })
  const preview = upload.data
  function select(v: Uploaded[]) { setSelectionFailed(false); setFiles(v); upload.reset() }
  return <div className="min-w-0 space-y-3 border-t pt-4">
    <strong className="flex items-center gap-2"><FileDiff className="size-4" />{t('window.bundle')}</strong>
    <p>{t('window.inverse')}</p>
    <label className="grid cursor-pointer gap-2 rounded-md border border-dashed bg-muted/40 p-4"
      onDragOver={e => e.preventDefault()} onDrop={e => {
        e.preventDefault()
        if (!upload.isPending) void droppedFiles(e.dataTransfer).then(select).catch(() => { select([]); setSelectionFailed(true) })
      }}>
      {t('window.drop')}
      <input type="file" multiple disabled={upload.isPending} onChange={e => select(Array.from(e.target.files ?? []).map(file => ({ file, path:file.webkitRelativePath || file.name })))} />
    </label>
    {files.length > 0 && <p className="break-all">{files.map(x => x.path).join(' · ')}</p>}
    {preview && <div className="divide-y rounded-md border px-3">
      {preview.files.map(f => <details key={f.path} className="space-y-2 py-2" open>
        <summary className="cursor-pointer break-all">{f.path}</summary>
        {f.after.jar ? <div className="grid min-w-0 gap-2 md:grid-cols-2">{[f.before,f.after].map((side,j) =>
          <code key={j} className="rounded bg-muted p-2 text-xs break-all">{side.jar?.plugin} {side.jar?.version ?? '—'} · {side.sha256}</code>)}</div>
          : <DeskDiff before={f.before.text ?? ''} after={f.after.text ?? ''} />}
      </details>)}
    </div>}
    {(selectionFailed || upload.error) && <p role="alert">{t('window.uploadError')}</p>}
    <Button disabled={!files.length || upload.isPending || !!preview?.orderId} onClick={() => upload.mutate(preview?.digest ?? '')}>
      {t(upload.isPending ? 'common.loading' : preview ? 'window.freeze' : 'window.diff')}
    </Button>
  </div>
}

const steps: Record<string, string[]> = {
  review: ['cancel'], approved: ['close','cancel'], draining: ['notice','stop','cancel'],
  stopped: ['backup','restore','start'], backed_up: ['restore','start'], restored: ['start'],
  running: ['open','stop'], reopened: ['finish','close'],
}

export function ServiceWindow({target, publish, open}: {target:number; publish:boolean; open:(id:number)=>void}) {
  const { t } = useTranslation()
  const viewer = useAuthStore(s => s.claimsUserId)
  const [gateway, setGateway] = useState(0)
  const [reason, setReason] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [preview,setPreview] = useState<WindowRecord>()
  const [chosen,setChosen] = useState('')
  const query = useDeskQuery<WindowRecord>('windows/target/' + target)
  const row = query.data
  const cache = useQueryClient()
  const act = useMutation({
    retry:false, gcTime:0,
    mutationFn: async (action:string) => {
      const plan = action === 'preview' || action === 'request'
      const reply = (await api.post<WindowRecord>(deskRoot + 'windows/' + (plan ? '' : row!.id + '/') + action,
        plan ? {target,gateway,reason} : {confirmation,revision:row!.revision}, {timeout:750000})).data
      if (!reply || reply.instanceId !== target || !reply.state) throw Error()
      return reply
    },
    onSuccess:(out,action) => {
      if (action === 'preview') { setPreview(out); return }
      setPreview(undefined); setConfirmation(''); setChosen('')
      void cache.invalidateQueries({queryKey:['release-desk']})
    },
    onError:() => { void query.refetch() },
  })
  const owner = row?.ownerId === viewer
  const finished = !!row?.finishedAt
  const draft = !row?.id || finished
  const busy = act.isPending || !!row?.busy || query.isFetching || query.isError
  const phrase = row?.targetName + ' + ' + row?.gateName
  const options = row && !finished ? owner ? (row.state === 'review' && row.canSelfReview ? ['approve', 'cancel'] : steps[row.state] ?? []) : row.state === 'review' ? ['approve'] : [] : []
  function enabled(action:string) {
    if (busy || !row) return false
    if (action==='cancel') return row.state==='review' || row.fresh
    if (!row.fresh) return false
    if (action==='stop') return row.online===0 && row.edgeOnline===0 && row.blocked
    if (action==='finish') return row.joined>0 && !!row.online && !!row.edgeOnline && !row.blocked
    if (action==='open'||action==='restore') return row.rollable && row.blocked
    return true
  }
  return <Panel title={t('window.title')} icon={<ShieldCheck/>} bodyClassName="space-y-4 text-sm" actions={
    <Button size="sm" variant="outline" disabled={query.isFetching} onClick={() => void query.refetch()}><RefreshCw/>{t('common.refresh')}</Button>}>
    <p className="text-muted-foreground">{t('window.scope')}</p>
    {(query.isError || act.error) && <p role="alert" className="rounded-md bg-danger-weak p-3 text-danger-ink">{t('window.error')}</p>}
    {row?.id ? <>
      <div className="flex flex-wrap items-center gap-2">
        <strong>#{row.id} · {row.gateName} → {row.targetName}</strong>
        <StatusBadge level={finished ? 'success' : 'warning'} label={t('window.states.'+row.state)}/>
        <time>{new Date(row.createdAt).toLocaleString()}</time>
        {row.busy && <span role="status">{t('common.loading')}</span>}
      </div>
      <p>{row.reason}</p>
      {!finished && <dl className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {[[t('window.edge'),row.fresh ? t(row.blocked?'window.closed':'window.available') : '—'],
          [t('window.players'),row.fresh ? (row.edgeOnline ?? '—') + ' / ' + (row.online ?? '—') : '—'],
          [t('window.counts'),row.fresh ? row.denied + ' / ' + row.joined : '—'],
          [t('window.snapshot'),row.rollable ? '#' + row.snapshotId : '—']].map(([key,v]) =>
          <div key={key} className="rounded-md bg-muted p-3"><dt className="text-muted-foreground">{key}</dt><dd className="mt-1 font-medium">{v}</dd></div>)}
      </dl>}
      {row.failure && <p role="status" className="rounded-md bg-warning-weak p-3 text-warning-ink">{t(row.failure==='AUTO_RESTORED'?'window.restoredRelease':'window.error')}</p>}
      {row.restorePoint && <p>{t('window.before')} #{row.restorePoint}</p>}
      {row.orderId && <Button variant="outline" onClick={() => open(row.orderId!)}><Archive/>{t('window.order')} #{row.orderId}</Button>}
      {row.state==='backed_up' && row.fresh && row.rollable && owner && !busy && <BundleForm row={row} key={row.revision} open={open}/>}
      {row.state==='reopened' && <p>{t('window.verify')}</p>}
      {!finished && !row.fresh && <p role="alert">{t('window.stale')}</p>}
      {options.length>0 && <div className="flex flex-wrap gap-2 border-t pt-3">
        {options.map(action => <Button key={action} variant="outline" disabled={!enabled(action)} onClick={() => {setConfirmation('');setChosen(action)}}>{t('window.actions.'+action)}</Button>)}
      </div>}
      {options.includes(chosen) && <div className="grid gap-3 rounded-lg border p-4">
        <strong>{t('window.actions.'+chosen)}</strong>
        <p>{t('window.help.'+chosen)}</p>
        <Field label={t('desk.typeName',{name:phrase})} value={confirmation} onChange={setConfirmation} disabled={busy}/>
        <Button className="justify-self-start" disabled={!enabled(chosen)||confirmation!==phrase} onClick={() => act.mutate(chosen)}>
          {t('common.confirm')} · {t('window.actions.'+chosen)}
        </Button>
      </div>}
    </> : null}
    {draft && publish && <fieldset className="grid gap-3 border-t pt-3" disabled={busy}>
      <InstancePicker ariaLabel={t('window.pick')} value={gateway || null} placeholder={t('window.pick')}
        onChange={id => {setGateway(id ?? 0);setPreview(undefined)}}/>
      <Field label={t('desk.reason')} value={reason} onChange={v => {setReason(v);setPreview(undefined)}}/>
      {preview && <p>{preview.gateName} → {preview.targetName} · {preview.edgeOnline} / {preview.online} · {t('window.needsReview')}</p>}
      <Button className="justify-self-start" disabled={!gateway || gateway===target || reason.trim().length<4} onClick={() => act.mutate(preview?'request':'preview')}>
        {t(preview?'window.request':'window.preview')}
      </Button>
    </fieldset>}
  </Panel>
}
