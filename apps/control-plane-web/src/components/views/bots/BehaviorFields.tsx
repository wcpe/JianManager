import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Input } from '@jianmanager/ui/components/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { acceptsTarget, behaviors, validTarget } from '@/lib/bots/bot-control'

interface Props {
  behavior: string
  target: string
  onTarget: (target: string) => void
  players?: string[]
}

export function BehaviorTarget({ behavior, target, onTarget, players }: Props) {
  const { t } = useTranslation()
  const id = useId()
  if (!acceptsTarget(behavior)) return null
  const follow = behavior === 'follow'
  const guard = behavior === 'guard'
  const invalid = !validTarget(behavior, target)
  return <div className="min-w-0 space-y-1">
    <label className="text-sm font-medium" htmlFor={id}>{t(follow ? 'bots.followTarget' : guard ? 'botControl.guardPoint' : 'bots.patrolPath')}</label>
    <Input id={id} value={target} list={follow ? id + '-players' : undefined} maxLength={follow ? 16 : 256}
      onChange={e => onTarget(e.target.value)} aria-invalid={invalid && !!target}
      placeholder={follow ? 'Steve' : guard ? '0,64,0' : '0,64,0;10,64,0'} />
    {follow && <datalist id={id + '-players'}>{players?.map(name => <option key={name} value={name} />)}</datalist>}
    <p className={'text-xs ' + (invalid && target ? 'text-destructive' : 'text-muted-foreground')}>
      {t(follow ? 'botControl.followHint' : guard ? 'botControl.guardHint' : 'botControl.pathHint')}
    </p>
  </div>
}

export function BehaviorFields({ onChange, ...props }: Props & { onChange: (name: string) => void }) {
  const { t } = useTranslation()
  return <div className="min-w-0 space-y-2">
    <Select value={props.behavior} onValueChange={value => { onChange(value); props.onTarget('') }}>
      <SelectTrigger className="w-full" aria-label={t('bots.behavior')}><SelectValue /></SelectTrigger>
      <SelectContent>{behaviors.map(b => <SelectItem key={b} value={b}>{t('bots.' + b)}</SelectItem>)}</SelectContent>
    </Select>
    <BehaviorTarget {...props} />
  </div>
}
