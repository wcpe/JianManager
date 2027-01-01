import { useSearchParams } from 'react-router'
import { useBotStressSessions } from '@/api/bots'
import { mergeSearchParams, readSessionsFilter } from '@/lib/bot-load/bot-load-url-state'
import { SESSIONS_TAB_PAGE_SIZE, SessionsTabView } from '@/components/views/bot-load/SessionsTabView'
import { RunActions } from '@/components/bot-load/RunActions'

export default function BotLoadSessionsTab() {
  const [params, setParams] = useSearchParams()
  const filter = readSessionsFilter(params)
  const sessions = useBotStressSessions({ ...filter, page: filter.page ?? 1, pageSize: SESSIONS_TAB_PAGE_SIZE })
  return <SessionsTabView
    filter={filter}
    data={sessions.data}
    isLoading={sessions.isLoading}
    isError={sessions.isError}
    onRefresh={() => void sessions.refetch()}
    onFilter={patch => setParams(prev => mergeSearchParams(prev, { page: null, ...patch }), { replace: true })}
    renderActions={run => <RunActions run={run} />}
  />
}
