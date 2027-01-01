import { useMemo, useState } from 'react'
import { usePermissionsStore } from '@/stores/permissions'
import { BotJourney, type JourneyWindow } from './BotJourney'
import { useBotPresence } from '@/lib/bot-load/use-bot-presence'
import { useSearchParams } from 'react-router'
import { SESSION_BOTS_PAGE_SIZE, SessionBots as SessionBotsView } from '@/components/views/bot-load/session/SessionBots'
import { useBotLoadRunBots } from '@/api/bot-load'
import { readBotFilter, writeBotFilter } from '@/lib/bot-load/bot-load-filters'

/**
 * 会话 Bot 列表接线层：过滤条件与页码在 URL 上（可分享深链），展示层已回迁应用侧。
 */
export function SessionBots({ runId, instanceId, window }: { runId: number | string; instanceId: number; window: JourneyWindow }) {
  const [name, setName] = useState('')
  const canReadLogs = usePermissionsStore(s => s.hasPerm('log.read'))
  const [params, setParams] = useSearchParams()
  const filter = useMemo(() => readBotFilter(params), [params])

  const query = useBotLoadRunBots(runId, {
    page: filter.page,
    pageSize: SESSION_BOTS_PAGE_SIZE,
    q: filter.q,
    status: filter.status,
    executorNodeId: filter.node,
    stepId: filter.step,
    errorCode: filter.error,
  })

  const presence = useBotPresence(!!query.data?.items.some(bot => bot.status === 'connected' || bot.status === 'connecting'))

  return (
    <>
      {name && canReadLogs && <BotJourney name={name} window={window} onClose={() => setName('')} />}
      <SessionBotsView
        onJourney={canReadLogs && window.startedAt ? setName : undefined}
        location={bot => presence({ ...bot, instanceId })}
        filter={filter}
        onFilterChange={(partial) =>
          setParams(writeBotFilter(params, { ...filter, ...partial }), { replace: true })
        }
        data={query.data}
        isLoading={query.isLoading}
        isError={query.isError}
      />
    </>
  )
}
