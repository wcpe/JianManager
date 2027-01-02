import { useState, type FormEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { ArrowLeft, ArrowRight, Check, CircleCheck, CircleDashed, CircleHelp, AlertCircle, FolderGit2, RefreshCw, ShieldCheck } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { PasswordInput } from '@jianmanager/ui/components/password-input'
import { useSetup } from '@/api/setup'
import { useSystemInfo } from '@/api/systemInfo'
import { useAuthStore } from '@/stores/auth'
import { useMutation } from '@tanstack/react-query'
import api from '@/api/client'
import { useSaveGitHubSource, useSyncGitHubSource } from '@/api/gitHubSource'
import { nodeVerified, sourceVerified, sourceReason, workerReason, useInstallGuide, type GuideState } from '@/api/installGuide'

import { StepDiagram } from '@/components/views/console/StepDiagram'
import { AutoPull, Options, HTTPSConfirmation } from './SetupOptions'

const steps = ['environment','account','worker','access','git','review'] as const
function Frame({ step, children, done = false }: {step:number;children:ReactNode;done?:boolean}) {
  const {t} = useTranslation()
  return <main className="min-h-dvh bg-muted/40 px-4 py-6 text-foreground sm:py-12">
    <div className="mx-auto max-w-5xl">
      <header className="mb-6 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3"><img src="/brand/jianmanager-mark.svg" className="size-8" alt=""/>
          <strong className="text-lg tracking-tight">JianManager</strong><span className="text-sm text-muted-foreground">{t('firstRun.title')}</span></div>
        <span className="rounded-full border bg-background px-3 py-1 text-xs font-medium">{t('firstRun.production')}</span>
      </header>
      <div className="grid overflow-hidden rounded-2xl border bg-background shadow-sm md:grid-cols-[15rem_1fr]">
        <aside className="border-b bg-muted/30 p-5 md:border-r md:border-b-0 md:p-6">
          <p className="text-xs font-medium tracking-wider text-muted-foreground">{t('firstRun.progress')} · {step+1} / 6</p>
          <ol className="mt-4 grid grid-cols-3 gap-3 text-xs sm:text-sm md:grid-cols-1 md:gap-4">
            {steps.map((name,i)=><li key={name} aria-current={i===step?'step':undefined}
              className="flex items-center gap-2 text-muted-foreground aria-current:font-semibold aria-current:text-foreground">
              <span className={'grid size-6 shrink-0 place-items-center rounded-full border text-xs '+(i===step?'border-primary bg-primary text-primary-foreground':'bg-background')}>
                {i<step||done?<Check className="size-4"/>:i+1}</span><span>{t('firstRun.'+name)}<small className="mt-0.5 block text-[11px] font-normal text-muted-foreground">{t('onboard.'+(i===3||i===4?'optional':'required'))}</small></span></li>)}
          </ol>
        </aside>
        <section className="min-w-0 space-y-5 p-5 sm:p-9">
          <div><h1 className="text-2xl font-semibold tracking-tight">{t('firstRun.'+(done?'done':steps[step]+'Title'))}</h1>
            <p className="mt-2 text-sm leading-6 text-muted-foreground">{t('firstRun.'+(done?'doneHint':steps[step]+'Hint'))}</p></div>
          {!done&&<StepDiagram topic={steps[step]!}/>}
          {children}
          <details className="rounded-lg border bg-muted/20 text-sm">
            <summary className="flex cursor-pointer items-center gap-2 px-4 py-3 text-muted-foreground hover:text-foreground">
              <CircleHelp className="size-4 text-primary"/>{t('diagnostic.help')}
            </summary>
            <p className="px-4 pb-4 text-sm leading-6">{t('helpStep.'+steps[step])}</p>
          </details>
        </section>
      </div>
    </div>
  </main>
}
function Rows({items}:{items:[string,ReactNode,boolean?][]}) {
  return <dl className="divide-y rounded-lg border px-4 text-sm">
    {items.map(([name,value,ok])=><div key={name} className="flex flex-wrap items-center justify-between gap-2 py-3">
      <dt className="text-muted-foreground">{name}</dt>
      <dd className="flex min-w-0 items-center gap-2 font-medium">
        {ok===true?<CircleCheck className="size-4 shrink-0 text-success-ink"/>:ok===false?<CircleDashed className="size-4 shrink-0 text-muted-foreground"/>:null}
        <span className="break-all">{value}</span></dd></div>)}
  </dl>
}
function Note({children}:{children:ReactNode}) {
  return <div className="rounded-lg bg-warning-weak px-4 py-3 text-sm leading-6 text-warning-ink">{children}</div>
}
function Problem({error}:{error:unknown}) {
  const {t}=useTranslation()
  return error?<p role="alert" className="rounded-lg bg-danger-weak p-3 text-sm text-danger-ink">{t('firstRun.retry')}</p>:null
}
function Actions({back, next, disabled, label}:{back?:()=>void;next?:()=>void;disabled?:boolean;label?:string}) {
  const {t}=useTranslation()
  return <div className="flex flex-wrap justify-between gap-3 border-t pt-5">
    {back&&<Button type="button" variant="outline" onClick={back}><ArrowLeft/>{t('firstRun.back')}</Button>}
    <Button className="ml-auto" type={next?'button':'submit'} disabled={disabled} onClick={next}>{label??t('firstRun.next')}<ArrowRight/></Button>
  </div>
}
function Agree({label,checked,change}:{label:string;checked:boolean;change:(v:boolean)=>void}){
  return <label className="flex cursor-pointer items-start gap-2 text-sm leading-5">
    <input type="checkbox" className="mt-0.5 size-4 shrink-0 accent-primary" checked={checked} onChange={e=>change(e.target.checked)}/>{label}</label>
}
function Start() {
  const {t}=useTranslation()
  const info=useSystemInfo()
  const [account,setAccount]=useState(false)
  const [username,setUsername]=useState('')
  const [password,setPassword]=useState('')
  const [repeat,setRepeat]=useState('')
  const setup=useSetup(true)
  const named=/^[a-zA-Z0-9_]{3,64}$/.test(username)
  const strong=Array.from(password).length>=8 && new TextEncoder().encode(password).length<=72
  const valid=named && strong && password===repeat && !setup.isPending
  const submit=(e:FormEvent)=>{e.preventDefault();if(valid)setup.mutate({username,password})}
  if(!account) return <Frame step={0}>
    <Rows items={[[t('firstRun.address'),window.location.origin],[t('firstRun.version'),info.data?.version||'…'],
      [t('firstRun.role'),t('firstRun.production'),info.data?.deployment==='production'],
      [t('firstRun.debug'),info.data?.devMode===false?t('firstRun.off'):'—',info.data?.devMode===false]]}/>
    <Note>{t('firstRun.lanWarning')}</Note>
    <Problem error={info.error}/>
    <Button variant="outline" size="sm" disabled={info.isFetching} onClick={()=>void info.refetch()}><RefreshCw/>{t('diagnostic.checkEnv')}</Button>
    <Actions next={()=>setAccount(true)} label={t('firstRun.environmentOK')} disabled={info.data?.deployment!=='production'||info.data?.devMode!==false||!!info.error}/>
  </Frame>
  return <Frame step={1}>
    <form className="space-y-4" onSubmit={submit}>
      <div className="space-y-2"><Label htmlFor="username">{t('setup.username')}</Label>
        <Input id="username" aria-describedby="user-help" required autoComplete="username" value={username} maxLength={64} onChange={e=>setUsername(e.target.value)} aria-invalid={!!username&&!named}/>
        <p id="user-help" className="text-xs text-muted-foreground">{t('firstRun.nameRule')}</p>
        {!!username&&!named&&<p role="alert" className="text-xs text-danger-ink">{t('diagnostic.invalidName')}</p>}
      </div>
      <div className="space-y-2"><Label htmlFor="password">{t('setup.password')}</Label>
        <PasswordInput id="password" aria-describedby="password-help" required autoComplete="new-password" value={password} onChange={e=>setPassword(e.target.value)} aria-invalid={!!password&&!strong}/>
        <p id="password-help" className="text-xs text-muted-foreground">{t('firstRun.passwordRule')}</p>
        {!!password&&!strong&&<p role="alert" className="text-xs text-danger-ink">{t('diagnostic.invalidPassword')}</p>}
      </div>
      <div className="space-y-2"><Label htmlFor="confirm">{t('setup.confirm')}</Label>
        <PasswordInput id="confirm" aria-describedby="repeat-help" required autoComplete="new-password" value={repeat} onChange={e=>setRepeat(e.target.value)} aria-invalid={!!repeat&&repeat!==password}/>
        <p id="repeat-help" className="text-xs text-muted-foreground">{t('diagnostic.repeat')}</p>
        {!!repeat&&repeat!==password&&<p className="text-xs text-danger-ink">{t('setup.passwordMismatch')}</p>}
      </div>
      <Problem error={setup.error}/>
      <Actions back={setup.isPending?undefined:()=>setAccount(false)} disabled={!valid} label={t(setup.isPending?'setup.creating':'firstRun.create')}/>
    </form>
  </Frame>
}
type Props={v:GuideState;refresh:()=>void;checking?:boolean}
function clock(value:number|undefined){
  return value?new Date(value*1000).toLocaleTimeString():null
}
function CheckStatus({ok,title,message,refresh,busy}:{ok:boolean;title:string;message:string;refresh:()=>void;busy?:boolean}){
 const {t}=useTranslation()
 const Icon=ok?CircleCheck:AlertCircle
 return <div className={'flex flex-wrap items-center gap-3 rounded-xl border p-4 text-sm '+(ok?'bg-success-weak/40':'bg-muted/40')}>
  <Icon className={'size-5 shrink-0 '+(ok?'text-success-ink':'text-warning-ink')}/>
  <div className="min-w-40 flex-1" role="status"><strong>{title}</strong><p className="mt-1 text-xs leading-5 text-muted-foreground">{message}</p></div>
  <Button variant="outline" size="sm" type="button" disabled={busy} onClick={refresh}>
    <RefreshCw className={busy?'motion-safe:animate-spin':''}/>{t(busy?'diagnostic.checking':'diagnostic.again')}
  </Button>
 </div>
}
function Worker({v,refresh,checking}:Props) {
  const {t}=useTranslation()
  const authorize=useMutation({retry:false,gcTime:0,
    mutationFn:async(action:'authorize'|'revoke')=>{
      await api.post('/setup/worker',{action,id:v.enrollment})
    },onSettled:refresh})
  const reason=workerReason(v)
  const state=(ok:boolean)=>ok?t('firstRun.pass'):!v.workerId?t('diagnostic.notConnected'):t('diagnostic.'+reason)
  const healthy=v.fresh&&v.online
  const age=v.checkedAt&&v.lastBeat?Math.max(0,v.checkedAt-v.lastBeat):null
  return <>
    <CheckStatus ok={nodeVerified(v)} title={t('diagnostic.'+reason)} message={t('fix.'+reason)}
      refresh={refresh} busy={checking||authorize.isPending}/>
    <Rows items={[
      [t('firstRun.node'),v.worker],
      [t('firstRun.tunnel'),state(v.online),v.online],
      [t('firstRun.heartbeat'),age==null?t('diagnostic.noBeat'):t('diagnostic.beat',{time:clock(v.lastBeat),seconds:age}),v.fresh],
      [t('firstRun.logs'),!healthy?t('diagnostic.unverified'):v.logging?t('diagnostic.collectorReady'):state(false),v.logging&&healthy],
    ]}/>
    {!v.workerId&&<div className="space-y-3 rounded-xl border p-4 text-sm">
      <p>{t('firstRun.issueHint')}</p>
      {v.enrollment>0?<div className="space-y-3">
        <p className="text-success-ink">{t('firstRun.expiry')} {new Date(v.expiry*1000).toLocaleTimeString()}</p>
        <Button variant="outline" size="sm" disabled={authorize.isPending} onClick={()=>authorize.mutate('revoke')}>{t('firstRun.revoke')}</Button>
      </div>:<Button variant="outline" disabled={authorize.isPending} onClick={()=>authorize.mutate('authorize')}>{t('firstRun.issue')}</Button>}
      <Problem error={authorize.error}/>
    </div>}
    {(reason==='authorized'||reason==='offline')&&<div className="space-y-2 text-sm">
      <p>{t(v.workerId?'firstRun.reconnect':'firstRun.workerCommand')}</p>
      <code dir="ltr" className="block rounded-lg bg-muted p-3 font-mono">{v.managed
        ? (v.platform==='windows'?'.\\jmctl.exe worker ':'./jmctl worker ')+(v.workerId?'start':'enroll --local')+' --name '+v.worker
        : './manage worker'}</code>
      <p className="text-xs text-muted-foreground">{t('firstRun.poll')}</p>
    </div>}
  </>
}
function Source({v,refresh,checking}:Props) {
  const {t}=useTranslation()
  const save=useSaveGitHubSource()
  const sync=useSyncGitHubSource()
  const [ok,setOK]=useState(false)
  const [owner='',repo='']=v.repository.split('/')
  const busy=save.isPending||sync.isPending
  const reason=sourceReason(v)
  const checkable=!!v.head&&!!owner&&!!repo
  const rebind=!!v.revision&&v.sourceState==='disabled'
  const time=clock(v.lastSuccess)
  if(v.directSource)return <div className="space-y-3 rounded-xl border p-4">
    <Rows items={[[t('firstRun.repo'),v.repository],[t('firstRun.readback'),v.commit||t('diagnostic.noReadback'),sourceVerified(v)]]}/>
    <Link className="text-sm underline" to="/gitops/source">{t('firstRun.git')}</Link>
  </div>
  if(v.managed&&!v.repository&&!v.revision)return <div className="space-y-3 rounded-xl border p-4">
    <h2 className="font-medium">{t('diagnostic.noMirror')}</h2>
    <p className="text-sm text-muted-foreground">{t('diagnostic.withoutMirror')}</p>
    <Link className="text-sm underline" to="/gitops/source">{t('firstRun.git')}</Link>
  </div>
  return <>
    <CheckStatus ok={sourceVerified(v)} title={t('diagnostic.'+reason)} message={t('fix.'+reason)} refresh={refresh} busy={busy||checking}/>
    <div className="space-y-3 rounded-xl border p-4">
      <h2 className="flex items-center gap-2 text-sm font-semibold"><FolderGit2 className="size-4 text-primary"/>{t('diagnostic.localMirror')}</h2>
      <p className="text-xs leading-5 text-muted-foreground">{t('diagnostic.localHint')}</p>
      <Rows items={[
        [t('firstRun.repo'),v.repository||t('diagnostic.mirrorMissing')],
        [t('firstRun.branch'),'main'],
        [t('firstRun.local'),v.head||t('diagnostic.mirrorMissing'),!!v.head],
        [t('firstRun.bound'),t('diagnostic.'+reason),sourceVerified(v)],
        [t('firstRun.readback'),v.commit||(v.revision?t('diagnostic.noReadback'):t('diagnostic.bindFirst')),sourceVerified(v)],
        ...(time?[[t('diagnostic.lastSync'),time]as [string,string]]:[]),
      ]}/>
      {(!v.revision||rebind)&&<>
        <Agree label={t('firstRun.bindConsent')} checked={ok} change={setOK}/>
        <Button disabled={busy||!ok||!checkable} onClick={()=>save.mutate({owner,repo,branch:'main',revision:v.revision,enabled:true,pollSeconds:60,tokenEnv:'',webhookEnv:''},{onSuccess:refresh})}>
          {t(save.isPending?'diagnostic.binding':'diagnostic.bindLocal')}
        </Button>
        {!ok&&<p className="text-xs text-muted-foreground">{t('diagnostic.whyDisabled')}</p>}
      </>}
      {v.bound&&<Button variant="outline" size="sm" disabled={busy||reason==='syncing'} onClick={()=>sync.mutate(undefined,{onSuccess:refresh})}><RefreshCw/>{t(sync.isPending?'diagnostic.checking':'diagnostic.syncLocal')}</Button>}
      {!!v.revision&&!v.bound&&!rebind&&<Link className="text-sm underline" to="/gitops/source">{t('firstRun.drift')}</Link>}
      {!!(save.error||sync.error)&&<p role="alert" className="text-sm text-danger-ink">{t('diagnostic.sourceActionFailed')}</p>}
    </div>
    <AutoPull v={v} refresh={refresh}/>
  </>
}
function Connected() {
  const {t}=useTranslation()
  const username=useAuthStore(s=>s.username)
  const {query,confirm}=useInstallGuide()

  const requested=new URLSearchParams(window.location.search).get('section')
  const [page,setPage]=useState<number|undefined>(requested==='access'?3:requested==='git'?4:requested==='worker'?2:requested==='review'?5:undefined)
  const [ack,setAck]=useState('')
  const v=query.data
  const refresh=()=>{void query.refetch({cancelRefetch:false})}
  if(!v)return <Frame step={2}><Problem error={query.error}/><p role="status">{t(query.isFetching?'diagnostic.checking':'diagnostic.staleData')}</p><Button variant="outline" disabled={query.isFetching} onClick={refresh}>{t('common.refresh')}</Button></Frame>
  const connected=!query.error&&nodeVerified(v)
  const canReview=connected && !v.pending && !!v.digest && !v.pull.busy
  const step=Math.min(page??(v.accepted?5:v.pending?3:2),v.pending?3:!canReview?4:5)
  const view=(step:number)=>{setPage(step);setAck('');confirm.reset()}
  const verified=v.accepted&&canReview
  const pass=(ok:boolean)=>t('firstRun.'+(ok?'pass':'waiting'))
  const sourceLabel=!v.revision?t('onboard.skipped'):sourceVerified(v)?v.repository+' · main':t('firstRun.waiting')
  const skip=step===3&&!v.https&&v.mcp==='off'||step===4&&!v.revision&&!v.pull.enabled
  const label=skip?t('onboard.skip'):t('firstRun.continue'+step)
  return <Frame step={step} done={step===5&&verified}>
    <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
      <span className="flex items-center gap-2"><ShieldCheck className="size-4 text-success-ink"/>{t('firstRun.account')} · {username}</span>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-xs tabular-nums text-muted-foreground">{t('diagnostic.lastQuery',{time:clock(v.checkedAt)??new Date(query.dataUpdatedAt).toLocaleTimeString()})}</span>
        <Button size="sm" variant="outline" disabled={query.isFetching||confirm.isPending} onClick={refresh}><RefreshCw className={query.isFetching?'motion-safe:animate-spin':''}/>{t('common.refresh')}</Button>
      </div>
    </div>
    {!!query.error&&<Note>{t('diagnostic.staleData')}</Note>}
    {step===2&&<Worker v={v} refresh={refresh} checking={query.isFetching}/>}
    {step===3&&<>
      <Rows items={[[t('firstRun.address'),window.location.origin],[t('firstRun.sources'),v.networks.join(', ')],
        [t('firstRun.workerTLS'),pass(v.secure),v.secure],[t('firstRun.proof'),v.managed&&!v.trusted?t('onboard.skipped'):pass(v.trusted),v.managed&&!v.trusted?undefined:v.trusted],
        [t('firstRun.approval'),t('firstRun.separate')]]}/>
      {!v.https&&<Note>{t('firstRun.policy')}</Note>}
      <Options key={v.accessRevision} v={v} refresh={refresh}/>
    </>}
    {step===4&&<Source key={v.head} v={v} refresh={refresh} checking={query.isFetching}/>}
    {step===5&&<>
      <Rows items={[[t('firstRun.role'),v.role],[t('firstRun.node'),v.worker,connected],
        [t('firstRun.repo'),sourceLabel,v.revision?sourceVerified(v):undefined],
        ...(v.revision?[[t('firstRun.readback'),v.commit] as [string,string]]:[]),
        [t('onboard.github'),v.pull.error?t('onboard.failed'):t(v.pull.enabled?'firstRun.on':'onboard.skipped')],
        [t('firstRun.address'),window.location.origin],[t('firstRun.sources'),v.networks.join(', ')],
        ['HTTPS',v.https||t('onboard.skipped')],['MCP',t('privateAccess.'+v.mcp)]]}/>
      {v.pull.error&&<Note>{t('onboard.pullFail')}</Note>}
      {!verified?<><Agree label={t('firstRun.accept')} checked={ack===v.digest&&!!ack} change={ok=>setAck(ok?v.digest:'')}/>
        <Problem error={confirm.error}/><Actions back={confirm.isPending?undefined:()=>view(4)}
          disabled={!canReview||ack!==v.digest||confirm.isPending||query.isFetching} next={()=>confirm.mutate(v.digest)} label={t('firstRun.finish')}/></>
       :<div className="space-y-4 text-sm">
          <p>{t('firstRun.nextSteps')}</p>
          <div className="flex flex-wrap gap-3">
            <Button asChild><Link to="/gitops/guide?mode=external">{t('firstRun.import')}<ArrowRight/></Link></Button>
          </div>
        </div>}
    </>}
    {!connected&&step>2&&<p className="text-sm text-warning-ink">{t('fix.'+workerReason(v))} <button type="button" className="underline" onClick={()=>view(2)}>{t('firstRun.worker')}</button></p>}
    {!v.trusted&&<Note>{t(v.managed?'diagnostic.optionalTrust':'diagnostic.noTrust')}</Note>}
    {!!v.pending&&step===3&&<Note>{t('diagnostic.previewRequired')}</Note>}
    {step<5&&<Actions back={step>2?()=>view(step-1):undefined} disabled={step===2?!connected:step===3?!!v.pending:!canReview} next={()=>view(step+1)} label={label}/>}
    <nav className="flex flex-wrap gap-4 text-sm text-muted-foreground">
      <Link to="/" className="underline">{t('firstRun.dashboard')}</Link>
      <button type="button" className="underline" onClick={()=>view(2)}>{t('firstRun.worker')}</button>
      <button type="button" className="underline" onClick={()=>view(3)}>{t('firstRun.access')}</button>
      <button type="button" className="underline" disabled={!!v.pending} onClick={()=>view(4)}>{t('firstRun.git')}</button>
    </nav>
  </Frame>
}
export default function InstallGuide({first}:{first:boolean}) {
  const uid=useAuthStore(s=>s.claimsUserId)
  if(first)return <Start/>
  const guide=<Connected key={uid}/>
  return window.location.protocol==='https:'?<HTTPSConfirmation>{guide}</HTTPSConfirmation>:guide
}
