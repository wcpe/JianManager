import { useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation, useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { ArrowUpRight, Download, GitBranch, LockKeyhole, Plug, RefreshCw, Settings2 } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import api from '@/api/client'
import type { GuideState } from '@/api/installGuide'
import { useAuthStore } from '@/stores/auth'

type Props={v:GuideState; refresh:()=>void}
type Transport={revision:number; fingerprint?:string; canConfirm:boolean; pending?:{url:string}; deadline?:string}
function Option({title,icon,value,children,open=false}:{title:string;icon:ReactNode;value:string;children:ReactNode;open?:boolean}) {
 const {t}=useTranslation()
 return <details className="group rounded-xl border bg-background" open={open||undefined}>
   <summary className="flex cursor-pointer list-none flex-wrap items-center gap-2 p-4 text-sm [&::-webkit-details-marker]:hidden">
     {icon}<strong>{title}</strong>
     <span className="rounded-md bg-muted px-2 py-0.5 text-xs text-muted-foreground">{t('onboard.optional')}</span>
     <span className="ml-auto text-xs font-medium text-primary">{value}</span>
     <Settings2 className="size-4 text-muted-foreground" aria-hidden/>
   </summary>
   <div className="space-y-3 border-t p-4 text-sm leading-6">{children}</div>
 </details>
}
function Consent({ok,set,label}:{ok:boolean;set:(v:boolean)=>void;label:string}){
 return <label className="flex gap-2 text-sm leading-5"><input className="mt-0.5 size-4 shrink-0 accent-primary" type="checkbox" checked={ok} onChange={e=>set(e.target.checked)}/>{label}</label>
}
export function AutoPull({v,refresh}:Props){
 const {t}=useTranslation()
 const secret=useRef<HTMLInputElement>(null)
 const [ok,set]=useState(false)
 const [hasToken,tokenPresent]=useState(false)
 const [remove,askRemove]=useState(false)
 const pull=useMutation({
  retry:false,gcTime:0,
  mutationFn:async (action:'refresh'|'connect'|'remove')=>{
   const token=action==='connect'?secret.current?.value.trim():undefined
   if(secret.current)secret.current.value=''
   tokenPresent(false)
   if(action==='connect'&&!token)return false
   try{
    const reply=await api.post('/setup/pull',{action,revision:v.pull.revision,token},{timeout:100000})
    return reply.data.enabled===(action!=='remove')
   }catch{return false}
  },
  onSettled:()=>{set(false);askRemove(false);refresh()},
 })
 const busy=pull.isPending||v.pull.busy
 return <Option open={new URLSearchParams(window.location.search).get('option')==='github'} title={t('onboard.github')} icon={<GitBranch className="size-4"/>}
    value={busy?t('common.loading'):v.pull.error?t('onboard.failed'):t(v.pull.enabled?'firstRun.on':'firstRun.off')}>
   <p>{t('onboard.pullHint')}</p>
   <Button variant="ghost" size="sm" type="button" onClick={refresh} disabled={busy}><RefreshCw/>{t('diagnostic.remoteQuery')}</Button>
   <code className="block break-all rounded bg-muted p-2 text-xs">{v.repository} · main</code>
   {v.pull.lastOK&&<p>{t('onboard.last')} · {new Date(v.pull.lastOK).toLocaleString()} · {v.pull.commit?.slice(0,12)}</p>}
   {!!v.pull.error&&<p role="alert">{t('onboard.pullFail')}</p>}
   {!v.remoteAvailable?<p role="alert">{t('onboard.unavailable')}</p>:<>
    {v.pull.enabled&&<div className="flex flex-wrap gap-2">
     <Button variant="outline" size="sm" disabled={busy} onClick={()=>pull.mutate('refresh')}><RefreshCw/>{t('onboard.update')}</Button>
     <Button variant="outline" size="sm" disabled={busy} onClick={()=>askRemove(!remove)}>{t('onboard.remove')}</Button>
     {remove&&<Button disabled={busy} size="sm" onClick={()=>pull.mutate('remove')}>{t('onboard.removeConfirm')}</Button>}
    </div>}
    <label className="grid gap-1">{t('onboard.credential')}
     <Input type="password" autoComplete="off" ref={secret} disabled={busy} maxLength={512} aria-describedby="credential-help" onChange={e=>{tokenPresent(!!e.target.value.trim());set(false);pull.reset()}}/>
    </label>
    <p id="credential-help" className="text-xs text-muted-foreground">{t('onboard.secretHint')} {t('diagnostic.tokenHint')}</p>
    <Consent ok={ok} set={set} label={t(v.https?'onboard.consent':'onboard.consentLAN')}/>
    <Button disabled={busy||!ok||!hasToken} onClick={()=>pull.mutate('connect')}>{t(v.pull.enabled?'onboard.replace':'onboard.enable')}</Button>
    {pull.data===false&&<p role="alert" className="text-danger-ink">{t('onboard.pullFail')}</p>}
    {pull.data===true&&<p role="status" className="text-success-ink">{t('onboard.saved')}</p>}
   </>}
 </Option>
}
function useTransport(){
 const uid=useAuthStore(s=>s.claimsUserId)
 return useQuery({queryKey:['setup-transport',uid],gcTime:0,retry:false,
   queryFn:async({signal})=>(await api.get<Transport>('/private-access',{signal})).data})
}
async function downloadRoot(){
 const r=await api.get<string>('/private-access/root',{responseType:'text'})
 if(!r.data.startsWith('-----BEGIN CERTIFICATE-----')||r.data.includes('PRIVATE KEY'))throw Error()
 const link=document.createElement('a')
 link.href=URL.createObjectURL(new Blob([r.data]))
 link.download='jm-web-ca.crt'
 link.click()
 setTimeout(()=>URL.revokeObjectURL(link.href),1000)
}
export function HTTPSConfirmation({children}:{children:ReactNode}){
 const {t}=useTranslation()
 const status=useTransport()
 const next=status.data
 const accept=useMutation({retry:false,mutationFn:async()=>{
  if(!next?.canConfirm)throw Error()
  const res=await api.post('/private-access/confirm',{revision:next.revision})
  if(!res.data.active||res.data.pending)throw Error()
  window.location.replace('/setup?section=access')
 }})
 if(status.isPending)return <p className="p-10">{t('common.loading')}</p>
 if(status.isError)return <Button className="m-10" onClick={()=>void status.refetch()}>{t('common.refresh')}</Button>
 if(!next?.pending||new URL(next.pending.url).origin!==window.location.origin)return <>{children}</>
 return <main className="mx-auto mt-16 max-w-xl space-y-5 rounded-xl border bg-background p-7">
   <LockKeyhole className="size-8 text-primary"/><h1 className="text-2xl font-semibold">{t('onboard.confirmTLS')}</h1>
   <p>{t('onboard.confirmHint')}</p><code className="block break-all rounded bg-muted p-3">{next.pending.url}</code>
   <p className="text-sm">{t('privateAccess.fingerprint')}</p><code className="block break-all text-xs">{next.fingerprint}</code>
   <Button disabled={!next.canConfirm||accept.isPending} onClick={()=>accept.mutate()}>{t('privateAccess.confirm')}</Button>
   {(!next.canConfirm||accept.isError)&&<p role="alert">{t('onboard.secureFail')}</p>}
 </main>
}
function validCIDR(input:string) {
  const [ip='',bits='',...extra]=input.split('/')
  const bytes=ip.split('.')
  if(extra.length||bytes.length!==4||bytes.some(b=>!/^\d{1,3}$/.test(b)||Number(b)>255)||!/^\d{1,2}$/.test(bits)||Number(bits)>32)return false
  const a=bytes.reduce((v,b)=>256*v+Number(b),0)
  return a%(2**(32-Number(bits)))===0
}
function split(raw:string){return raw.trim()?raw.trim().split(/[\s,，]+/):[]}
export function Options({v,refresh}:Props){
 const {t}=useTranslation()
 const [domain,setDomain]=useState('')
 const [port,setPort]=useState('8443')
 const [web,setWeb]=useState(v.networks.join('\n'))
 const [agents,setAgents]=useState((v.agents??[]).join('\n'))
 const [mode,setMode]=useState(v.mcp)
 const [agree,setAgree]=useState(false)
 const [disable,setDisable]=useState(false)
 const [origin,setOrigin]=useState('')
 const [showMCP,setShowMCP]=useState(false)
 const status=useTransport()
 const dl=useMutation({retry:false,mutationFn:downloadRoot})
 const host=new URL('http://'+v.lan).hostname
 const change=useMutation({
   retry:false,
   mutationFn:async(action:'stage'|'access'|'disable-https'|'cancel')=>{
    const profile=action==='stage'?{
      address:host,domain:domain.trim().toLowerCase()||host,port:Number(port),sources:v.networks,agentSources:v.agents??[],mcp:'off'
    }:action==='access'?{domain:window.location.hostname,sources:split(web),agentSources:split(agents),mcp:mode}:
       action==='disable-https'?{domain:window.location.hostname}:undefined
    const r=await api.post('/private-access/'+action,{profile,revision:v.accessRevision})
    if(r.data.revision<=v.accessRevision)throw Error()
    if(action==='disable-https')window.location.replace('http://'+v.lan+'/setup')
    return action
   },
   onSettled:()=>{setAgree(false);refresh();void status.refetch()},
 })
 const busy=change.isPending
 const validPort=Number.isInteger(+port)&&+port>=1024&&+port<=65535&&+port!==Number(new URL('http://'+v.lan).port)
 const validDomain=!domain.trim()||domain.trim()===host||/^(?=.{1,253}$)(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}$/.test(domain.trim())
 const validNetworks=split(web).length>0&&[web,agents].every(x=>split(x).length<=32&&split(x).every(validCIDR)&&new Set(split(x)).size===split(x).length)
 const changed=mode!==v.mcp||split(web).join()!==v.networks.join()||split(agents).join()!==(v.agents??[]).join()
 return <div className="space-y-3">
   <Option title="HTTPS" icon={<LockKeyhole className="size-4"/>} value={v.pending?t('onboard.pending'):t(v.https?'firstRun.on':'firstRun.off')} open={!!v.pending||new URLSearchParams(window.location.search).get('option')==='https'}>
     {v.pending?<><p>{t('onboard.trustHint')}</p>
       <code className="block break-all bg-muted p-2 text-xs">{v.pending}</code>
       <p>{t('privateAccess.fingerprint')}</p><code className="block break-all text-xs">{status.data?.fingerprint}</code>
       <div className="flex flex-wrap gap-2">
        <Button variant="outline" onClick={()=>dl.mutate()}><Download/>{t('privateAccess.root')}</Button>
        <Button asChild><a href={v.pending+'/setup'} target="_blank" rel="noreferrer">{t('privateAccess.test')}<ArrowUpRight/></a></Button>
        <Button variant="ghost" disabled={busy} onClick={()=>change.mutate('cancel')}>{t('onboard.cancelTLS')}</Button>
       </div></>:v.https?<><p className="break-all">{v.https}</p>
       <Button variant="outline" onClick={()=>dl.mutate()}><Download/>{t('privateAccess.root')}</Button>
       <Consent ok={disable} set={setDisable} label={t('onboard.downgrade')}/>
       {disable&&<><Input aria-describedby="confirm-host-help" aria-label={t('onboard.confirmHost')} value={origin} placeholder={window.location.hostname} onChange={e=>setOrigin(e.target.value)}/>
       <p id="confirm-host-help" className="text-xs text-muted-foreground">{t('diagnostic.confirmHost',{host:window.location.hostname})}</p>
       <Button variant="outline" disabled={busy||origin!==window.location.hostname} onClick={()=>change.mutate('disable-https')}>{t('onboard.toHTTP')}</Button></>}</>
       :<>
        <p>{t('onboard.httpsHint')}</p>
        <div className="grid gap-3 sm:grid-cols-[1fr_8rem]">
         <label>{t('onboard.dns')}<Input aria-describedby="host-help" aria-invalid={!validDomain} value={domain} placeholder={host} onChange={e=>setDomain(e.target.value)}/></label>
         <label>{t('privateAccess.port')}<Input type="number" min={1024} max={65535} aria-describedby="port-help" aria-invalid={!validPort} value={port} onChange={e=>setPort(e.target.value)}/></label>
        </div>
        <div className="grid gap-1 text-xs">
         <p id="host-help" className={validDomain?'text-muted-foreground':'text-danger-ink'}>{t('diagnostic.domain')}</p>
         <p id="port-help" className={validPort?'text-muted-foreground':'text-danger-ink'}>{t('diagnostic.port')}</p>
        </div>
        <p className="break-all text-muted-foreground">{'https://'+(domain.trim()||host)+':'+port}</p>
        {v.mcp!=='off'&&<p>{t('onboard.modeReset')}</p>}
        <Button disabled={busy||!validPort||!validDomain} onClick={()=>change.mutate('stage')}>{t('privateAccess.preview')}</Button>
       </>}
   </Option>
   <Option open={new URLSearchParams(window.location.search).get('option')==='mcp'} title={t('onboard.mcp')} icon={<Plug className="size-4"/>} value={v.mcp==='off'?t('firstRun.off'):t('privateAccess.'+v.mcp)}>
     <p>{t('onboard.mcpHint')}</p>
     <div className="flex flex-wrap gap-2">{(['off','summary','read','controlled']as const).map(m=>
      <Button key={m} size="sm" disabled={busy||!!v.pending} variant={mode===m?'default':'outline'} aria-pressed={mode===m} onClick={()=>{setMode(m);setAgree(false)}}>{t('privateAccess.'+m)}</Button>)}</div>
     <label className="grid gap-1">{t('onboard.webSources')}<textarea aria-describedby="source-help" className="rounded-md border bg-background p-2 font-mono text-xs" value={web} onChange={e=>{setWeb(e.target.value);setAgree(false)}}/></label>
     <label className="grid gap-1">{t('onboard.agentSources')}<textarea aria-describedby="source-help" className="rounded-md border bg-background p-2 font-mono text-xs" value={agents} onChange={e=>{setAgents(e.target.value);setAgree(false)}}/></label>
     <div id="source-help" className="space-y-1 text-xs text-muted-foreground"><p>{t('onboard.keep')}</p><p>{t('diagnostic.cidr')}</p>
      {!validNetworks&&<p role="alert" className="text-danger-ink">{t('diagnostic.badNetwork')}</p>}
     </div>
     {changed&&<><Consent ok={agree} set={setAgree} label={t(v.https||mode==='off'?'onboard.applyConsent':'onboard.httpAgent')}/>
       <Button disabled={!agree||busy||!validNetworks||!!v.pending} onClick={()=>change.mutate('access')}>{t('onboard.apply')}</Button></>}
     {v.mcp!=='off'&&<>
       <div className="rounded-md bg-muted p-3"><code className="break-all">{window.location.origin+'/api/v1/mcp'}</code></div>
       <Button variant="outline" onClick={()=>setShowMCP(!showMCP)}>{t('onboard.tokenHow')}</Button>
       {showMCP&&<p>{t('onboard.tokenHint')} <Link className="underline" to="/agent-tokens" target="_blank" rel="noreferrer">{t('nav.agentTokens')} ↗</Link></p>}
     </>}
   </Option>
   {!!(change.error||dl.error||status.error)&&<div role="alert" className="space-y-2 rounded-md bg-danger-weak p-3 text-sm text-danger-ink">
      <p>{t('onboard.secureFail')}</p>
      <Button variant="outline" size="sm" onClick={()=>{void status.refetch();refresh()}}>{t('diagnostic.again')}</Button>
   </div>}
 </div>
}
