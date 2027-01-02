import { useTranslation } from 'react-i18next'
import { Activity, Archive, Bell, BookOpen, Cable, CheckCheck, CircleCheck, ClipboardCheck, FileCheck2, FolderGit2, GitBranch, Globe, KeyRound, Layers, ListChecks, LockKeyhole, Monitor, MousePointerClick, PanelsTopLeft, Plug, ScrollText, Server, ShieldCheck, UserRound, type LucideIcon } from 'lucide-react'

const diagrams: Record<string, [LucideIcon, LucideIcon, LucideIcon]>={
  environment:[Monitor,ShieldCheck,CircleCheck], account:[UserRound,KeyRound,ShieldCheck],
  worker:[ShieldCheck,Server,Activity], git:[FolderGit2,GitBranch,FileCheck2],
  access:[Globe,LockKeyhole,Plug], review:[ClipboardCheck,CheckCheck,CircleCheck],
  https:[Globe,LockKeyhole,ShieldCheck], mcp:[Plug,KeyRound,Cable],pull:[KeyRound,FolderGit2,Archive],
  history:[Bell,BookOpen,MousePointerClick], navigation:[PanelsTopLeft,Layers,MousePointerClick],
  diagnostics:[Activity,ScrollText,CircleCheck], messages:[ListChecks,Bell,ClipboardCheck],
}
export function StepDiagram({topic}:{topic:string}) {
 const {t}=useTranslation()
 const key=({admin:'account',node:'worker',repo:'git',audit:'review'}as Record<string,string>)[topic]??topic
 const icons=diagrams[key]
 if(!icons)return null
 const labels=t('diagram.'+key).split(' · ')
 return <figure aria-label={labels.join(' → ')} className="rounded-xl border border-primary/15 bg-primary/5 px-3 py-3" data-slot="step-diagram">
   <div className="relative grid grid-cols-3">
    <svg aria-hidden viewBox="0 0 300 36" preserveAspectRatio="none" className="absolute inset-x-0 top-0 h-9 w-full text-primary/55">
      <path d="M66 18H132 M168 18H234" stroke="currentColor" fill="none" strokeDasharray="3 3" strokeWidth="1.5"/>
      <path d="m125 13 6 5-6 5m102-10 6 5-6 5" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" fill="none"/>
    </svg>
    {icons.map((Icon,i)=><div key={i} className="relative flex min-w-0 flex-col items-center gap-1.5 text-center text-xs font-medium">
     <span className={'grid size-9 place-items-center rounded-full border border-primary/20 '+(i===2?'bg-primary text-primary-foreground':'bg-background text-primary')}><Icon aria-hidden className="size-[18px]"/></span>
     <span className="px-1">{labels[i]}</span>
    </div>)}
   </div>
 </figure>
}
