import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import type { InstanceInfo } from '@/lib/instances/instance-types'

interface Props {
  instance: InstanceInfo
  offline?: boolean
  onRecheck?: () => void
  disabled?: boolean
}

/** 业务存活与控制通道互相独立。断线时只展示上次确认时间，不沿用旧的在线判断。 */
export function InstanceLifecyclePanel({ instance, offline, onRecheck, disabled }: Props) {
  const { t, i18n } = useTranslation()
  const observation = instance.lifecycle
  const disconnected = offline || observation?.workerOffline
  const unknown = t('instances.lifecycle.unconfirmed')
  const state = (value?: string) => {
    if (disconnected) return unknown
    if (value === 'running') return t('instances.lifecycle.alive')
    if (value === 'exited') return t('instances.lifecycle.exited')
    return unknown
  }
  const time = (ms?: number) => ms ? new Date(ms).toLocaleString(i18n.language) : '—'
  const connection = disconnected ? t('instances.lifecycle.workerOffline') : !observation || observation.inFlight
    ? unknown : observation.connected ? t('instances.lifecycle.connected') : t('instances.lifecycle.disconnected')
  const restart = observation?.circuitReason ? t('instances.lifecycle.suspended') : !observation || disconnected || observation.inFlight
    ? unknown : observation.autoRestart ? t('instances.lifecycle.enabled') : t('instances.lifecycle.disabled')
  const fields = [
    [t('instances.lifecycle.business'), state(observation?.business)],
    [t('instances.lifecycle.wrapper'), state(observation?.wrapper)],
    [t('instances.lifecycle.connection'), connection],
    [t('instances.lifecycle.restartPolicy'), restart],
    [t('instances.lifecycle.checkedAt'), time(observation?.checkedAtMs)],
    [t('instances.lifecycle.confirmedAt'), time(observation?.confirmedAtMs)],
  ]
  return (
    <section data-testid="instance-process-facts" className="flex shrink-0 items-start gap-2 rounded-md border bg-card px-3 py-2 text-xs">
      <div className="min-w-0 flex-1">
        <dl className="flex flex-wrap gap-x-4 gap-y-1">
          {fields.map(([label, value]) => (
            <div key={label} className="flex gap-1.5">
              <dt className="text-muted-foreground">{label}</dt>
              <dd className="font-medium tabular-nums">{value}</dd>
            </div>
          ))}
        </dl>
        {observation?.circuitReason && (
          <div className="mt-1.5 break-words text-status-warning">
            <p className="font-semibold">{observation.circuitReason}</p>
            <p>{t('instances.lifecycle.countRules', { legacy: instance.crashCount ?? '—' })}</p>
          </div>
        )}
      </div>
      {onRecheck && <Button size="sm" variant="outline" disabled={disabled} onClick={onRecheck}>{t('instances.lifecycle.recheck')}</Button>}
    </section>
  )
}
