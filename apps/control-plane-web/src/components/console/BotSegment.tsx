import { BotConsole, SelectionControls } from '@/components/bots/BotControls'
import { useBotPresence } from '@/lib/bot-load/use-bot-presence'
import { parseBotConfig } from '@/lib/bots/bot-list'
import { ActiveRuns } from '@/components/bot-load/RunActions'
import { QuickLoadButton } from '@/components/bot-load/QuickLoadDialog'
import { usePermissionsStore } from '@/stores/permissions'
import { useState } from 'react'
import { toast } from 'sonner'
import { useBots, useBotSummary, useBotBatch, type BotInfo } from '@/api/bots'
import type { BotBatchFilter } from '@/lib/bots/bot'
import CreateBotDialog from './CreateBotDialog'
import BotSegmentView from '@/components/views/instances/BotSegment'

const PAGE_SIZE = 50

/**
 * Bot 段的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层持有筛选与分页（取数依赖它们）、取聚合与列表、
 * 接批量/改行为/删除三个动作、注入已迁包的创建对话框。保留同路径的默认导出与同一套 props，
 * 调用点无需改动。
 */
export default function BotSegment({ instanceId }: { instanceId: number }) {
  // 工具栏筛选状态（变更后回到第 1 页）
  const [q, setQ] = useState('')
  const [statusFilter, setStatusFilter] = useState('')
  const [behaviorFilter, setBehaviorFilter] = useState('')
  const [page, setPage] = useState(1)
  const [kind, setKind] = useState<BotInfo['kind']>()
  const [detail, setDetail] = useState<number>()

  const canManage = usePermissionsStore(s => s.hasPerm('bot.manage'))
  const resetPage = () => setPage(1)

  // 列表筛选维度（与摘要/批量共用），空串表示不限
  const filter: BotBatchFilter = {
    instanceId, kind,
    ...(statusFilter ? { status: statusFilter } : {}),
    ...(behaviorFilter ? { behavior: behaviorFilter } : {}),
    ...(q.trim() ? { q: q.trim() } : {}),
  }

  const { data: summary } = useBotSummary({ instanceId })
  const { data: botList, isLoading } = useBots({ ...filter, page, pageSize: PAGE_SIZE })
  const presence = useBotPresence(!!botList?.items.some(bot => bot.status === 'connected' || bot.status === 'connecting'))
  const batch = useBotBatch()

  return (
    <>
    {detail && <BotConsole key={detail} id={detail} onClose={() => setDetail(undefined)} />}
    <BotSegmentView
      canManage={canManage}
      onOpenBot={setDetail}
      kind={kind}
      onKind={value => { setKind(value); resetPage() }}
      selectionDialog={(bots, close) => <SelectionControls bots={bots} onClose={close} />}
      quickLoad={canManage && <QuickLoadButton key={instanceId} instanceId={instanceId} />}
      activeRuns={<ActiveRuns instanceId={instanceId} />}
      instanceId={instanceId}
      q={q}
      onQChange={(v) => {
        setQ(v)
        resetPage()
      }}
      statusFilter={statusFilter}
      onStatusFilterChange={(v) => {
        setStatusFilter(v)
        resetPage()
      }}
      behaviorFilter={behaviorFilter}
      onBehaviorFilterChange={(v) => {
        setBehaviorFilter(v)
        resetPage()
      }}
      page={page}
      onPageChange={setPage}
      summary={summary}
      bots={(botList?.items ?? []).map(bot => ({
        ...bot, location: presence({ ...bot, username: parseBotConfig(bot.config)?.username }),
      }))}
      total={botList?.total ?? 0}
      loading={isLoading}
      createDialog={({ open, onOpenChange }) => (
        <CreateBotDialog open={open} onOpenChange={onOpenChange} instanceId={instanceId}
          onCreated={bot => {
            setStatusFilter('')
            setBehaviorFilter('')
            setKind(undefined)
            setQ(bot.name)
            resetPage()
            setDetail(bot.id)
          }} />
      )}
      onBatch={(payload) => batch.mutateAsync(payload)}
      notify={(kind, message) => {
        if (kind === 'success') toast.success(message)
        else toast.error(message)
      }}
    />
    </>
  )
}
