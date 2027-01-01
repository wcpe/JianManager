import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { useBotLoadRunBots } from '@/api/bot-load'
import type { BotStressSession } from '@/api/bots'
import { useBotPresence } from '@/lib/bot-load/use-bot-presence'
import { useBotRouteCheck } from '@/lib/bot-load/use-bot-entry'
import { RouteResult } from './BotEntry'

function TraceBody({ run }: { run: BotStressSession }) {
  const { t } = useTranslation()
  const query = useBotLoadRunBots(run.id, { page: 1, pageSize: 5 })
  const bots = query.data?.items ?? []
  const presence = useBotPresence(bots.some(b => b.status === 'connected' || b.status === 'connecting'))
  const route = useBotRouteCheck(run.instanceId, run.config?.proxyId ?? null)
  return <div className="space-y-2 pb-1">
    <p className="text-muted-foreground">{t('botPath.after')}</p>
    {run.config?.proxyId && <RouteResult check={route} />}
    {query.isError ? <p role="alert">{t('botLoad.loadFailed')}</p> :
      query.isLoading ? <p>{t('common.loading')}</p> :
      bots.length === 0 ? <p>{t('botPath.awaiting')}</p> :
      bots.map(bot => <div key={bot.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t py-1.5">
        <strong>{bot.name}</strong>
        <span>{t('bots.status_' + bot.status, bot.status)}</span>
        <span className="text-muted-foreground">{presence({ ...bot, instanceId: run.instanceId })}</span>
        {bot.lastError && <p className="w-full break-words text-destructive">{bot.lastError}</p>}
      </div>)}
    <Link className="text-primary underline" to={'/bots/sessions/' + run.id + '?tab=bots'}>{t('botPath.allBots')}</Link>
  </div>
}

export function RunTrace({ run, expanded }: { run: BotStressSession; expanded?: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(!!expanded)
  const destination = run.config?.proxyId
    ? '#' + run.config.proxyId + ' → ' + run.config.proxyAlias
    : run.config?.server && run.config.server + ':' + run.config.port
  return <details open={open} className="col-span-full min-w-0 text-xs" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer py-1 text-primary">
      {t('botPath.trace')}{destination && ' · ' + destination}
    </summary>
    {open && <TraceBody run={run} />}
  </details>
}
