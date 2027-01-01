import { batchReceipt, behaviors, managed, acceptsTarget, requestError } from '@/lib/bots/bot-control'
import { BehaviorConfigDialog } from '@/components/views/bots/BotListParts'
import { Link } from 'react-router'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Bot, ChevronRight } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { BOT_STATUSES } from '@/lib/bots/bots-overview'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Input } from '@jianmanager/ui/components/input'
import { Panel } from '@jianmanager/ui/components/panel'
import { PaginationBar } from '@jianmanager/ui/components/pagination'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@jianmanager/ui/components/select'
import { cn } from '@jianmanager/ui'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import BotStatusDot from '@/components/views/instances/BotStatusDot'
import type { BotBatchAction, BotBatchFilter, BotBatchRequest, BotBatchResult, BotInfo, BotSummary } from '@/lib/bots/bot'
import { groupBots, parseBotConfig, summaryCounts } from '@/lib/bots/bot-list'
import type { BotGroupBy, BotStatusKind } from '@/lib/bots/bot-list'

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type BotNotice = (kind: 'success' | 'error', message: string) => void

const BEHAVIOR_VALUES = behaviors

/** 
 * 控制台工作区的 Bot 段：聚合优先（概览卡片 + 筛选/分组 + 分页 + 批量），
 * 永不一次性铺开全部 Bot。概览计数来自 `GET /bots/summary`（全量聚合），
 * 列表分页拉 `GET /bots`，分组仅作用于当前页数据。
 *
 * 概览、当前实例的压测会话和操作入口随容器宽度换行。
 *
 * 受控视图：筛选、分页与三份数据都提到外壳——取数依赖它们，视图拿不到；
 * 创建对话框也由外壳注入（它自带接线层）。分组、勾选、二次确认留在视图内。
 */
export interface BotSegmentProps {
  quickLoad?: ReactNode
  activeRuns?: ReactNode
  /** 当前工作区打开的实例 id。 */
  instanceId: number
  /** 关键字搜索词。 */
  q: string
  onQChange: (q: string) => void
  /** 状态筛选（空串=不限）。 */
  statusFilter: string
  onStatusFilterChange: (s: string) => void
  /** 行为筛选（空串=不限）。 */
  behaviorFilter: string
  onBehaviorFilterChange: (b: string) => void
  /** 当前页（从 1 起）。 */
  page: number
  onPageChange: (page: number) => void
  /** 聚合计数（全量，不受分页影响）。 */
  summary?: BotSummary
  /** 当前页 Bot 列表。 */
  bots: BotInfo[]
  /** 筛选后的总数（分页用）。 */
  total: number
  /** 列表加载中。 */
  loading?: boolean
  /** 创建 Bot 对话框插槽（外壳用已迁包的接线层渲染）。 */
  createDialog: (args: { open: boolean; onOpenChange: (open: boolean) => void }) => ReactNode
  /** 批量操作。 */
  onBatch: (payload: BotBatchRequest) => Promise<BotBatchResult>
  canManage: boolean
  kind?: BotInfo['kind']
  onKind: (value: BotInfo['kind']) => void
  onOpenBot: (id: number) => void
  selectionDialog: (bots: BotInfo[], onClose: () => void) => ReactNode
  /** 提示通道。 */
  notify: BotNotice
}

const PAGE_SIZE = 50

