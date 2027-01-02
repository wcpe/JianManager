import { useBotPresence } from '@/lib/bot-load/use-bot-presence'
import { useBotEntry } from '@/lib/bot-load/use-bot-entry'
// 分组总览的展示件已回迁应用侧（迁包已撤销）：分组操作区、分组行与成员窥视在包内；
// 本层保留取数（概览 summary / 窥视 bots / 批量 mutation）、路由跳转与提示。
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate, useSearchParams } from 'react-router'
import { toast } from 'sonner'
import { useBots, useBotSummary, useBotBatch, useCreateBot, useCreateBotStressSession, type BotBatchAction, type BotListParams, type BotSummaryGroup } from '@/api/bots'
import { parseBotConfig, suggestBotServer } from '@/lib/bots/bot-list'
import { useInstance } from '@/api/instances'
import { useNodes } from '@/api/nodes'
import { useDebounced } from '@/lib/hooks/use-debounced'
import { parseBotsTab } from '@/lib/bot-load/bot-load-url-state'
import { useNarrowWorkspace } from '@/lib/hooks/use-narrow-workspace'
import { usePermissionsStore } from '@/stores/permissions'
import { QuickLoadButton } from '@/components/bot-load/QuickLoadDialog'
import { ActiveRuns } from '@/components/bot-load/RunActions'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import BotLoadSessionsTab from '@/pages/bots/BotLoadSessionsTab'
import BotLoadTemplatesTab from '@/pages/bots/BotLoadTemplatesTab'
import BotLoadWizard from '@/components/bot-load/BotLoadWizard'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import { statusCounts, toListParams, groupFilter, distribution } from '@/lib/bots/bots-overview'
import type { GroupByDim, OverviewFilter } from '@/lib/bots/bots-overview'
import { SummaryCards } from '@/components/views/bots/BotListParts'
import { BotToolbar } from '@/components/views/bots/BotToolbar'
import { BotBatchBar } from '@/components/views/bots/BotBatchBar'
import { BotGroupOverview } from '@/components/views/bots/BotGroupOverview'
import { BOT_PEEK_PAGE_SIZE, BotGroupActions, BotGroupPeek, BotGroupRow } from '@/components/views/bots/BotGroupPartsView'
import { BotStressSessionDialog } from '@/components/views/bots/BotStressSessionDialog'
import { BotConsole, SelectionControls } from '@/components/bots/BotControls'
import { batchReceipt, managed } from '@/lib/bots/bot-control'
import { BotWorktableCard } from '@/components/views/console/ConsoleLeafParts'
import type { ViewMode } from '@jianmanager/ui/components/view-toggle'
import { Plus, Terminal, FileCode2 } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { PageHeader, PageShell } from '@jianmanager/ui/components/layout'
import { InstancePicker } from '@/components/instances/InstancePicker'
import CreateBotDialogView from '@/components/views/instances/CreateBotDialog'

/** 
 * 分组窥视的取数接线层：展示件已入包，此处只做参数展开、页码状态与成员取数。
 *
 * 页码会触发重新取数，故由本层持有（与列表页码同规则）；窥视随分组展开态挂载/卸载——
 * 收起即卸载、换组即重挂（行与卡都按 `group.key` 成键），页码自然复位为 1，与原页
 * 「各窥视件自持页码」的行为一致。
 */
function BotGroupPeekContainer({ params, onOpenBot }: { params: BotListParams; onOpenBot: (id: number) => void }) {
  const { t } = useTranslation()
  const canManage = usePermissionsStore(s => s.hasPerm('bot.manage'))
  const [page, setPage] = useState(1)
  const [ids, setIds] = useState<number[]>([])
  const [showBatch, setShowBatch] = useState(false)
  const { data, isLoading } = useBots({ ...params, page, pageSize: BOT_PEEK_PAGE_SIZE })
  const presence = useBotPresence(!!data?.items.some(bot => bot.status === 'connected' || bot.status === 'connecting'))
  const selected = data?.items.filter(bot => !managed(bot) && ids.includes(bot.id)) ?? []
  return (
    <>
    {canManage && selected.length > 0 && <div className="flex flex-wrap items-center justify-between gap-2 px-4 pt-3">
      <span className="text-xs">{t('bots.batchScopeSelected', { count: selected.length })}</span>
      <Button size="sm" onClick={() => setShowBatch(true)}>{t('botControl.batch')}</Button>
      {showBatch && <SelectionControls bots={selected} onClose={() => setShowBatch(false)} />}
    </div>}
    <BotGroupPeek
      selected={ids}
      onToggle={canManage ? id => setIds(old => old.includes(id) ? old.filter(x => x !== id) : [...old, id]) : undefined}
      items={data?.items.map(bot => ({ ...bot, location: presence({ ...bot, username: parseBotConfig(bot.config)?.username }) }))}
      total={data?.total}
      isLoading={isLoading}
      page={page}
      onPage={n => { setPage(n); setIds([]); setShowBatch(false) }}
      onOpenBot={onOpenBot}
    />
    </>
  )
}

