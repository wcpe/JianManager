import {useState} from 'react'
import {Link} from 'react-router'
import {useMutation,useQueryClient} from '@tanstack/react-query'
import {useTranslation} from 'react-i18next'
import {Button} from '@jianmanager/ui/components/button'
import {NativeSelect, NativeSelectOption} from '@jianmanager/ui/components/native-select'
import {useNodes} from '@/api/nodes'
import {useNodeJDKs} from '@/api/jdks'
import api from '@/api/client'
import {deskRoot,useDeskQuery} from '@/api/releaseDesk'
import {useAuthStore} from '@/stores/auth'
import {Field} from './WorkspaceUI'

type Job={id:number;kind:string;archiveId:number;source:number;destination:number;name:string;reason:string;state:string;digest:string;revision:number;confirmation:string;ownerId:number;files?:number;groupId:number;instanceId?:number;jdkId?:number}
type Archive={id:number;members:{name:string}[]}
const root=deskRoot+'archive-jobs/'
function Summary({job}:{job:Job}){
 const {t}=useTranslation()
 return <div className="space-y-1 break-words">
  <div className="flex flex-wrap items-center gap-2">
   <strong>{job.id>0?'#'+job.id+' · ':''}{t('recovery.'+job.kind)}</strong>
   <span>{t('recovery.archive')} #{job.archiveId}</span>
   <span>{t('opsBoard.group')} #{job.groupId}</span>
   <span>{t('recovery.node')} #{job.source} {job.source!==job.destination?'→ #'+job.destination:''}</span>
   <strong>{job.name}</strong>{!!job.jdkId&&<span>JDK #{job.jdkId}</span>}
   {!!job.id&&<span className="ml-auto">{t('recovery.'+job.state)}</span>}
  </div>
  <p>{job.reason}</p>
  {!!job.files&&<span>{t('recovery.files')} · {job.files}</span>}
  {!!job.instanceId&&job.state==='completed'&&<Button className="ml-3" size="sm" variant="outline" asChild><Link to={'/gitops/workbench?target='+job.instanceId}>{t('recovery.open')} #{job.instanceId}</Link></Button>}
  {job.kind==='purge'&&<p className="font-medium text-danger-ink">{t('recovery.irreversible')}</p>}
  {job.state==='failed'&&<p role="alert">{t('recovery.failure')}</p>}
 </div>
}
function JobRow({job,refresh}:{job:Job;refresh:()=>void}){
 const {t}=useTranslation()
 const mine=useAuthStore(s=>s.claimsUserId)===job.ownerId
 const [input,write]=useState('')
 const [ack,set]=useState(false)
 const update=useMutation({retry:false,mutationFn:async(action:string)=>(await api.post<Job>(root+job.id+'/'+action,{
  confirmation:input,revision:job.revision,digest:job.digest,acknowledge:ack,
 },{timeout:1600000})).data,onSettled:()=>{write('');set(false);refresh()}})
 const actions=job.state==='interrupted'&&mine?['reconcile']:job.state==='review'?(mine?['cancel']:['approve','reject']):job.state==='approved'&&mine?['execute','cancel']:[]
 return <article aria-label={'#'+job.id} className="space-y-3 rounded-lg border p-3">
  <Summary job={job}/>
  {update.isError&&<p role="alert">{t('recovery.failure')}</p>}
  {!!actions.length&&<fieldset className="space-y-3" disabled={update.isPending}>
    <Field label={t('recovery.confirm')+' '+job.confirmation} value={input} onChange={write}/>
    {(actions.includes('execute')||actions.includes('reconcile'))&&<label className="flex items-center gap-2"><input type="checkbox" checked={ack} onChange={e=>set(e.target.checked)}/>{t(job.kind==='purge'?'recovery.eraseAck':'recovery.ack')}</label>}
    <div className="flex gap-2">{actions.map(a=><Button size="sm" key={a} disabled={input!==job.confirmation||(a==='execute'||a==='reconcile')&&!ack}
     variant={a==='execute'&&job.kind==='purge'?'destructive':['cancel','reject'].includes(a)?'outline':'default'}
     onClick={()=>update.mutate(a)}>{t('recovery.'+a)}</Button>)}</div>
  </fieldset>}
 </article>
}
function PlanForm({id,refresh}:{id:number;refresh:()=>void}){
 const {t}=useTranslation()
 const nodes=useNodes({refetchInterval:20000})
 const [kind,choose]=useState('copy')
 const [from,source]=useState(0)
 const [to,target]=useState(0)
 const [jdk,select]=useState(0)
 const [name,rename]=useState('')
 const [reason,describe]=useState('')
 const replicas=useDeskQuery<{items:number[]}>('archives/'+id+'/locations')
 const jdks=useNodeJDKs(kind==='rebuild'?from:0)
 const options=nodes.data??[]
 const active=(id:number)=>options.some(n=>n.id===id&&n.status===1&&n.tunnelConnected&&!n.maintenance)
 const input={archiveId:id,source:from,destination:kind==='copy'?to:from,kind,name:kind==='rebuild'?name:'',jdkId:kind==='rebuild'?jdk:0,reason}
 const valid=active(from)&&replicas.data?.items?.includes(from)&&!!id&&reason.trim().length>=4&&(kind!=='copy'||to!==from&&active(to))&&(kind!=='rebuild'||name.startsWith('test-'))
 const plan=useMutation({retry:false,mutationFn:async(digest?:string)=>({
  job:(await api.post<Job>(root+(digest?'request':'preview'),{...input,digest})).data,key:JSON.stringify(input),
 }),onSuccess:({job})=>{if(job.id){describe('');refresh()}}})
 const preview=plan.data?.key===JSON.stringify(input)&&!plan.data.job.id?plan.data.job:undefined
 return <fieldset disabled={plan.isPending} className="grid min-w-0 gap-3 border-t pt-4">
   <div className="flex flex-wrap gap-2">{['copy','verify','rebuild','purge'].map(k=><Button key={k} size="sm" aria-pressed={k===kind} variant={k===kind?'default':'outline'} onClick={()=>choose(k)}>{t('recovery.'+k)}</Button>)}</div>
   <p className="text-muted-foreground">{t('recovery.hint.'+kind)}</p>
   <div className="grid gap-4 md:grid-cols-2">
    <label>{t('recovery.source')}<NativeSelect aria-label={t('recovery.source')} value={from} onChange={e=>{source(Number(e.target.value));select(0)}}>
      <NativeSelectOption value={0}>{t('recovery.pick')}</NativeSelectOption>
      {replicas.data?.items?.map(n=><NativeSelectOption key={n} value={n} disabled={!active(n)}>#{n} · {options.find(v=>v.id===n)?.name} {active(n)?'':t('recovery.offline')}</NativeSelectOption>)}
    </NativeSelect></label>
    {kind==='copy'&&<label>{t('recovery.destination')}<NativeSelect aria-label={t('recovery.destination')} value={to} onChange={e=>target(Number(e.target.value))}>
      <NativeSelectOption value={0}>{t('recovery.pick')}</NativeSelectOption>
      {options.map(n=><NativeSelectOption key={n.id} value={n.id} disabled={!active(n.id)||replicas.data?.items?.includes(n.id)}>#{n.id} · {n.name}</NativeSelectOption>)}
    </NativeSelect></label>}
    {kind==='rebuild'&&<><label>{t('recovery.jdk')}<NativeSelect aria-label={t('recovery.jdk')} value={jdk} onChange={e=>select(Number(e.target.value))}>
      <NativeSelectOption value={0}>{t('recovery.native')}</NativeSelectOption>
      {jdks.data?.map(j=><NativeSelectOption key={j.id} value={j.id}>#{j.id} · {j.vendor} {j.version}</NativeSelectOption>)}
    </NativeSelect></label><Field label={t('recovery.name')} value={name} onChange={rename} placeholder="test-restored"/></>}
    <Field label={t('recovery.reason')} value={reason} onChange={describe}/>
   </div>
   {(replicas.isError||nodes.isError||plan.isError)&&<p role="alert">{t('recovery.failure')}</p>}
   {preview&&<Summary job={preview}/>}
   <div className="flex flex-wrap gap-2">
    <Button disabled={!valid} size="sm" variant="outline" onClick={()=>plan.mutate(undefined)}>{t('recovery.preview')}</Button>
    <Button disabled={!preview||!valid} size="sm" onClick={()=>plan.mutate(preview?.digest)}>{t('recovery.request')}</Button>
   </div>
 </fieldset>
}
export function ArchiveCenter({admin}:{admin:boolean}){
 const {t}=useTranslation()
 const [show,toggle]=useState(false)
 const [id,select]=useState(0)
 const jobs=useDeskQuery<{items:Job[]}>('archive-jobs',show)
 const list=useDeskQuery<{items:Archive[]}>('archives',show&&admin)
 const cache=useQueryClient()
 const refresh=()=>{void cache.invalidateQueries({queryKey:['release-desk'],predicate:q=>String(q.queryKey[2]).startsWith('archive')})}
 return <div className="space-y-3 text-sm">
  <Button size="sm" variant="outline" aria-expanded={show} onClick={()=>toggle(!show)}>{t('recovery.title')}</Button>
  {show&&<section className="grid gap-3 rounded-lg border p-4">
   <div className="flex items-center gap-2"><h2 className="font-semibold">{t('recovery.title')}</h2><Button className="ml-auto" variant="outline" size="sm" onClick={refresh}>{t('opsBoard.refresh')}</Button></div>
   <p>{t('recovery.flow')}</p>
   {admin&&<NativeSelect aria-label={t('recovery.archive')} value={id} onChange={e=>select(Number(e.target.value))}>
    <NativeSelectOption value={0}>{t('recovery.archive')}</NativeSelectOption>
    {list.data?.items.map(a=><NativeSelectOption key={a.id} value={a.id}>#{a.id} · {a.members[0]?.name}</NativeSelectOption>)}
   </NativeSelect>}
   {jobs.isError||list.isError?<p role="alert">{t('recovery.failure')}</p>:null}
   {admin&&id>0&&jobs.data&&!jobs.data.items.some(j=>j.archiveId===id&&['review','approved','running','interrupted'].includes(j.state))&&<PlanForm id={id} key={id} refresh={refresh}/>}
   {jobs.data?.items.filter(v=>!id||v.archiveId===id).map(j=><JobRow job={j} key={j.id+'-'+j.revision} refresh={refresh}/>)}
   {jobs.data?.items.length===0&&<p>{t('recovery.empty')}</p>}
  </section>}
 </div>
}
