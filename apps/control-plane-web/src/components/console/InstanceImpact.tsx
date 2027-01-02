import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Users, Bot, Activity, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { useBotStressSessions, useBotSummary } from '@/api/bots'
import { useInstanceMetrics } from '@/api/metrics'
import { usePermissionsStore } from '@/stores/permissions'

/** 仅在确认弹窗内订阅。权限不足、失败及过期的快照都不应显示为零。 */
export default function InstanceImpact({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const canRead = usePermissionsStore(s => s.hasPerm('bot.read'))
  const players = useInstanceMetrics(instanceId)
  const bots = useBotSummary({ instanceId }, { enabled: canRead })
  const runs = useBotStressSessions({ instanceId, runState: 'active', pageSize: 1 }, { enabled: canRead })
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 5000)
    return () => window.clearInterval(timer)
  }, [])
  const available = (query: typeof bots | typeof runs | typeof players) =>
    query.isSuccess && !query.isPlaceholderData && now - query.dataUpdatedAt < 30_000
  const online = available(players) && players.data?.playersAvailable ? players.data.onlinePlayers : undefined
  const counts = canRead && available(bots) ? bots.data?.byStatus : undefined
  const connected = counts ? (counts.connected ?? 0) + (counts.connecting ?? 0) : undefined
  const active = canRead && available(runs) ? runs.data?.total : undefined
  const queries = canRead ? [players, bots, runs] : [players]
  const times = queries.filter(available).map(q => q.dataUpdatedAt)
  const busy = queries.some(q => q.isFetching)
  const values = [
    { Icon: Users, label: t('opsDetail.online'), value: online },
    { Icon: Bot, label: t('opsDetail.bots'), value: connected },
    { Icon: Activity, label: t('opsDetail.runs'), value: active },
  ]
  return (
    <section className="space-y-2 rounded-lg border bg-muted/20 p-3" data-testid="instance-impact">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className="font-medium">{t('opsDetail.impact')}</span>
        <Button type="button" variant="ghost" size="xs" disabled={busy}
          aria-label={t('common.refresh')} onClick={() => queries.forEach(q => void q.refetch())}>
          <RefreshCw className={busy ? 'size-3 animate-spin' : 'size-3'} />
          {times.length > 0 ? new Date(Math.min(...times)).toLocaleTimeString() : t('common.refresh')}
        </Button>
      </div>
      <dl className="grid grid-cols-3 gap-2 text-xs">
        {values.map(({ Icon, label, value }) => (
          <div className="min-w-0" key={label}>
            <dt className="flex items-center gap-1 text-muted-foreground"><Icon className="size-3.5 shrink-0" />{label}</dt>
            <dd className="mt-1 font-semibold tabular-nums">{value ?? t('opsDetail.unknown')}</dd>
          </div>
        ))}
      </dl>
      {active !== undefined && active > 0 && <p className="text-xs text-status-warning">{t('opsDetail.runWarning')}</p>}
      {values.some(v => v.value == null) && <p className="text-xs text-muted-foreground">{t('opsDetail.unavailable')}</p>}
    </section>
  )
}