/** 
 * 全局 Bot 管理页。
 * URL 可寻址 tab：fleet / sessions / templates；旧链接默认 fleet。
 * 舰队 tab 保持聚合优先、永不全量铺开。
 */
export default function BotsPage() {
  const { t } = useTranslation()
  const [params, setParams] = useSearchParams()
  const tab = parseBotsTab(params.get('tab'))
  const navigate = useNavigate()
  const canManage = usePermissionsStore(s => s.hasPerm('bot.manage'))
  const [showWizard, setShowWizard] = useState(false)
  const [showCreate, setShowCreate] = useState(false)
  const [showStress, setShowStress] = useState(false)
  const createStressSession = useCreateBotStressSession()
  return (
    <PageShell data-page="bots">
      <PageHeader title={t('bots.title')} actions={canManage && (
        <div className="flex flex-wrap items-center gap-2">
          {tab === 'fleet' && <Button variant="outline" onClick={() => setShowCreate(true)}>
            <Plus className="size-4" />{t('bots.createBot')}
          </Button>}
          <QuickLoadButton onStarted={id => navigate('/bots/sessions/' + id + '?tab=overview')} />
        </div>
      )} />
      <Tabs value={tab} onValueChange={value => setParams({ tab: value })} className="min-w-0">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <TabsList className="max-sm:w-full">
            <TabsTrigger value="fleet">{t('botsLoad.tabFleet')}</TabsTrigger>
            <TabsTrigger value="sessions">{t('botsLoad.tabSessions')}</TabsTrigger>
            <TabsTrigger value="templates">{t('botsLoad.tabTemplates')}</TabsTrigger>
          </TabsList>
          {canManage && <div className="flex items-center gap-1">
            <Button size="sm" variant="ghost" onClick={() => setShowWizard(true)}><Terminal className="size-4" />{t('botOps.commands')}</Button>
            <Button size="sm" variant="ghost" onClick={() => setShowStress(true)}><FileCode2 className="size-4" />{t('botOps.yaml')}</Button>
          </div>}
        </div>
        <TabsContent value="fleet">
          <BotFleetTab />
        </TabsContent>
        <TabsContent value="sessions">
          <BotLoadSessionsTab />
        </TabsContent>
        <TabsContent value="templates">
          <BotLoadTemplatesTab />
        </TabsContent>
      </Tabs>

      {showCreate && <CreateBotDialogContainer open onOpenChange={setShowCreate} />}
      <BotStressSessionDialog
        open={showStress}
        onOpenChange={setShowStress}
        onCreate={async (body) => {
          const run = await createStressSession.mutateAsync(body)
          setParams({ tab: 'sessions', q: '#' + run.id })
        }}
        submitting={createStressSession.isPending}
        renderInstancePicker={(args) => <InstancePicker {...args} />}
      />
      <BotLoadWizard open={showWizard} onOpenChange={setShowWizard} />
    </PageShell>
  )
}

/** 
 * 舰队 tab：聚合优先、永不全量铺开（行为保持）。
 * 页顶概览 + 分组总览；展开才分页窥视；批量经 useBotBatch 委托。
 */
