import { useTranslation } from 'react-i18next'
import { cn } from '@jianmanager/ui'
import type { BotStressSession } from '@/api/bots'

export function RunState({ run }: { run: BotStressSession }) {
  const { t } = useTranslation()
  const state = run.runState || run.status
  return <span className={cn('inline-flex items-center gap-1.5 rounded-full bg-muted px-2 py-1 text-xs font-medium',
    ['running', 'completed'].includes(state) && 'bg-status-success/10 text-status-success',
    ['failed', 'error', 'degraded'].includes(state) && 'bg-status-danger/10 text-status-danger',
    ['starting', 'stopping', 'cancelling'].includes(state) && 'bg-status-warning/10 text-status-warning')}>
    <span className="size-1.5 rounded-full bg-current" />
    {run.runState ? t('botLoad.runState_' + state, state) : t('bots.stressStatus_' + state, state)}
  </span>
}

export function RunProgress({ run, compact }: { run: BotStressSession; compact?: boolean }) {
  const { t } = useTranslation()
  const by = run.counts.byStatus ?? {}
  const online = run.loadCounts?.connected ?? by.connected ?? 0
  const failed = run.loadCounts?.failed ?? ((by.error ?? 0) + (by.failed ?? 0) + (by.not_found ?? 0))
  const target = run.targetBots || run.count
  const connecting = run.loadCounts?.connecting ?? by.connecting ?? 0
  const disconnected = run.loadCounts?.disconnected ?? by.disconnected ?? 0
  return <div className="space-y-1.5 text-xs tabular-nums">
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span>{t('bots.online')} <strong className="text-sm">{online}/{target}</strong></span>
      {failed > 0 && <span className="text-status-danger">{t('botOps.failed')} {failed}</span>}
      {connecting > 0 && <span className="text-status-warning">{t('bots.connecting')} {connecting}</span>}
    </div>
    {!compact && <>
      <div className="h-1 max-w-56 overflow-hidden rounded-full bg-muted">
        <div className="h-full bg-status-success" style={{ width: Math.min(100, online * 100 / Math.max(1, target)) + '%' }} />
      </div>
      <div className="flex flex-wrap gap-x-2 text-muted-foreground">
        <span>{t('botOps.registered')} <span>{run.counts.total}/{target}</span></span>
        {(by.pending ?? 0) > 0 && <span>{t('bots.status_pending')} {by.pending}</span>}
        {disconnected > 0 && <span>{t('bots.disconnected')} {disconnected}</span>}
        {!!by.stopped && <span>{t('bots.status_stopped')} {by.stopped}</span>}
      </div>
    </>}
  </div>
}
