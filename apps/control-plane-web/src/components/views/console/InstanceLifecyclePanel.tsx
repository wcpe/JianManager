import { useTranslation } from 'react-i18next'
import { RefreshCw, ServerCog } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { InstancePanelFrame } from './InstancePanelFrame'

interface Props {
  instance: InstanceInfo
  offline?: boolean
  onRecheck: () => void
  disabled: boolean
  rechecking: boolean
  checked: boolean
}

/** 业务存活与控制通道互相独立。断线时只展示上次确认时间，不沿用旧的在线判断。 */
export function InstanceLifecyclePanel({ instance, offline, onRecheck, disabled, rechecking, checked }: Props) {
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
    <InstancePanelFrame
      testId="instance-process-facts"
      title={
        <span className="flex items-center gap-1.5">
          <ServerCog className="size-4 text-muted-foreground" aria-hidden />
          {t('instances.lifecycle.title')}
        </span>
      }
      actions={
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={disabled || rechecking}
          title={disabled ? t('permissions.operateDenied') : t('instances.lifecycle.recheckHint')}
          onClick={onRecheck}
        >
          <RefreshCw className={rechecking ? 'size-3.5 animate-spin motion-reduce:animate-none' : 'size-3.5'} aria-hidden />
          {t('instances.lifecycle.recheck')}
        </Button>
      }
    >
      <div className="space-y-2 px-3 py-2.5 text-xs" aria-busy={rechecking}>
        {observation ? (
          <dl className="grid grid-cols-2 gap-x-3 gap-y-3 sm:grid-cols-4">
            {fields.map(([label, value], index) => (
              <div key={label} className={index >= 4 ? 'sm:col-span-2' : undefined}>
                <dt className="text-muted-foreground">{label}</dt>
                <dd className="mt-1 break-words font-medium tabular-nums">{value}</dd>
              </div>
            ))}
          </dl>
        ) : (
          <p role="status" className="leading-relaxed text-muted-foreground">
            {offline ? t('instances.lifecycle.workerOffline')
              : checked ? t('instances.lifecycle.noDetails') : t('instances.lifecycle.noObservation')}
          </p>
        )}
        {observation?.circuitReason && (
          <div className="break-words border-t pt-2 leading-relaxed text-status-warning">
            <p className="font-semibold">{observation.circuitReason}</p>
            <p>{t('instances.lifecycle.countRules', { legacy: instance.crashCount ?? '—' })}</p>
          </div>
        )}
      </div>
    </InstancePanelFrame>
  )
}