function BotFleetTab() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const narrow = useNarrowWorkspace()
  const canManage = usePermissionsStore(s => s.hasPerm('bot.manage'))
  const [kind, setKind] = useState<BotListParams['kind']>('persistent')
  const groupWrites = canManage && kind === 'persistent'
  const [confirm, setConfirm] = useState<{ group: BotSummaryGroup; action: 'stop' | 'delete' }>()
  const [search, setSearch] = useState('')
  const [nodeId, setNodeId] = useState<number | null>(null)
  const [status, setStatus] = useState<string>('')
  const [groupBy, setGroupBy] = useState<GroupByDim>('instance')
  const [detailBotId, setDetailBotId] = useState<number | null>(null)
  // 工作台卡 ⇄ 列表视图（§4.5）；运行实体默认卡片。
  const [view, setView] = useState<ViewMode>('card')
  // 节点筛选数据源（原在 Toolbar 内取数，视图入包后上提到容器）。
  const { data: nodes } = useNodes()
  // 分组总览的批量与门禁（原在 GroupOverview 内，视图入包后上提到容器）。
  const batch = useBotBatch()

  const debouncedSearch = useDebounced(search, 300)
  const filter: OverviewFilter = useMemo(
    () => ({
      kind,
      q: debouncedSearch.trim() || undefined,
      nodeId: nodeId ?? undefined,
      status: status || undefined,
    }),
    [kind, debouncedSearch, nodeId, status],
  )
  const baseParams = useMemo(() => toListParams(filter), [filter])

  // 状态按钮保留其余状态的总数，切换筛选时仍能比较。
  const globalSummary = useBotSummary({ ...baseParams, status: undefined })
  // 分布计数 + 实例/节点维度总览（实例/节点两路恒定要用：舰队分布条与两种分组维度）
  const instanceSummary = useBotSummary({ ...baseParams, groupBy: 'instance' })
  const nodeSummary = useBotSummary({ ...baseParams, groupBy: 'node' })
  // status/behavior 两路只在切到该维度时才被读：原先无条件挂 5 路 summary、每路 5s 轮询，
  // 稳定 1 req/s，其中至少两路是纯浪费；按当前维度门控后默认只剩 3 路。
  const statusSummary = useBotSummary({ ...baseParams, groupBy: 'status' }, { enabled: groupBy === 'status' })
  const behaviorSummary = useBotSummary({ ...baseParams, groupBy: 'behavior' }, { enabled: groupBy === 'behavior' })

  const summaryByDim: Record<GroupByDim, typeof instanceSummary> = {
    instance: instanceSummary,
    node: nodeSummary,
    status: statusSummary,
    behavior: behaviorSummary,
  }
  const activeSummary = summaryByDim[groupBy]

  const counts = statusCounts(globalSummary.data)
  const dist = distribution(instanceSummary.data, nodeSummary.data)
  const groups = activeSummary.data?.groups ?? []
  // 全局各状态精确计数，供舰队健康条多段着色。
  const byStatus = globalSummary.data?.byStatus
  const fleetTotal = globalSummary.data?.total ?? 0

  /** 
   * 单组批量下发：目标 = 该组筛选，结果经 toast 回执（mutation 与提示都留在应用侧）。
   * 与原页一致：成功回执带成功/失败计数，失败只报动作失败。
   */
  const runGroupBatch = (group: BotSummaryGroup, action: BotBatchAction, behavior?: string, target?: string) =>
    batch.mutate(
      { action, filter: groupFilter(groupBy, group, filter), behavior, target },
      {
        onSuccess: res => {
          const receipt = batchReceipt(t, res, group.total)
          if (receipt.ok) toast.success(receipt.message)
          else toast.error(receipt.message)
        },
        onError: () => toast.error(t('bots.batchFailed')),
      },
    )

  /** 分组操作区（卡片与行共用）：在控制台打开（仅实例维度）+ 单组批量菜单。 */
  const renderGroupActions = (group: BotSummaryGroup) => (
    <>
      {canManage && kind !== 'temporary' && groupBy === 'instance' && Number(group.key) > 0 && (
        <QuickLoadButton group instanceId={Number(group.key)} onStarted={id => navigate('/bots/sessions/' + id + '?tab=overview')} />
      )}
      <BotGroupActions
        groupBy={groupBy}
        canManage={groupWrites}
        onOpenInConsole={() => navigate('/instances/' + group.key + (narrow ? '?tab=bot' : '?tab=terminal&side=bot'))}
        pending={batch.isPending}
        onRunBatch={(action, behavior, target) => {
          if (action === 'stop' || action === 'delete') setConfirm({ group, action })
          else runGroupBatch(group, action, behavior, target)
        }}
      />
    </>
  )

  return (
    <div>
      <div className="mb-4 space-y-3">
        <ActiveRuns />
        <SummaryCards
          status={status}
          onStatus={setStatus}
          counts={counts}
          dist={dist}
          loading={globalSummary.isLoading}
          fleetTotal={fleetTotal}
          byStatus={byStatus}
        />
      </div>
      <div className="mb-2 flex flex-wrap gap-1">
        {(['persistent', 'temporary', 'all'] as const).map(value => (
          <Button key={value} size="sm" variant={(kind || 'all') === value ? 'secondary' : 'ghost'}
            aria-pressed={(kind || 'all') === value} onClick={() => setKind(value === 'all' ? undefined : value)}>
            {t('botControl.' + value)}
          </Button>
        ))}
      </div>
      <BotToolbar
        search={search}
        onSearch={setSearch}
        nodeId={nodeId}
        onNode={setNodeId}
        status={status}
        onStatus={setStatus}
        groupBy={groupBy}
        onGroupBy={setGroupBy}
        view={view}
        onView={setView}
        nodes={nodes}
      />

      {activeSummary.isError && <Button variant="outline" onClick={() => void activeSummary.refetch()}>{t('botOps.fleetError')} · {t('common.refresh')}</Button>}
      {confirm && <DangerConfirm open title={t(confirm.action === 'stop' ? 'bots.batchStopConfirm' : 'bots.batchDeleteConfirm', { count: confirm.group.total })}
        description={confirm.group.label || confirm.group.key} confirmLabel={t(confirm.action === 'stop' ? 'bots.stop' : 'bots.delete')}
        scope="group" pending={batch.isPending} onCancel={() => setConfirm(undefined)}
        onConfirm={() => { runGroupBatch(confirm.group, confirm.action); setConfirm(undefined) }} />}
      <BotGroupOverview
        key={JSON.stringify([groupBy, baseParams])}
        groupBy={groupBy}
        groups={groups}
        loading={activeSummary.isLoading}
        view={view}
        renderBatchBar={({ selectedGroups, onClear }) => (
          groupWrites && <BotBatchBar
            groupBy={groupBy}
            groups={selectedGroups}
            baseFilter={filter}
            onClear={onClear}
            onBatch={(body) => batch.mutateAsync(body)}
            batchPending={batch.isPending}
            onNotify={(level, message) => (level === 'success' ? toast.success(message) : toast.error(message))}
          />
        )}
        renderCard={({ group, checked, onCheck, expanded, onToggleExpand }) => (
          <BotWorktableCard
            selectable={groupWrites}
            groupBy={groupBy}
            group={group}
            checked={checked}
            onCheck={onCheck}
            expanded={expanded}
            onToggleExpand={onToggleExpand}
            actions={renderGroupActions(group)}
          >
            <BotGroupPeekContainer params={groupFilter(groupBy, group, filter)} onOpenBot={setDetailBotId} />
          </BotWorktableCard>
        )}
        renderRow={({ group, checked, onCheck, expanded, onToggleExpand }) => (
          <BotGroupRow
            selectable={groupWrites}
            group={group}
            checked={checked}
            onCheck={onCheck}
            expanded={expanded}
            onToggleExpand={onToggleExpand}
            actions={renderGroupActions(group)}
            // 窥视经函数传入：折叠行不建窥视元素，保持原页「仅展开才取数」的行为。
            renderPeek={() => (
              <BotGroupPeekContainer params={groupFilter(groupBy, group, filter)} onOpenBot={setDetailBotId} />
            )}
          />
        )}
      />

      {detailBotId && <BotConsole key={detailBotId} id={detailBotId} onClose={() => setDetailBotId(null)} />}
    </div>
  )
}

