import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { useAuthStore } from '@/stores/auth'
import api from '@/api/client'
import { deskRoot, useDeskQuery } from '@/api/releaseDesk'
import { Field } from './WorkspaceUI'

type Member = { id:number; name:string; state:string; online:number|null; role:string; fresh:boolean; held:boolean; arrivals:number; snapshotId?:number }
type Plan = {groupId?:number;fromAgent?:boolean; delegated?:boolean; id:number; ownerId:number; kind:string; state:string; reason:string; revision:number; digest:string; members:Member[]; blockers:string[]; busy?:string; failure?:string; confirmation:string}
const steps:Record<string,string[]> = {
  review:['approve','cancel'], approved:['hold','cancel'], held:['notice','move','stop','cancel'],
  stopped:['backup'],backed_up:['start'],ready:['open'],reopened:['complete','hold'],
  archived:['detach','cancel'], detached:['verify'],
}
function Receipt({plan}: {plan:Plan}) {
  const {t}=useTranslation()
  return <div className="space-y-2">
    {!!plan.groupId&&<span>{t('opsBoard.group')} #{plan.groupId}</span>}
    {plan.members?.map(m=><div key={m.id} className="flex flex-wrap items-center gap-2 rounded-md bg-muted/50 px-3 py-2">
      <span className="text-muted-foreground">{t('opsBoard.'+m.role)} · #{m.id}</span>
      <strong>{m.name}</strong><span>{m.state}</span>
      {m.snapshotId && <span>{t('opsBoard.archiveId')} #{m.snapshotId}</span>}
      {m.role==='gateway' && <span>{t('opsBoard.'+(m.held?'locked':'unlocked'))} · {t('opsBoard.joins')} {m.arrivals}</span>}
      <span className="ml-auto tabular-nums">{m.online!=null ? t('opsBoard.online')+' '+m.online : m.fresh ? '✓' : '—'}</span>
    </div>)}
    {!!plan.blockers?.length && <p role="alert">{t('opsBoard.blocked')} · {[...new Set(plan.blockers)].map(b=>t('opsBoard.issue.'+b,{defaultValue:b})).join(' · ')}</p>}
  </div>
}
function Ticket({plan,refresh,review,accept}: {plan:Plan;refresh:()=>void;review:boolean;accept?:(result:Plan)=>void}) {
  const {t}=useTranslation()
  const owner=useAuthStore(s=>s.claimsUserId)===plan.ownerId
  const [phrase,setPhrase]=useState('')
  const [delegate,grant]=useState(false)
  const change=useMutation({mutationFn:async(action:string)=>(await api.post<Plan>(deskRoot+'operations/'+plan.id+'/'+action,{
    delegate:action==='approve'&&delegate,revision:plan.revision,digest:plan.digest,confirmation:phrase,
  },{timeout:1200000})).data,retry:false,onSuccess:accept,onSettled:()=>{setPhrase('');refresh()}})
  const options=plan.state==='approved' && plan.kind==='retire'?['archive','cancel']:steps[plan.state]??[]
  const buttons=options.filter(a=>a==='approve'?!owner&&review:owner)
  return <article className="grid gap-3 rounded-lg border p-4 text-sm" aria-label={'#'+plan.id}>
    <header className="flex flex-wrap items-center gap-3"><strong>#{plan.id} · {t('opsBoard.'+plan.kind)}</strong>
      <span>{plan.reason}</span><span className="ml-auto font-medium">{t('opsBoard.state.'+plan.state)}</span></header>
    <Receipt plan={plan}/>
    {plan.delegated&&<p>{t('opsBoard.delegated')}</p>}
    {plan.fromAgent&&buttons.includes('approve')&&<label><input type="checkbox" checked={delegate} onChange={e=>grant(e.target.checked)}/> {t('opsBoard.delegate')}</label>}
    {plan.busy && <p role="status">{t('opsBoard.'+plan.busy)}…</p>}
    {(plan.failure||change.isError) && <p role="alert">{t(plan.failure==='PLAYERS_ONLINE'?'opsBoard.players':'opsBoard.recheck')}</p>}
    {change.isSuccess && change.data?.members?.[0]?.fresh && plan.state==='detached' && <p role="status">{t('opsBoard.verified')}</p>}
    {plan.state==='reopened' && <p>{t('opsBoard.return')}</p>}
    {!!buttons.length && <fieldset className="grid min-w-0 gap-3" disabled={!!plan.busy||change.isPending}>
      <Field label={t('opsBoard.confirm')+' '+plan.confirmation} value={phrase} onChange={setPhrase}/>
      <div className="flex flex-wrap gap-2">{buttons.map(a=><Button key={a} size="sm" variant={['stop','detach'].includes(a)?'destructive':a==='cancel'?'outline':'default'}
        disabled={phrase!==plan.confirmation || (a!=='cancel' && plan.blockers.length>0)}
        onClick={()=>change.mutate(a)}>{t('opsBoard.'+a)}</Button>)}</div>
    </fieldset>}
  </article>
}
export function Archives(){
  const {t}=useTranslation()
  const [show,toggle]=useState(false)
  const list=useDeskQuery<{items:Plan[]}>('archives',show)
  return <div className="space-y-3 text-sm">
    <Button size="sm" variant="outline" aria-expanded={show} onClick={()=>toggle(!show)}>{t('opsBoard.archives')}</Button>
    {show&&<><p>{t('opsBoard.keep')}</p>
      {list.isError&&<p role="alert">{t('opsBoard.recheck')}</p>}
      {list.data?.items.length===0&&<p>{t('opsBoard.empty')}</p>}
      {list.data?.items.map(v=><Ticket key={v.id} plan={v} review={false} refresh={()=>void list.refetch()}/>)}</>}
  </div>
}
const ids=(s:string)=>s.trim()?s.trim().split(/[,，\s]+/).map(Number):[]
export function OperationBoard({target,publish,review}:{target:number;publish:boolean;review:boolean}){
  const {t}=useTranslation()
  const [kind,choose]=useState('drain')
  const [additional,backends]=useState('')
  const [entry,gateways]=useState('')
  const [safe,refuge]=useState('')
  const [reason,describe]=useState('')
  const actor=useAuthStore(s=>s.claimsUserId)
  const list=useDeskQuery<{items:Plan[]}>('operations/'+target)
  const cache=useQueryClient()
  const accept=(result:Plan)=>{
    cache.setQueryData<{items:Plan[]}>(['release-desk',actor,'operations/'+target],old=>{
      if(!old||!result.id||!result.members?.length)return old
      return {items:old.items.map(v=>v.id===result.id&&v.revision<result.revision?result:v)}
    })
  }
  const refresh=()=>{void list.refetch();void cache.invalidateQueries({queryKey:['release-desk'],predicate:q=>q.queryKey[2]==='archives'})}
  const drain=kind==='drain'
  const input={kind,reason,targets:[target,...(drain?ids(additional):[])],gateways:drain?ids(entry):[],refuge:drain?Number(safe):0}
  const numbers=[...input.targets,...input.gateways,...(drain?[input.refuge]:[])]
  const valid=numbers.every(n=>n>0&&Number.isSafeInteger(n))&&new Set(numbers).size===numbers.length&&(!drain||input.gateways.length>0)&&reason.trim().length>=4
  const job=useMutation({mutationFn:async(digest?:string)=>{
    const v=(await api.post<Plan>(deskRoot+'operations/'+(digest?'request':'preview'),{...input,digest})).data
    return {v,key:JSON.stringify(input)}
  },retry:false,onSuccess:({v})=>{if(v.id){describe('');refresh()}}})
  const preview=job.data?.key===JSON.stringify(input)&&!job.data.v.id?job.data.v:undefined
  return <Panel title={t('opsBoard.title')} bodyClassName="grid gap-4 text-sm">
    <div className="flex items-center gap-3"><p>{t('opsBoard.flow')}</p>
      <Button size="sm" className="ml-auto" variant="outline" onClick={refresh}>{t('opsBoard.refresh')}</Button></div>
    {list.isError&&<p role="alert">{t('opsBoard.recheck')}</p>}
    {list.data?.items.map(v=><Ticket key={v.id+'-'+v.revision} plan={v} review={review} refresh={refresh} accept={accept}/>)}
    {publish&&!list.isError&&list.data&&!list.data.items.some(p=>!['cancelled','completed','detached'].includes(p.state))&&<fieldset className="grid min-w-0 gap-4 border-t pt-4" disabled={job.isPending}>
      <div className="flex gap-2">{['drain','retire'].map(k=><Button key={k} aria-pressed={kind===k} variant={kind===k?'default':'outline'} size="sm" onClick={()=>choose(k)}>{t('opsBoard.'+k)}</Button>)}</div>
      {drain?<div className="grid gap-4 md:grid-cols-3">
        <Field label={t('opsBoard.entries')} value={entry} onChange={gateways}/>
        <Field label={t('opsBoard.more')+' · #'+target} value={additional} onChange={backends}/>
        <Field label={t('opsBoard.safe')} value={safe} onChange={refuge}/>
      </div>:<p>{t('opsBoard.keep')}</p>}
      <Field label={t('opsBoard.reason')} value={reason} onChange={describe}/>
      {job.isError && <p role="alert">{t('opsBoard.recheck')}</p>}
      {preview&&<Receipt plan={preview}/>}
      <div className="flex gap-2"><Button disabled={!valid} variant="outline" onClick={()=>job.mutate(undefined)}>{t('opsBoard.preview')}</Button>
        <Button disabled={!valid||!preview||!!preview.blockers.length} onClick={()=>job.mutate(preview?.digest)}>{t('opsBoard.request')}</Button></div>
    </fieldset>}
  </Panel>
}
