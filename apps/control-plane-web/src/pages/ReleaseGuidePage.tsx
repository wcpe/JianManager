import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { ArrowLeft, ArrowRight, Check, CirclePlay, History } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { useUpgrade } from '@/api/upgrade'
import { useSystemInfo } from '@/api/systemInfo'
import { StepDiagram } from '@/components/views/console/StepDiagram'
import { actions, guidesSince, releaseFor, releases } from './releaseGuides'

export default function ReleaseGuidePage(){
  const {t}=useTranslation()
  const {guided,release,read}=useUpgrade()
  const sys=useSystemInfo()
  const current=release.data?.version||sys.data?.version||__APP_VERSION__
  const [selected,pick]=useState('')
  const [step,setStep]=useState(0)
  const version=selected||current
  const entry=releaseFor(version)
  const list=Array.from(new Set([current,...releases.map(r=>String(r.version)).filter(v=>v!=='Unreleased'),...Object.keys(__RELEASE_NOTES__)]))
  const notes=__RELEASE_NOTES__[version]??[]
  const items=entry?.items??[]
  const active=items[step]
  const pending=guidesSince(current,release.data?.previous||'')
  return <main className="min-h-dvh bg-muted/40 p-4 sm:px-8 sm:py-10">
    <div className="mx-auto max-w-5xl space-y-5">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3"><History className="size-6 text-primary"/><h1 className="text-2xl font-semibold">{t('consoleUX.updates')}</h1></div>
        <Button asChild variant="outline"><Link to="/"><ArrowLeft/>{t('onboard.back')}</Link></Button>
      </header>
      <div className="grid items-start gap-4 md:grid-cols-[17rem_1fr]">
        <aside className="max-h-56 space-y-1 overflow-y-auto rounded-xl border bg-background p-3 md:max-h-[76vh]">
          <h2 className="px-2 py-1 text-xs font-medium text-muted-foreground">{t('onboard.history')}</h2>
          {list.map(v=><button type="button" key={v} onClick={()=>{pick(v);setStep(0)}} aria-pressed={v===version}
            className="block w-full rounded-md p-2 text-left font-mono text-xs break-all hover:bg-muted aria-pressed:bg-primary/10 aria-pressed:text-primary">
            {v===current&&<span className="mb-1 block font-sans text-xs font-semibold">{t('onboard.current')}</span>}{v}
          </button>)}
        </aside>
        <section className="min-w-0 space-y-5 rounded-xl border bg-background p-5 sm:p-7">
          <div><p className="text-xs font-medium text-muted-foreground">{t('onboard.releases')}</p><h2 className="mt-1 text-xl font-semibold break-all">{version}</h2></div>
          {guided&&<p className="text-sm text-muted-foreground">{t('onboard.notice')}</p>}
          {guided&&version===current&&release.data?.previous&&<p className="break-all text-xs">{t('onboard.previous')} · {release.data.previous}</p>}
          {entry&&items.length>0&&<ol className="space-y-3">{items.map((item,i)=><li key={item} className="rounded-lg border p-3">
            <div className="flex items-start gap-3"><span className="grid size-6 shrink-0 place-content-center rounded-full bg-primary/10 text-xs font-semibold text-primary">{i+1}</span>
             <div className="min-w-0 flex-1"><strong className="text-sm">{t('walk.'+item)}</strong>
             <p className="mt-1 text-sm text-muted-foreground">{t('walk.'+item+'Hint')}</p></div>
             {guided&&<Button size="icon" variant="ghost" aria-label={t('onboard.replay')+' · '+t('walk.'+item)} onClick={()=>setStep(i)}><CirclePlay/></Button>}
            </div>
          </li>)}</ol>}
          {active&&guided&&<div className="space-y-3 rounded-xl border p-4 text-sm" aria-live="polite">
            <StepDiagram topic={active}/>
            <p className="font-medium">{t('onboard.replay')} · {step+1} / {items.length}</p>
            <p>{t('walk.'+active+'How')}</p>
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" size="sm" disabled={!step} onClick={()=>setStep(step-1)}>{t('firstRun.back')}</Button>
              <Button size="sm" asChild><Link to={actions[active]}>{t('onboard.open')}<ArrowRight/></Link></Button>
              <Button size="sm" variant="outline" onClick={()=>setStep(step+1===items.length?-1:step+1)}>{t(step+1===items.length?'common.close':'firstRun.next')}</Button>
            </div>
          </div>}
          {notes.length>0&&<details open={!items.length}><summary className="cursor-pointer text-sm font-semibold">{t('onboard.more')} · {notes.length}</summary>
            <ul className="mt-3 list-disc space-y-3 pl-5 text-sm leading-6 break-words">{notes.map((line,i)=><li key={i}>{line}</li>)}</ul>
          </details>}
          {!entry&&!notes.length&&<p>{t('walk.unavailable')}</p>}
          {guided&&<div className="flex flex-wrap gap-2 border-t pt-4">
            {items.length>0&&<Button onClick={()=>setStep(0)}><CirclePlay/>{t('onboard.replay')}</Button>}

            {version===current&&release.data&&<Button disabled={read.isPending||release.data.seen} variant="ghost" onClick={()=>read.mutate(current)}>
              <Check/>{t(release.data.seen?'onboard.read':'onboard.ack')}</Button>}
          </div>}
          {guided&&version===current&&pending.length>items.length&&!release.data?.seen&&<p className="text-sm">{t('walk.missed')}</p>}
          {!!(release.error||read.error)&&<p role="alert">{t('firstRun.retry')}</p>}
        </section>
      </div>
    </div>
  </main>
}
