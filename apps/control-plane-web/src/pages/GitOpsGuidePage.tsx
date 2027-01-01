import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ArrowRight, Check, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { NativeSelect, NativeSelectOption } from '@jianmanager/ui/components/native-select'
import { Panel } from '@jianmanager/ui/components/panel'
import api from '@/api/client'
import { useNodes } from '@/api/nodes'
import { useInstance } from '@/api/instances'
import { useCreateSnapshot } from '@/api/snapshots'
import { useCreateImportPreview, useSampleDrift } from '@/api/gitOpsImport'
import { validBranchName } from '@/api/gitHubSource'
import { useCreateGitOpsWorkspace, useGitOpsWorkspaces } from '@/api/gitOpsWorkspace'
import { deskError, deskRoot, useDeskQuery, type Deployment } from '@/api/releaseDesk'
import { InstancePicker } from '@/components/instances/InstancePicker'
import AddNodeDialogContainer from '@/components/nodes/AddNodeDialogContainer'
import ImportServerWizard from '@/components/provision/ImportServerWizard'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { Field } from './gitops/WorkspaceUI'
import ImportReview from './gitops/ImportReview'

type Course = { node: number; id: number; step: number; batch: number }
type Progress = {
  platform?: string
  instanceId: number; nodeId: number; environment: string; configured: boolean; inScope: boolean
  source?: string; snapshotId?: number; other?: number; managed: number; checked: number; published?: number; reverted?: number
}
const clean: Course = { node: 0, id: 0, step: 0, batch: 0 }
function restore(key: string): Course {
  try {
    const { node, id, step, batch } = JSON.parse(localStorage.getItem(key) ?? '{}')
    if ([node,id,step,batch].every(v => Number.isSafeInteger(v) && v >= 0)) return { node, id, step, batch }
  } catch { /* Persistent storage is optional. */ }
  return clean
}