export default function BotSegment({
  instanceId,
  q,
  onQChange,
  statusFilter,
  onStatusFilterChange,
  behaviorFilter,
  onBehaviorFilterChange,
  page,
  onPageChange,
  summary,
  bots,
  total,
  loading = false,
  createDialog,
  quickLoad,
  activeRuns,
  onBatch,
  canManage, kind, onKind, onOpenBot, selectionDialog,
  notify,
}: BotSegmentProps) {
  const { t } = useTranslation()

  const [groupBy, setGroupBy] = useState<BotGroupBy>('behavior')
  // 行内选择 + 新建对话框
  const scope = JSON.stringify([instanceId, q, statusFilter, behaviorFilter, page, kind])
  const [selectionScope, setSelectionScope] = useState(scope)
  const [selected, setSelected] = useState<Set<number>>(new Set())
  const [showBatch, setShowBatch] = useState(false)
  if (selectionScope !== scope) {
    setShowBatch(false)
    setSelectionScope(scope)
    setSelected(new Set())
  }
  const [showCreate, setShowCreate] = useState(false)
  const selectedBots = bots.filter(b => !managed(b) && selected.has(b.id))
  const eligible = bots.filter(b => !managed(b))
  const allSelected = eligible.length > 0 && selectedBots.length === eligible.length

  // 列表筛选维度（与摘要/批量共用），空串表示不限
  const filter: BotBatchFilter = {
    instanceId,
    ...(statusFilter ? { status: statusFilter } : {}),
    ...(behaviorFilter ? { behavior: behaviorFilter } : {}),
    ...(q.trim() ? { q: q.trim() } : {}),
  }

  const counts = summaryCounts(summary)
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))
  const groups = useMemo(() => groupBots(bots, groupBy), [bots, groupBy])

  const toggleSelect = (id: number) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })

  return (
    <div className="min-w-0 flex-none p-2 sm:p-3">
      <Panel
        bodyClassName="flex min-h-0 flex-col gap-3 p-3"
        icon={<Bot className="size-3.5" />}
        title={t('bots.title')}
        actions={canManage && <div className="flex flex-wrap justify-end gap-1.5">
          <Button size="sm" variant="outline" onClick={() => setShowCreate(true)}>
            + {t('bots.createBot')}
          </Button>
          {quickLoad}
        </div>}
      >
        {activeRuns}
        <div className="flex flex-wrap items-center gap-1">
          {(['all', 'persistent', 'temporary'] as const).map(k => (
            <Button key={k} size="sm" variant={(kind ?? 'all') === k ? 'secondary' : 'ghost'}
              aria-pressed={(kind ?? 'all') === k} onClick={() => onKind(k === 'all' ? undefined : k)}>
              {t('botControl.' + k)}
            </Button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs tabular-nums" aria-label={t('bots.runtimeOverview')}>
          <span>{t('bots.summaryTotal')} <strong>{counts.total}</strong></span>
          <span>{t('bots.summaryOnline')} <strong className="text-status-success">{counts.online}</strong></span>
          <span>{t('bots.summaryConnecting')} <strong className="text-status-warning">{counts.connecting}</strong></span>
          <span>{t('bots.summaryError')} <strong className="text-status-danger">{counts.error}</strong></span>
        </div>
        {/* 工具栏：搜索 + 状态筛选 + 行为筛选 + 分组切换 */}
        <div className="grid grid-cols-2 items-center gap-2 @min-[620px]/bots:grid-cols-[minmax(0,1fr)_auto_auto_auto] @max-[620px]/bots:[&>*]:min-w-0 @max-[620px]/bots:[&>*]:w-full">
          <Input
            value={q}
            onChange={(e) => onQChange(e.target.value)}
            placeholder={t('bots.searchPlaceholder')}
            className="h-9 min-w-0"
          />
          <Select
            value={statusFilter || 'all'}
            onValueChange={(v: string) => onStatusFilterChange(v === 'all' ? '' : v)}
          >
            <SelectTrigger className="h-9 w-32">
              <SelectValue placeholder={t('bots.status')} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t('bots.allStatus')}</SelectItem>
              {BOT_STATUSES.map((s) => (
                <SelectItem key={s} value={s}>
                  {t(`bots.status_${s}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select
            value={behaviorFilter || 'all'}
            onValueChange={(v: string) => onBehaviorFilterChange(v === 'all' ? '' : v)}
          >
            <SelectTrigger className="h-9 w-32">
              <SelectValue placeholder={t('bots.behavior')} />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t('bots.allBehavior')}</SelectItem>
              {BEHAVIOR_VALUES.map((b) => (
                <SelectItem key={b} value={b}>
                  {t(`bots.${b}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={groupBy} onValueChange={(v: string) => setGroupBy(v as BotGroupBy)}>
            <SelectTrigger className="h-9 w-36">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="behavior">{t('bots.groupByBehavior')}</SelectItem>
              <SelectItem value="status">{t('bots.groupByStatus')}</SelectItem>
            </SelectContent>
          </Select>
        </div>

        {/* 批量条：作用于当前筛选集或选中集（flex-none：与工具栏同属常驻控制区，不随列表滚走） */}
        {canManage && kind !== 'temporary' && total > 0 && eligible.length > 0 && <div className="flex-none space-y-2">
          <div className="flex flex-wrap items-center gap-1.5">
            <Button size="sm" variant="outline" onClick={() => setSelected(new Set(allSelected ? [] : eligible.map(b => b.id)))}>
              {t(allSelected ? 'botControl.clear' : 'botControl.selectPage')}
            </Button>
            <Button disabled={!selectedBots.length} size="sm" onClick={() => setShowBatch(true)}>{t('botControl.batch')}</Button>
            {showBatch && selectedBots.length > 0 && selectionDialog(selectedBots, () => setShowBatch(false))}
          </div>
          {(selectedBots.length > 0 || eligible.length === bots.length) && <BotBatchBar
            filter={filter}
            selectedIds={selectedBots.map(b => b.id)}
            filteredTotal={total}
            onDone={() => setSelected(new Set())}
            onBatch={onBatch}
            notify={notify}
          />}
        </div>}

        {/* 分组 + 分页列表：本卡唯一的滚动容器 */}
        {loading ? (
          <p className="text-sm text-muted-foreground">{t('common.loading')}</p>
        ) : total === 0 ? (
          <EmptyState className="py-5" icon={<Bot />} title={t('bots.empty')} />
        ) : (
          <div className="min-h-0 space-y-2 overflow-auto">
            {groups.map((group) => (
              <BotGroupBlock
                key={group.key}
                groupBy={groupBy}
                groupKey={group.key}
                bots={group.bots}
                selected={selected}
                onToggleSelect={toggleSelect}
                onBatch={onBatch}
                canManage={canManage}
                onOpenBot={onOpenBot}
                notify={notify}
              />
            ))}
            {/* 单页时只报总数：一对必然禁用的翻页按钮不传达任何信息（与替换前一致）。 */}
            {totalPages <= 1 ? (
              <p className="px-1 pt-1 text-xs text-muted-foreground">
                {t('bots.totalCount', { count: total })}
              </p>
            ) : (
              <PaginationBar
                page={page}
                totalPages={totalPages}
                total={total}
                onChange={onPageChange}
                totalLabel={t('bots.totalCount', { count: total })}
                pageLabel={t('bots.pageOf', { page, totalPages })}
                prevLabel={t('bots.prevPage')}
                nextLabel={t('bots.nextPage')}
                className="px-1 pt-1"
              />
            )}
          </div>
        )}
      </Panel>
      {canManage && showCreate && createDialog({ open: showCreate, onOpenChange: setShowCreate })}
    </div>
  )
}

function BotGroupBlock({
  groupBy,
  groupKey,
  bots,
  selected,
  onToggleSelect,
  onBatch,
  canManage, onOpenBot,
  notify,
}: {
  groupBy: BotGroupBy
  groupKey: string
  bots: BotInfo[]
  selected: Set<number>
  onToggleSelect: (id: number) => void
  onBatch: BotSegmentProps['onBatch']
  canManage: boolean
  onOpenBot: BotSegmentProps['onOpenBot']
  notify: BotNotice
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(true)
  const [pending, setPending] = useState(false)

  const label =
    groupBy === 'status'
      ? t(`bots.statusKind.${groupKey as BotStatusKind}`)
      : t(`bots.${groupKey}`, { defaultValue: groupKey })

  const [config, setConfig] = useState('')
  const ids = bots.filter(b => !managed(b)).map(b => b.id)
  const runGroupBehavior = async (behavior: string, target = '') => {
    if (!ids.length) return
    setPending(true)
    try {
      const r = await onBatch({ action: 'set-behavior', ids, behavior, target })
      const result = batchReceipt(t, r, ids.length)
      notify(result.ok ? 'success' : 'error', result.message)
    } catch {
      notify('error', t('bots.batchFailed'))
    } finally {
      setPending(false)
    }
  }

  return (
    <div className="rounded-lg border">
      <div className="flex flex-wrap items-center gap-1 px-2 py-2">
        {/* 分组标题本身是展开/收起开关：外观是标题文字，故 invisible + auto */}
        <Button
          type="button"
          variant="invisible"
          size="auto"
          onClick={() => setOpen((v) => !v)}
          // 标题基色已继承卡片前景色（WorkspaceCard 的 text-card-foreground 与 foreground 同值），
          // hover:text-foreground 不会产生可见变化，故按同卡族可点文本的既有写法取 primary。
          className="flex items-center gap-1.5 text-sm font-medium hover:text-primary"
        >
          <ChevronRight className={cn('size-4 transition-transform', open && 'rotate-90')} />
          <span>{label}</span>
          <span className="text-xs text-muted-foreground">({bots.length})</span>
        </Button>
        {canManage && ids.length > 0 && <div className="ml-auto">
          <BehaviorConfigDialog open={!!config} behavior={config} target="" onClose={() => setConfig('')}
            onApply={value => { void runGroupBehavior(config, value); setConfig('') }} />
          <Select value="" onValueChange={v => acceptsTarget(v) ? setConfig(v) : void runGroupBehavior(v)} disabled={pending}>
            <SelectTrigger className="h-8 w-28 text-xs">
              <SelectValue placeholder={t('bots.setGroupBehavior')} />
            </SelectTrigger>
            <SelectContent>
              {BEHAVIOR_VALUES.map((b) => (
                <SelectItem key={b} value={b}>
                  {t(`bots.${b}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>}
      </div>
      {open && (
        <ul className="divide-y border-t">
          {bots.map((bot) => (
            <BotRow
              key={bot.id}
              bot={bot}
              checked={selected.has(bot.id)}
              onToggleSelect={() => onToggleSelect(bot.id)}
              onBatch={onBatch}
              canManage={canManage}
              onOpenBot={onOpenBot}
              notify={notify}
            />
          ))}
        </ul>
      )}
    </div>
  )
}

/** 独立 Bot 允许勾选与直接启停。压测成员只提供详情和会话入口。 */
function BotRow({
  bot,
  checked,
  onToggleSelect,
  onBatch,
  canManage, onOpenBot,
  notify,
}: {
  bot: BotInfo
  checked: boolean
  onToggleSelect: () => void
  onBatch: BotSegmentProps['onBatch']
  canManage: boolean
  onOpenBot: BotSegmentProps['onOpenBot']
  notify: BotNotice
}) {
  const { t } = useTranslation()
  const [pending, setPending] = useState(false)
  const config = parseBotConfig(bot.config)
  const fleet = managed(bot)
  const running = bot.status === 'connected' || bot.status === 'connecting'
  const run = async () => {
    if (fleet || !canManage || pending) return
    setPending(true)
    try {
      const result = batchReceipt(t, await onBatch({ action: running ? 'stop' : 'start', ids: [bot.id] }), 1)
      if (result.ok) notify('success', t(running ? 'botControl.stopAccepted' : 'bots.reconnectDone'))
      else notify('error', result.message)
    } catch (e) {
      notify('error', requestError(e, t('bots.batchFailed')))
    } finally {
      setPending(false)
    }
  }

  return <li className="flex min-w-0 flex-wrap items-center gap-2 p-2 text-sm" data-bot-kind={fleet ? 'temporary' : 'persistent'}>
    {!fleet && canManage && <Checkbox checked={checked} onCheckedChange={onToggleSelect} aria-label={bot.name} />}
    <div className="min-w-32 flex-1">
      <div className="flex flex-wrap items-center gap-2">
        <BotStatusDot status={bot.status} />
        <Button size="auto" variant="invisible" onClick={() => onOpenBot(bot.id)} className="truncate font-semibold hover:underline">{bot.name}</Button>
        <span className="text-xs">{t('bots.status_' + bot.status, bot.status)}</span>
        <span className="rounded bg-muted px-1.5 py-0.5 text-xs">{t('bots.' + bot.behavior, bot.behavior)}</span>
      </div>
      <div className="mt-1 flex flex-wrap gap-x-2 text-xs text-muted-foreground">
        <span>{config.server}:{config.port}</span>
        {bot.location && <span>{bot.location}</span>}
        {bot.target && <span className="break-all">{bot.target}</span>}
      </div>
      {bot.lastError && <p className="break-words text-xs text-destructive">{bot.lastError}</p>}
    </div>
    <div className="ml-auto flex flex-wrap items-center gap-1.5">
      {fleet && (bot.stressSessionId
        ? <Link className="text-xs text-primary underline" to={'/bots/sessions/' + bot.stressSessionId + '?tab=bots'}>{t('botControl.fleet')} #{bot.stressSessionId}</Link>
        : <span className="text-xs text-muted-foreground">{t('botControl.fleet')}</span>)}
      <Button size="sm" variant="outline" onClick={() => onOpenBot(bot.id)}>{t(fleet || !canManage ? 'bots.detail' : 'botControl.console')}</Button>
      {!fleet && canManage && <Button variant="ghost" size="sm" onClick={run} disabled={pending}>{t(running ? 'bots.stop' : 'bots.reconnect')}</Button>}
    </div>
  </li>
}

/** 
 * 批量条：对「当前筛选集」（按 filter，覆盖所有分页）或「选中集」（按 ids）执行批量操作。
 * 有勾选时优先作用于选中集，否则作用于当前筛选集，并提示影响范围。
 */
function BotBatchBar({
  filter,
  selectedIds,
  filteredTotal,
  onDone,
  onBatch,
  notify,
}: {
  filter: BotBatchFilter
  selectedIds: number[]
  filteredTotal: number
  onDone: () => void
  onBatch: BotSegmentProps['onBatch']
  notify: BotNotice
}) {
  const { t } = useTranslation()
  const [behavior, setBehavior] = useState('')
  const [confirm, setConfirm] = useState<BotBatchAction | null>(null)
  const [config, setConfig] = useState(false)
  const [pending, setPending] = useState(false)

  const useSelection = selectedIds.length > 0
  const scopeCount = useSelection ? selectedIds.length : filteredTotal

  const run = async (action: BotBatchAction, target = '') => {
    const payload: BotBatchRequest = useSelection
      ? { action, ids: selectedIds, ...(action === 'set-behavior' ? { behavior, target } : {}) }
      : { action, filter, ...(action === 'set-behavior' ? { behavior, target } : {}) }
    setPending(true)
    try {
      const r = await onBatch(payload)
      const receipt = batchReceipt(t, r, useSelection ? selectedIds.length : undefined)
      notify(receipt.ok ? 'success' : 'error', receipt.message)
      if (receipt.ok) onDone()
    } catch {
      notify('error', t('bots.batchFailed'))
    } finally {
      setPending(false)
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-1.5 rounded-lg border bg-muted/40 px-2 py-1.5">
      <span className="text-xs text-muted-foreground">
        {useSelection
          ? t('bots.batchScopeSelected', { count: scopeCount })
          : t('bots.batchScopeFiltered', { count: scopeCount })}
      </span>
      <div className="ml-auto grid w-full min-w-0 grid-cols-2 items-center gap-1.5 @min-[420px]/bots:flex @min-[420px]/bots:w-auto @min-[420px]/bots:flex-wrap">
        <Select value={behavior} onValueChange={setBehavior}>
          <SelectTrigger className="h-8 w-full min-w-0 text-xs @min-[420px]/bots:w-28">
            <SelectValue placeholder={t('bots.behavior')} />
          </SelectTrigger>
          <SelectContent>
            {BEHAVIOR_VALUES.map((b) => (
              <SelectItem key={b} value={b}>
                {t(`bots.${b}`)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button
          size="sm"
          variant="outline"
          disabled={!behavior || scopeCount === 0 || pending}
          onClick={() => acceptsTarget(behavior) ? setConfig(true) : void run('set-behavior')}
        >
          {t('bots.batchSetBehavior')}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={scopeCount === 0 || pending}
          onClick={() => setConfirm('stop')}
        >
          {t('bots.batchStop')}
        </Button>
        <Button
          size="sm"
          variant="outline"
          className="text-destructive"
          disabled={scopeCount === 0 || pending}
          onClick={() => setConfirm('delete')}
        >
          {t('bots.batchDelete')}
        </Button>
      </div>

      <BehaviorConfigDialog open={config} behavior={behavior} target="" onClose={() => setConfig(false)}
        onApply={target => { setConfig(false); void run('set-behavior', target) }} />
      <DangerConfirm
        open={confirm !== null}
        title={
          confirm === 'delete'
            ? t('bots.batchDeleteConfirm', { count: scopeCount })
            : t('bots.batchStopConfirm', { count: scopeCount })
        }
        description={confirm === 'delete' ? t('common.irreversible') : ''}
        confirmLabel={confirm === 'delete' ? t('common.delete') : t('bots.stop')}
        scope="group"
        onConfirm={() => {
          if (confirm) void run(confirm)
          setConfirm(null)
        }}
        onCancel={() => setConfirm(null)}
      />
    </div>
  )
}