/** 新建 Bot 弹窗的取数接线层：视图已入包，此处注入实例选择与创建 mutation。 */
function CreateBotDialogContainer({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const { t } = useTranslation()
  const create = useCreateBot()
  const [instanceId, setInstanceId] = useState<number | null>(null)
  const { data, isError } = useInstance(open && instanceId ? instanceId : 0)
  const target = !isError && data?.id === instanceId ? data : undefined
  const { data: nodes } = useNodes()
  const entry = useBotEntry(instanceId, open)
  const suggested = suggestBotServer(nodes?.find(node => node.id === target?.nodeId), target?.serverPort)

  return (
    <CreateBotDialogView
      entry={entry}
      open={open}
      onOpenChange={onOpenChange}
      targetStatus={target?.status}
      suggestedServer={instanceId ? suggested.server : ''}
      suggestedPort={suggested.port}
      creating={create.isPending}
      instanceId={instanceId}
      instanceSelected={instanceId !== null}
      onInstancePick={setInstanceId}
      renderInstancePicker={(args) => (
        <InstancePicker {...args} enabled={open} placeholder={t('bots.selectInstance')} />
      )}
      onCreate={async (payload) => {
        try {
          const bot = await create.mutateAsync({
            instanceId: instanceId ?? 0,
            name: payload.name,
            target: payload.target,
            config: {
              server: payload.server, port: payload.port, auth: payload.auth,
              version: payload.version, proxyId: payload.proxyId, proxyAlias: payload.proxyAlias,
            },
            behavior: payload.behavior,
          })
          // 创建记录成功 ≠ Bot 起来了：后端可能返回 201 但 status=error（Worker 离线、
          // bot-worker 依赖未装等）。这种情况下必须把原因留在弹窗里，否则用户只看到窗被关掉，
          // 再去列表里也找不到「刚才那条为什么没起来」。
          // 实例控制台的同名接线层已做此判断，总览页这条独立接线此前漏了。
          if (bot?.status === 'error') {
            return { ok: false, error: bot.lastError || t('bots.delegateFailed') }
          }
          return { ok: true }
        } catch (err) {
          const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
          return { ok: false, error: msg || t('bots.createFailed') }
        }
      }}
    />
  )
}
