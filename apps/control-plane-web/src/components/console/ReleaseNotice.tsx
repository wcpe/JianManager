import { ActionHint } from '@/components/views/console/ActionHint'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { BookOpen } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import { useUpgrade } from '@/api/upgrade'
import { guidesSince } from '@/pages/releaseGuides'

export default function ReleaseNotice(){
  const {t}=useTranslation()
  const {id,guided,release,read}=useUpgrade()
  const [manual,setManual]=useState<boolean>()
  const nav=useNavigate()
  const data=release.data
  if(!guided||!data)return null
  const key='jm-release-'+id+'-'+data.version
  let deferred:boolean
  try{deferred=sessionStorage.getItem(key)==='1'}catch{deferred=false}
  const close=()=>{
    try{sessionStorage.setItem(key,'1')}catch{ /* Session-only dismissal still works. */ }
    setManual(false)
  }
  const items=guidesSince(data.version,data.previous)
  return <Popover key={data.version} open={manual??(!data.seen&&!deferred)} onOpenChange={v=>v?setManual(true):close()}>
    <ActionHint label={t('consoleUX.updates')}><PopoverTrigger asChild><Button aria-label={t('consoleUX.updates')}  size="icon" variant="ghost" className="relative">
      <BookOpen/>{!data.seen&&<span className="absolute top-1 right-1 size-2 rounded-full bg-primary"/>}
    </Button></PopoverTrigger></ActionHint>
    <PopoverContent align="end" className="w-80 max-w-[94vw] space-y-3 p-4 text-sm">
      <div className="font-semibold">{t('onboard.new')}</div>
      <p className="break-all font-mono text-xs text-muted-foreground">{data.version}</p>
      {items.length>0?<ul className="list-disc space-y-1 pl-5">{items.map(x=><li key={x}>{t('walk.'+x)}</li>)}</ul>:<p>{t('onboard.notice')}</p>}
      <Button className="w-full" onClick={()=>{close();nav('/whats-new')}}>{t('onboard.releases')}</Button>
      <div className="flex justify-between">
        <Button size="sm" variant="ghost" onClick={close}>{t('onboard.later')}</Button>
        {!data.seen&&<Button size="sm" variant="outline" disabled={read.isPending} onClick={()=>read.mutate(data.version,{onSuccess:close})}>{t('onboard.ack')}</Button>}
      </div>
      {read.error&&<p role="alert">{t('firstRun.retry')}</p>}
    </PopoverContent>
  </Popover>
}
