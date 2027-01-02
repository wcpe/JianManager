import { useState } from 'react'
import { Link } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { ArrowUpRight, Check, Copy, Download, LockKeyhole, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import { isAxiosError } from 'axios'
import api from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { Field } from './gitops/WorkspaceUI'

type Mode = 'off' | 'summary' | 'read' | 'controlled'
type DataPolicy={localOnly?:boolean;denySensitive?:boolean;blockedTools?:string[];noEgress:boolean; pausedTokens?:number[]; pausedUsers?:number[]; frozen?:string[]}
type Profile = { policy?:DataPolicy; domain: string; address: string; port: number; sources: string[]; agentSources?: string[]; mcp: Mode }
type Listener = Profile & { url: string; leaf: string; expires: string }
type Status = {
  lan?: Profile
  ready: boolean; revision: number; development: boolean; canConfirm: boolean
  active?: Listener; pending?: Listener; deadline?: string; renewalFailed: boolean
  fingerprint?: string; rootExpiry?: string
}
type Tool = { page:string;restriction?:string;handoff?:string;capability?:string;description?:string; output?:string; name: string; scope: string; operation: string; risk: string; approval: string; allowed: boolean }
const path = '/private-access'
const page = '/mcp-activity?tab=network'
function message(error: unknown) {
  const code = isAxiosError(error) && error.response?.data?.error
  if (code === 'PRIVATE_PROFILE_CHANGED') return 'privateAccess.conflict'
  if (code === 'INVALID_PRIVATE_PROFILE') return 'privateAccess.invalid'
  if (code === 'PRIVATE_LISTENER_UNAVAILABLE') return 'privateAccess.unavailable'
  return 'privateAccess.failed'
}

function ProfileForm({ disabled, onStage }: { disabled: boolean; onStage: (v: Profile) => void }) {
  const { t } = useTranslation()
  const [domain, setDomain] = useState('')
  const [address, setAddress] = useState('')
  const [agentSources, setAgentSources] = useState('')
  const [sources, setSources] = useState('')
  const [port, setPort] = useState('8443')
  return <fieldset className="min-w-0 space-y-4" disabled={disabled}>
    <p className="text-muted-foreground">{t('privateAccess.networkHint')}</p>
    <Field label={t('privateAccess.domain')} value={domain} onChange={setDomain} placeholder="panel.example.test" />
    <div className="grid gap-3 sm:grid-cols-[2fr_1fr]">
      <Field label={t('privateAccess.address')} value={address} onChange={setAddress} />
      <Field label={t('privateAccess.port')} value={port} onChange={setPort} />
    </div>
    <label className="grid gap-2">{t('privateAccess.sources')}
      <textarea className="min-h-20 rounded-md border bg-transparent p-2 font-mono" value={sources} onChange={e => setSources(e.target.value)} />
    </label>
    <label className="grid gap-2">{t('privateAccess.agents')}
      <textarea className="min-h-16 rounded-md border bg-transparent p-2 font-mono" value={agentSources} onChange={e => setAgentSources(e.target.value)} />
      <span className="text-muted-foreground">{t('privateAccess.agentsHint')}</span>
    </label>
    {domain.trim() && address.trim() && <p className="rounded bg-muted p-2 break-all">{t('privateAccess.dns')} · {domain.trim()} {address.includes(':') ? 'AAAA' : 'A'} {address.trim()}</p>}
    <Button disabled={!domain.trim() || !address.trim() || !sources.trim() || !Number.isInteger(Number(port))}
      onClick={() => onStage({ domain: domain.trim().toLowerCase(), address: address.trim(), port: Number(port), sources: sources.trim().split(/\s+/), agentSources: agentSources.trim() ? agentSources.trim().split(/\s+/) : [], mcp: 'read' })}>
      <LockKeyhole />{t('privateAccess.preview')}
    </Button>
  </fieldset>
}


type Networks = Pick<Profile, 'domain' | 'sources' | 'agentSources'>
function SourceForm({ current, busy, onSave }: { current: Listener; busy: boolean; onSave: (v: Networks) => void }) {
  const { t } = useTranslation()
  const [web, setWeb] = useState(current.sources.join('\n'))
  const [agents, setAgents] = useState(current.agentSources?.join('\n') ?? '')
  const [confirmation, setConfirmation] = useState('')
  return <details className="space-y-4 rounded-md border p-4 text-sm">
    <summary className="cursor-pointer font-medium">{t('privateAccess.editNetworks')}</summary>
    <p>{t('privateAccess.keepBrowser')}</p>
    <fieldset className="grid min-w-0 gap-4 md:grid-cols-2" disabled={busy}>
      <label className="grid gap-2">{t('privateAccess.sources')}
        <textarea className="min-h-24 rounded-md border bg-transparent p-2 font-mono" value={web} onChange={e => setWeb(e.target.value)} />
      </label>
      <label className="grid gap-2">{t('privateAccess.agents')}
        <textarea className="min-h-24 rounded-md border bg-transparent p-2 font-mono" value={agents} onChange={e => setAgents(e.target.value)} />
      </label>
      <p className="text-muted-foreground md:col-span-2">{t('privateAccess.agentsHint')}</p>
      <Field label={t('privateAccess.confirmDomain')} value={confirmation} onChange={setConfirmation} />
      <Button className="self-end" disabled={confirmation !== current.domain || !web.trim()} onClick={() => onSave({
        domain: confirmation, sources: web.trim().split(/\s+/), agentSources: agents.trim() ? agents.trim().split(/\s+/) : [],
      })}>{t('privateAccess.saveNetworks')}</Button>
    </fieldset>
  </details>
}

function Restriction({current,busy,onSave}:{current:Listener;busy:boolean;onSave:(policy:DataPolicy)=>void}){
  const {t}=useTranslation()
  const [localOnly,local]=useState(!!current.policy?.localOnly)
  const [denySensitive,restrict]=useState(!!current.policy?.denySensitive)
  const [names,deny]=useState(current.policy?.blockedTools?.join(',')??'')
  const [noEgress,block]=useState(!!current.policy?.noEgress)
  const [users,setUsers]=useState(current.policy?.pausedUsers?.join(',')??'')
  const [tokens,setTokens]=useState(current.policy?.pausedTokens?.join(',')??'')
  const [frozen,freeze]=useState(current.policy?.frozen??[])
  const [confirmation,type]=useState('')
  const ids=(v:string)=>v.trim()?v.trim().split(/[,，\s]+/).map(Number):[]
  const pausedTokens=ids(tokens)
  const valid=[...ids(users),...ids(tokens)].every(n=>n>0&&Number.isSafeInteger(n))
  return <details className="space-y-3 rounded-md border p-4 text-sm">
    <summary className="cursor-pointer font-medium">{t('opsBoard.controls')}</summary>
    <fieldset disabled={busy} className="grid min-w-0 gap-4 md:grid-cols-2">
      <label className="md:col-span-2"><input type="checkbox" checked={noEgress} onChange={e=>{block(e.target.checked);if(e.target.checked)local(false)}}/> {t('opsBoard.limit')}</label>
      <p className="text-muted-foreground md:col-span-2">{t('opsBoard.noticePolicy')}</p>
      <label><input type="checkbox" checked={localOnly} onChange={e=>{local(e.target.checked);if(e.target.checked)block(false)}}/> {t('opsBoard.local')}</label>
      <label><input type="checkbox" checked={denySensitive} onChange={e=>restrict(e.target.checked)}/> {t('opsBoard.restrict')}</label>
      <div className="md:col-span-2"><Field label={t('opsBoard.deny')} value={names} onChange={deny}/></div>
      <Field label={t('opsBoard.users')} value={users} onChange={setUsers}/>
      <Field label={t('opsBoard.tokens')} value={tokens} onChange={setTokens}/>
      <div className="flex flex-wrap gap-3 md:col-span-2">{t('opsBoard.freeze')}
        {['test','dev','staging','prod','gateway'].map(env=><label key={env}><input type="checkbox" checked={frozen.includes(env)}
          onChange={e=>freeze(e.target.checked?[...frozen,env]:frozen.filter(x=>x!==env))}/> {env}</label>)}
      </div>
      <Field label={t('opsBoard.confirmPolicy')} value={confirmation} onChange={type}/>
      <Button className="self-end" disabled={!valid||confirmation!==current.domain} onClick={()=>onSave({noEgress,localOnly,denySensitive,blockedTools:names.trim()?names.trim().split(/[,，\s]+/):[],pausedTokens,pausedUsers:ids(users),frozen})}>{t('opsBoard.savePolicy')}</Button>
    </fieldset>
  </details>
}
function Inventory({ rev }: { rev: number }) {
  const { t } = useTranslation()
  const [filter,setFilter] = useState('')
  const actor = useAuthStore(s => s.claimsUserId)
  const [token,setToken]=useState('')
  const [instance,setInstance]=useState('')
  const [scope,compare]=useState('')
  const [onlyAllowed,limit]=useState(false)
  const data = useQuery({ queryKey: ['private-tools', actor, rev,scope], retry: false, gcTime: 0,
    queryFn: async () => (await api.get<Tool[]>(path + '/tools'+scope)).data })
  const destinations=useQuery({queryKey:['private-destinations',actor,rev],gcTime:0,retry:false,
    queryFn:async()=>(await api.get<{kind:string;id:number;local:boolean;enabled:boolean;blocked:boolean}[]>(path+'/destinations')).data})
  const tools = data.data ?? []
  return <Panel title={t('privateAccess.tools') + ' · ' + tools.length} bodyClassName="space-y-3 text-sm">
    <p>{t('privateAccess.explain')}</p>
    <div className="space-y-1 rounded-md border p-3">
      <strong>{t('opsBoard.destinations')}</strong>
      <p className="text-muted-foreground">{t('opsBoard.client')}</p>
      {destinations.isError&&<p role="alert">{t('opsBoard.recheck')}</p>}
      {destinations.data?.length===0 && <p>{t('opsBoard.none')}</p>}
      {destinations.data?.map(({kind,id,local,blocked})=><p key={kind+id}>{kind} #{id} · {t('opsBoard.'+(local?'loopback':'external'))} · {t(blocked?'privateAccess.blocked':'opsBoard.conditional')}</p>)}
    </div>
    <div className="grid items-end gap-2 sm:grid-cols-3">
      <Field label={t('opsBoard.token')} value={token} onChange={v=>{setToken(v);compare('')}}/>
      <Field label={t('opsBoard.instance')} value={instance} onChange={v=>{setInstance(v);compare('')}}/>
      <Button variant="outline" disabled={![token,instance].every(v=>/^[1-9]\d*$/.test(v))} onClick={()=>compare('/'+token+'/'+instance)}>{t('opsBoard.compare')}</Button>
    </div>
    {scope&&<p>{t('coverage.detail')}</p>}
    <p>{t('coverage.boundary')}</p>
    <label className="flex items-center gap-2"><input type="checkbox" checked={onlyAllowed} onChange={e=>limit(e.target.checked)}/>{t('coverage.shown')} · {tools.filter(v=>v.allowed).length}/{tools.length}</label>
    <Input value={filter} onChange={e => setFilter(e.target.value)} placeholder={t('privateAccess.query')} aria-label={t('privateAccess.query')} />
    {data.isError && <p role="alert">{t(message(data.error))}</p>}
    <ul className="max-h-80 divide-y overflow-auto">
      {tools.filter(x => (!onlyAllowed||x.allowed)&&[x.name,x.scope,x.page,x.operation,x.description,x.capability,x.handoff].join(' ').toLowerCase().includes(filter.trim().toLowerCase())).map(x =>
        <li key={x.name} className="flex flex-wrap items-center gap-3 py-2">
          <code className="break-all">{x.name}</code><span className="text-muted-foreground">{[x.scope,x.operation,x.approval,x.risk,x.output].filter(Boolean).join(' · ')}</span>
          <span className="ml-auto">{x.allowed?t('privateAccess.enabled'):t('coverage.'+(x.restriction||'policy'))}</span>
          <div className="flex w-full flex-wrap items-center gap-2">
            <span>{x.description}</span><span className="text-muted-foreground">{x.capability}</span>
            {x.handoff&&<strong>{t('coverage.'+x.handoff)}</strong>}
            {x.page&&<Link className="ml-auto break-all underline" to={x.page.includes(':id')&&!scope?'/instances':x.page.replace(':id',instance)}>{x.page}</Link>}
          </div>
        </li>)}
    </ul>
  </Panel>
}

export default function PrivateAccess() {
  const { t } = useTranslation()
  const actor = useAuthStore(s => s.claimsUserId)
  const cache = useQueryClient()
  const key = ['private-access',actor]
  const query = useQuery<Status>({ queryKey: key, gcTime: 0, retry: false, refetchInterval: q => q.state.data?.pending ? 10000 : false,
    queryFn: async ({signal}) => (await api.get<Status>(path,{signal})).data })
  const status = query.data
  const change = useMutation({ retry: false, gcTime: 0,
    mutationFn: async ({ action, profile, mode,policy }: {action: string; profile?: Profile | Networks | {domain:string}; mode?: Mode;policy?:DataPolicy}) => {
      if (status?.revision == null) throw Error()
      const r = (await api.post<Status>(path + '/' + action, {revision: status.revision, profile, mode,policy})).data
      if (r?.revision == null || (action !== 'renew' && r.revision <= status.revision)) throw Error()
      return r
    },
    onSuccess: result => {cache.setQueryData(key,result);void query.refetch()},
    onError: () => {void query.refetch()},
  })
  const download = useMutation({ retry: false, gcTime: 0, mutationFn: async () => {
    const cert = (await api.get<string>(path + '/root', {responseType: 'text'})).data
    if (!cert.startsWith('-----BEGIN CERTIFICATE-----') || cert.includes('PRIVATE KEY')) throw Error()
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([cert])); a.download = 'jm-root.crt'; a.click()
    setTimeout(() => URL.revokeObjectURL(a.href),1000)
  } })
  const [copied,setCopied] = useState(false)
  const [request,setRequest] = useState<{mode: Mode; revision: number}>()
  const active = status?.active
  const next = status?.pending
  const busy = change.isPending || query.isFetching || query.isError
  const endpoint = active?.url + '/api/v1/mcp'
  const error = change.error || query.error || download.error
  return <PageShell>
    <PageHeader title={t('privateAccess.title')} description={t('privateAccess.description')} />
    <div className="flex flex-wrap items-center gap-3 text-sm">
      <Link className="underline" to="/mcp-activity">{t('nav.mcpActivity')}</Link>
      <Link className="underline" to="/agent-tokens">{t('nav.agentTokens')}</Link>
      <Link className="underline" to="/agent-call-logs">{t('mcpActivity.openLogs')}</Link>
      <Button className="ml-auto" variant="outline" size="sm" disabled={query.isFetching} onClick={() => void query.refetch()}><RefreshCw />{t('common.refresh')}</Button>
    </div>
    {status?.lan&&<div className="flex flex-wrap items-center gap-3 rounded-lg border p-4 text-sm">
      <span>HTTPS · {t(active?'firstRun.on':'firstRun.off')}</span>
      <span>MCP · {t('privateAccess.'+(active??status.lan).mcp)}</span>
      <Button asChild variant="outline"><Link to="/setup?section=access">{t('firstRun.access')}</Link></Button>
    </div>}
    <details className="space-y-3 rounded-md border p-4 text-sm" open={!active&&!status?.lan}>
      <summary className="cursor-pointer font-medium">{t('privateAccess.steps')}</summary>
      <ol className="list-decimal space-y-2 pl-5">{['tunnel','dnsGuide','caGuide','pairGuide','revokeGuide'].map(id => <li key={id}>{t('privateAccess.'+id)}</li>)}</ol>
    </details>
    {error && <p role="alert" className="rounded bg-danger-weak p-3 text-sm text-danger-ink">{t(message(error))}</p>}
    {!status ? query.isPending && <p>{t('common.loading')}</p> : !status.ready ? <p role="status" className="text-warning-ink">{t('privateAccess.bootstrap')}</p> : <>
      <div className="grid items-start gap-4 lg:grid-cols-2">
        <Panel title={t(next ? 'privateAccess.trust' : 'privateAccess.status')} bodyClassName="space-y-4 text-sm">
          {next ? <>
            <strong className="block break-all text-lg">{next.url}</strong>
            <p>{t('privateAccess.install')}</p>
            <p>{t('privateAccess.deadline')} · {new Date(status.deadline!).toLocaleString()}</p>
          </> : !active ? <p>{t(status.lan?'firstRun.policy':'privateAccess.inactive')}</p> : <>
            <strong className="block break-all text-lg">{active.url}</strong>
            <p>{active.address} · Web · {active.sources.join(', ')}</p>
            <p>MCP · {(active.agentSources ?? active.sources).join(', ')}</p>
            <p>{t('privateAccess.expires')} · {new Date(active.expires).toLocaleString()}</p>
            <p className="break-all">{t('privateAccess.leaf')} <code>{active.leaf}</code></p>
          </>}
          {status.fingerprint && <>
            <p className="break-all">{t('privateAccess.fingerprint')} <code>{status.fingerprint}</code></p>
            <p>{t('privateAccess.caExpiry')} · {new Date(status.rootExpiry!).toLocaleDateString()}</p>
            {!status.canConfirm && <Button variant="outline" disabled={download.isPending} onClick={() => download.mutate()}><Download />{t('privateAccess.root')}</Button>}
          </>}
          {status.renewalFailed && <p role="alert">{t('privateAccess.renewFailed')}</p>}
          {active && !next && <Button variant="ghost" disabled={busy} onClick={() => change.mutate({action:'renew'})}>{t('privateAccess.renew')}</Button>}
          {next && !status.canConfirm && <div className="flex flex-wrap gap-2">
            <Button asChild><a href={next.url + page} target="_blank" rel="noreferrer">{t('privateAccess.test')}<ArrowUpRight /></a></Button>
            <Button variant="outline" disabled={busy} onClick={() => change.mutate({action:'cancel'})}>{t('common.cancel')}</Button>
          </div>}
          {next && status.canConfirm && <>
            <p className="rounded bg-warning-weak p-3 text-warning-ink">{t('privateAccess.confirmHint')}</p>
            <Button disabled={busy} onClick={() => change.mutate({action:'confirm'})}><Check />{t('privateAccess.confirm')}</Button>
          </>}
        </Panel>
        {!next && !active && !status.lan && <Panel title={t('privateAccess.setup')} bodyClassName="text-sm"><ProfileForm disabled={busy} onStage={profile => change.mutate({action:'stage',profile})} /></Panel>}
        {active && !status.canConfirm && <Panel title={t('privateAccess.mcp')} bodyClassName="space-y-4 text-sm">
          <p className="break-all">{t('privateAccess.endpoint')} · <code>{endpoint}</code></p>
          <Button variant="outline" size="sm" disabled={active.mcp==='off'} onClick={async () => setCopied(await copyToClipboard(JSON.stringify({mcpServers:{jm:{url:endpoint}}},null,2)))}>
            {copied ? <Check /> : <Copy />}{t('privateAccess.copy')}</Button>
          <p>{t('privateAccess.modeHint')}</p>
          {status.development && <p className="text-warning-ink">{t('privateAccess.dev')}</p>}
          <div className="flex flex-wrap gap-2">{(['off','summary','read','controlled'] as const).map(mode => <Button key={mode} size="sm" variant={active.mcp===mode?'default':'outline'} aria-pressed={active.mcp===mode}
            disabled={busy || active.mcp===mode || !!next && mode!=='off' || status.development && mode==='controlled'}
            onClick={() => setRequest({ mode, revision:status.revision })}>{t('privateAccess.'+mode)}</Button>)}</div>
          {request && request.revision===status.revision && <div className="flex items-center gap-2 rounded border p-3">
            <Button disabled={busy} onClick={() => change.mutate({action:'mode',mode:request.mode})}>{t('common.confirm')} · {t('privateAccess.'+request.mode)}</Button>
            <Button variant="ghost" onClick={() => setRequest(undefined)}>{t('common.cancel')}</Button>
          </div>}
        </Panel>}
      </div>
      {active && !next && <>
        <details className="space-y-4 rounded-md border p-4 text-sm"><summary className="cursor-pointer font-medium">{t('privateAccess.change')}</summary>
          <ProfileForm disabled={busy} onStage={profile => change.mutate({action:'stage',profile})} />
        </details>
        {active.url === window.location.origin && <Restriction key={'policy'+status.revision} current={active} busy={busy}
          onSave={policy=>change.mutate({action:'policy',profile:{domain:active.domain},policy})}/>}
        {active.url === window.location.origin && <SourceForm key={status.revision} current={active} busy={busy}
          onSave={profile => change.mutate({ action: 'sources', profile })} />}
        <Inventory rev={status.revision} />
      </>}
    </>}
  </PageShell>
}