function Baseline({ status }: { status: Progress }) {
  const { t } = useTranslation()
  const cache = useQueryClient()
  const [selected, setSelected] = useState(0)
  const [branch, setBranch] = useState('')
  const [names, setNames] = useState<string[]>([])
  const create = useCreateGitOpsWorkspace()
  const list = useGitOpsWorkspaces(1)
  const ws = list.data?.items.find(x => x.id === selected && x.state === 'ready' && x.headCommit === status.source)
  const path = deskRoot + 'guide/' + status.instanceId
  const scan = useMutation({ retry: false, gcTime: 0, mutationFn: async () =>
    (await api.get<{ paths: string[] | null; jars: string[] | null; omitted: number }>(path + '/inventory', { timeout: 120000 })).data })
  const draft = useMutation({
    retry: false, gcTime: 0, mutationFn: async (digest: string) => {
      if (!ws) throw Error()
      const result = (await api.post<{ paths: string[]; digest: string; revision: number }>(path + '/draft', {
        workspaceId: ws.id, revision: ws.revision, nodeId: status.nodeId, digest,
        paths: names.filter(n => !n.endsWith('.jar')), jars: names.filter(n => n.endsWith('.jar')),
      }, { timeout: 300000 })).data
      if (!result?.digest || !result.paths?.length || digest && (digest !== result.digest || result.revision <= ws.revision)) throw Error()
      return { ...result, saved: !!digest, id: ws.id }
    }, onSuccess: result => { if (result.saved) return cache.invalidateQueries({ queryKey: ['gitops', 'workspaces'] }) },
  })
  const err = scan.error || draft.error || create.error || list.error
  return <details className="space-y-3 border-t pt-3">
    <summary className="cursor-pointer font-medium">{t('guide.collect')}</summary>
    <p>{t('guide.limit')}</p>
    <fieldset disabled={draft.isPending || scan.isPending || create.isPending} className="min-w-0 space-y-3">
      <div className="flex flex-wrap items-end gap-2">
        <Field label={t('gitOps.branch')} value={branch} onChange={setBranch} placeholder="draft/server-a" />
        <Button variant="outline" disabled={!validBranchName(branch)} onClick={() => create.mutate(branch, { onSuccess: v => { draft.reset(); setSelected(v.id) } })}>{t('gitOps.checkoutWorkspace')}</Button>
      </div>
      <NativeSelect aria-label={t('desk.baseWorkspace')} value={selected} onChange={e => { draft.reset(); setSelected(Number(e.target.value)) }}>
        <NativeSelectOption value={0}>{t('desk.baseWorkspace')}</NativeSelectOption>
        {list.data?.items.filter(x => x.state === 'ready' && x.headCommit === status.source).map(x => <NativeSelectOption key={x.id} value={x.id}>#{x.id} · {x.branch}</NativeSelectOption>)}
      </NativeSelect>
      <Button variant="outline" disabled={!ws} onClick={() => { draft.reset(); setNames([]); scan.mutate() }}>{t('guide.scan')}</Button>
      {scan.data && <>
        <p>{t('guide.omitted', { n: scan.data.omitted })}</p>
        <div className="grid max-h-60 gap-2 overflow-auto rounded border p-3">
          {[...scan.data.paths ?? [], ...scan.data.jars ?? []].map(n => <label key={n} className="flex items-center gap-2 break-all">
            <input type="checkbox" checked={names.includes(n)} onChange={e => { draft.reset(); setNames(e.target.checked ? [...names,n] : names.filter(x => x !== n)) }} />{n}
          </label>)}
        </div>
        <Button disabled={!ws || !names.some(n => !n.endsWith('.jar'))} onClick={() => draft.mutate('')}>{t('guide.preview')}</Button>
      </>}
      {draft.data && <div className="space-y-2">
        {draft.data.paths.map(n => <p key={n} className="font-mono text-xs break-all">{n}</p>)}
        <p>SHA256 · {draft.data.digest.slice(0, 16)}</p>
        {draft.data.saved ? <Link className="underline" to={'/gitops/workspaces?workspaceId=' + draft.data.id}>{t('guide.saved')}</Link> :
          <Button disabled={!ws} onClick={() => draft.mutate(draft.data.digest)}>{t('guide.save')}</Button>}
      </div>}
    </fieldset>
    {!!err && <p role="alert">{t(deskError(err))}</p>}
  </details>
}

function CourseView({ mode, plane, storage }: { mode: string; plane: Deployment; storage: string }) {
  const { t } = useTranslation()
  const external = mode !== 'start'
  const prod = plane.role === 'production'
  const [course, update] = useState(() => restore(storage + mode))
  const other = external ? restore(storage + (mode === 'a' ? 'b' : 'a')) : clean
  const [dialog, setDialog] = useState('')
  const [env, setEnv] = useState(prod ? 'prod' : 'test')
  const [platform, setPlatform] = useState('paper')
  const [confirm, setConfirm] = useState('')
  const save = (v: Course) => {
    update(v)
    try { localStorage.setItem(storage + mode, JSON.stringify(v)) } catch { /* Continue without storage. */ }
  }
  const { node, id } = course
  const nodes = useNodes({ enabled: external, refetchInterval: 15000 })
  const machine = nodes.data?.find(v => v.id === node)
  const connected = !!machine && machine.status === 1 && machine.tunnelConnected && !machine.maintenance && !nodes.isError && node !== other.node
  const instance = useInstance(id)
  const live = useDeskQuery<Progress>('guide/' + id, !!id)
  const status = !live.isError && !instance.isError && live.data?.instanceId === id && instance.data?.id === id &&
    live.data.nodeId === instance.data.nodeId && (!external || node === instance.data.nodeId) ? live.data : undefined
  const supported = ['paper','folia','purpur','spigot','vanilla','fabric','quilt','forge','neoforge','bedrock']
  const known = status?.platform && supported.includes(status.platform) ? status.platform : ''
  const otherProxy = instance.data?.role === 'proxy' && !!instance.data.importedProxyKind && instance.data.importedProxyKind !== 'velocity'
  const bound = status?.inScope && status.configured
  const completeProxy = status?.inScope && !!status.environment && !status.configured && instance.data?.role === 'proxy'
  const bindingEnv = status?.environment || env
  const backup = useCreateSnapshot(id)
  const drift = useSampleDrift()
  const preview = useCreateImportPreview()
  const refresh = () => { if (external) void nodes.refetch(); if (id) { void instance.refetch(); void live.refetch() } }
  const bind = useMutation({ retry: false, mutationFn: () => api.post(deskRoot + 'guide/' + id + '/bind',
    { nodeId: status?.nodeId, environment: bindingEnv, name: confirm, platform: instance.data?.role === 'proxy' ? instance.data.importedProxyKind || 'velocity' : known || platform }), onSuccess: refresh })
  const consistent = status && status.managed > 0 && status.managed === status.checked
  const release = prod || status?.environment === 'staging' ? 'promote' : status?.environment === 'dev' ? 'dev' : 'test'
  const steps = [...(external ? ['worker'] : []), 'instance', 'backup', 'source', 'adopt', 'check', release, ...(release === 'test' ? ['restore'] : [])]
  const checks: Record<string, boolean> = { worker: connected, instance: !!bound, backup: !!status?.snapshotId, source: !!status?.source,
    adopt: !!status?.managed, check: !!consistent, test: !!status?.published, restore: !!status?.reverted }
  const first = steps.findIndex(k => !checks[k])
  const limit = first < 0 ? steps.length - 1 : first
  const pos = Math.min(limit, course.step)
  const step = steps[pos]!
  const pending = bind.isPending || backup.isPending || preview.isPending || drift.isPending
  const error = bind.error || backup.error || preview.error || drift.error || live.error || instance.error || (external && nodes.error)
  const pick = (target: number) => { setConfirm(''); bind.reset(); backup.reset(); drift.reset(); preview.reset(); save({ ...course, id: target, batch: 0, step: external ? 1 : 0 }) }
  return <div className="grid items-start gap-4 lg:grid-cols-[15rem_minmax(0,1fr)]">
    <nav className="space-y-1 rounded-lg border p-3 text-sm" aria-label={t('nav.gitGuide')}>
      <p className="mb-3 px-2 text-xs text-muted-foreground">{t('guide.' + plane.role)} · {pos + 1} / {steps.length}</p>
      {steps.map((k, i) => <button key={k} type="button" aria-current={i === pos ? 'step' : undefined}
        className="flex w-full items-center gap-3 rounded-md p-2 text-left hover:bg-muted disabled:opacity-50 aria-current:bg-muted aria-current:font-semibold"
        disabled={pending || i > limit} onClick={() => save({ ...course, step: i })}>
        <span className="flex size-6 shrink-0 items-center justify-center rounded-full border">{checks[k] && i <= limit ? <Check className="size-4 text-success-ink" /> : i + 1}</span>
        {t('guide.' + k)}</button>)}
      <Button variant="ghost" size="sm" disabled={pending} onClick={() => { pick(0); save(clean) }}>{t('guide.reset')}</Button>
    </nav>
    <Panel title={(pos + 1) + '. ' + t('guide.' + step)} bodyClassName="space-y-4 text-sm"
      actions={<Button size="sm" variant="outline" disabled={pending || live.isFetching} onClick={refresh}><RefreshCw />{t('guide.recheck')}</Button>}>
      {status && <p className="font-mono text-xs break-all text-muted-foreground">Worker #{status.nodeId} · {status.environment || '—'} · {instance.data?.name} #{id}</p>}
      <p className="leading-6">{t('guide.' + step + 'Hint')}</p>
      {step === 'worker' && <>
        <p className="rounded-md bg-warning-weak p-3 text-warning-ink">{t(plane.secureWorker ? 'guide.tls' : 'guide.insecure')}</p>
        <Button variant="outline" disabled={!plane.secureWorker} onClick={() => setDialog('add')}>{t('guide.enroll')}</Button>
        <NativeSelect aria-label={t('guide.worker')} value={node} onChange={e => { pick(0); save({ ...clean, node: Number(e.target.value) }) }}>
          <NativeSelectOption value={0}>{t('guide.chooseWorker')}</NativeSelectOption>
          {nodes.data?.map(v => <NativeSelectOption key={v.id} value={v.id} disabled={other.node === v.id}>#{v.id} · {v.name}</NativeSelectOption>)}
        </NativeSelect>
        {!!node && <p role="status">{t(connected ? 'guide.connected' : 'guide.offline')}</p>}
        {dialog === 'add' && <AddNodeDialogContainer open secure onClose={() => { setDialog(''); refresh() }} />}
      </>}
      {step === 'instance' && <>
        {external && <Button variant="outline" disabled={!connected} onClick={() => setDialog('import')}>{t('guide.import')}</Button>}
        {dialog === 'import' && <ImportServerWizard open initialNodeId={node} onClose={() => setDialog('')} onImported={x => { setDialog(''); pick(x) }} />}
        <InstancePicker ariaLabel={t('desk.target')} nodeIdFilter={external ? node : undefined} value={id || null}
          valueLabel={instance.data?.name} placeholder={t('desk.choose')} onChange={v => pick(v ?? 0)} />
        {status && !bound && <div className="space-y-3">
          <p role="alert" className="text-warning-ink">{t('guide.binding')}</p>
          <Link className="underline" to={'/instances/' + id}>{t('guide.inspect')}</Link>
          {otherProxy && <p role="alert">{t('fleet.nonVelocity')}</p>}
          {(!status.environment || completeProxy) && instance.data?.status === 'STOPPED' && <fieldset disabled={pending} className="min-w-0 space-y-3">
            <NativeSelect aria-label={t('guide.environment')} disabled={!!status.environment} value={bindingEnv} onChange={e => setEnv(e.target.value)}>
              {(prod ? ['prod'] : ['test','dev','staging']).map(v => <NativeSelectOption value={v} key={v}>{v}</NativeSelectOption>)}
            </NativeSelect>
            {instance.data.role !== 'proxy' && <NativeSelect aria-label={t('guide.platform')} value={known || platform} disabled={!!known} onChange={e => setPlatform(e.target.value)}>
              {supported.map(v => <NativeSelectOption key={v} value={v}>{({paper:'Paper',folia:'Folia',neoforge:'NeoForge'} as Record<string,string>)[v] ?? v[0]!.toUpperCase()+v.slice(1)}</NativeSelectOption>)}
            </NativeSelect>}
            <Field label={t('desk.typeName', { name: instance.data.name })} value={confirm} onChange={setConfirm} />
            <Button disabled={confirm !== instance.data.name} onClick={() => bind.mutate()}>{t('guide.bind')}</Button>
          </fieldset>}
        </div>}
      </>}
      {step === 'backup' && (status?.snapshotId ? <p>{t('guide.complete')} #{status.snapshotId}</p> :
        <Button disabled={pending || backup.isSuccess} onClick={() => backup.mutate('GitOps', { onSuccess: refresh })}>{t(backup.isSuccess ? 'guide.queued' : 'guide.make')}</Button>)}
      {step === 'source' && <>
        <Link className="underline" to="/gitops/source">{t('nav.gitHubSource')}</Link>
        <p className="font-mono break-all">{status?.source || t('guide.noSource')}</p>
        {status?.source && !status.managed && <Baseline key={id + status.source} status={status} />}
      </>}
      {step === 'adopt' && status && <>
        <p>{t('guide.count', { n: status.managed })}</p>
        <Button variant="outline" disabled={pending || !status.source} onClick={() => preview.mutate({ sourceId: 1, sourceType: 'instance_git',
          environment: status.environment, instanceId: id, revision: status.source! }, { onSuccess: v => save({ ...course, batch: v.id }) })}>{t('guide.previewGit')}</Button>
        {!!course.batch && <><ImportReview key={course.batch} batchId={course.batch} canWrite />
          <Button asChild variant="outline"><Link to={'/gitops/managed?instanceId=' + id + '&batchId=' + course.batch}>{t('guide.manage')}</Link></Button></>}
      </>}
      {!!status?.other && ['check','adopt'].includes(step) && <p className="text-warning-ink">{t('guide.other', { n: status.other })}</p>}
      {step === 'check' && status && <>
        <p>{t('guide.sample', { n: status.checked, total: status.managed })}</p>
        <div className="flex flex-wrap items-center gap-3">
          <Button disabled={pending} onClick={() => drift.mutate(id, { onSettled: refresh })}>{t('guide.sampling')}</Button>
          <Link className="underline" to={'/gitops/drift?instanceId=' + id}>{t('nav.gitDrift')}</Link>
        </div>
      </>}
      {['test','dev','promote','restore'].includes(step) && <>
        {status?.published && <p>{t('guide.receipt')} #{status.published}</p>}
        {step === 'restore' && status?.reverted && <p>{t('guide.restored')} #{status.reverted}</p>}
        <Button asChild><Link to={(release === 'promote' ? '/gitops/fleet' : '/gitops/workbench') + '?target=' + id + (step === 'restore' ? '&order=' + status?.published : '')}>{t(release === 'promote' ? 'nav.gitFleet' : 'nav.releaseDesk')}<ArrowRight /></Link></Button>
        {step === 'test' && <p>{t('guide.proofHelp')}</p>}
        {step === 'dev' && <Link className="ml-3 underline" to="/gitops/manifests">{t('nav.gitManifests')}</Link>}
      </>}
      {!!error && <p role="alert" className="text-danger-ink">{t(deskError(error))}</p>}
      {pos < steps.length - 1 && <div className="flex justify-end border-t pt-3">
        <Button disabled={pending || !checks[step] || live.isFetching} onClick={() => save({ ...course, step: pos + 1 })}>
          {t('guide.continue')} · {t('guide.' + steps[pos + 1])}<ArrowRight />
        </Button>
      </div>}
    </Panel>
  </div>
}

export default function GitOpsGuidePage() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const owner = useAuthStore(s => s.claimsUserId)
  const admin = usePermissionsStore(s => s.isPlatformAdmin)
  const query = useDeskQuery<Deployment>('deployment')
  const mode = params.get('mode') === 'external' ? params.get('slot') === 'b' ? 'b' : 'a' : 'start'
  const storage = 'jm-guide-v1-' + owner + '-' + query.data?.role + '-'
  return <PageShell>
    <PageHeader title={t('nav.gitGuide')} description={t('guide.intro')} />
    <div className="flex flex-wrap gap-2">
      {['start','a','b'].map(x => <Button asChild key={x} variant={mode === x ? 'default' : 'outline'} size="sm">
        <Link to={x === 'start' ? '/gitops/guide' : '?mode=external&slot=' + x}>{t('guide.' + x)}</Link></Button>)}
    </div>
    {query.isError || !admin ? <p role="alert">{t('guide.denied')}</p> : !query.data ? <p>{t('common.loading')}</p> :
      <CourseView key={storage + mode} mode={mode} plane={query.data} storage={storage} />}
    {query.data && <details className="rounded-md border p-4 text-sm">
      <summary className="cursor-pointer font-medium">{t('guide.split')}</summary>
      <p className="mt-3 leading-6">{t('guide.splitHint')}</p>
      {query.data.publicKey && <p className="mt-3">{t('guide.public')} <code className="select-all break-all">{query.data.publicKey}</code></p>}
      {query.data.role === 'production' && <p>{t(query.data.trusted ? 'guide.proof' : 'guide.untrusted')}</p>}
    </details>}
  </PageShell>
}
