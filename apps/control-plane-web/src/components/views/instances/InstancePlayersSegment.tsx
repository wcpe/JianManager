import { useId, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ListChecks, Search, ShieldBan, Users } from 'lucide-react'

import { Alert, AlertDescription } from '@jianmanager/ui/components/alert'
import { Button } from '@jianmanager/ui/components/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { Panel } from '@jianmanager/ui/components/panel'
import { Skeleton } from '@jianmanager/ui/components/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@jianmanager/ui/components/table'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { unbanFailure } from '@/lib/players/player'
import type { BanRecord, OnlinePlayer, OnlinePlayersResult, PlayerActionResult, WhitelistResult } from '@/lib/players/player'

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type PlayersNotice = (kind: 'success' | 'error', message: string) => void

type PlayerActionKind = 'kick' | 'ban'

/** 
 * 实例控制台「玩家」分区：本实例作用域的玩家治理。
 * - 在线玩家：`GET /players` 为全后端聚合，前端按 instanceId 过滤（spec §6 拍板，不改后端）；
 * - 踢出/封禁：原因确认弹窗后 mutation 携带 `scope.instanceId` 限定单实例；
 * - 封禁列表：全量展示 + scope 徽章（network/global 封禁同样作用于本实例，不做假实例过滤）；
 * - 白名单：实例原生作用域的查改。
 * 独立页的子服筛选/批量勾选不进本分区（作用域恒为本实例）。
 *
 * 布局为分栏：左 38% 放两块窄内容（在线玩家 + 白名单），右 62% 放宽表（封禁记录）。
 * 分栏动因是量测出来的——三块原先纵向堆叠，宽度各行其是（1700 / 1700 / 460px），
 * 在线列表的名字与操作按钮被顶到 1920 视口的两端、视线要横跨 1650px；同时内容底边止于
 * y=880，底部白白空掉 150px。按「内容天然宽度需求」分栏后，窄内容不再被拉宽，
 * 宽表拿到它需要的横向空间，垂直方向也由封禁记录吃满。
 *
 * 三块卡一律「内容驱动高度 + 栏高封顶」：数据多时撑到上限后卡内滚动，少时贴合内容，
 * 空白一致落在栏位空隙而非卡片内部（spec §3.2）。封禁记录不写死 `flex-1`——
 * 否则 2 条记录也会撑满 800+px，正是本批要消灭的「矮内容被拉平成死区」。
 *
 * 受控视图：不取数、不发请求、不弹 toast——三份数据与五个动作
 * 都由外壳注入。分栏布局、原因确认弹窗、列宽约束、降级提示留在视图内。
 */
export interface InstancePlayersSegmentProps {
  /** 实例 DB ID：在线列表按其过滤、踢/封 scope 限定、白名单原生按实例。 */
  instanceId: number
  /** 在线玩家聚合结果。 */
  online?: OnlinePlayersResult
  /** 在线列表加载中。 */
  onlineLoading?: boolean
  /** 在线聚合查询失败。 */
  onlineError?: boolean
  /** 重试在线聚合查询。 */
  onRetryOnline: () => void
  /** 封禁记录（全量，不按实例过滤）。 */
  bans: BanRecord[]
  /** 封禁列表加载中。 */
  bansLoading?: boolean
  /** 白名单查询结果。 */
  whitelist?: WhitelistResult
  /** 白名单加载中。 */
  whitelistLoading?: boolean
  /** 白名单查询失败（显示错误 + 重试）。 */
  whitelistError?: boolean
  /** 重试白名单查询。 */
  onRetryWhitelist: () => void
  /** 踢出玩家（scope 由外壳限定本实例）。 */
  onKick: (payload: { name: string; reason?: string }) => Promise<PlayerActionResult>
  /** 封禁玩家。 */
  onBan: (payload: { name: string; reason?: string }) => Promise<PlayerActionResult>
  /** 解封玩家。 */
  onUnban: (record: BanRecord) => Promise<PlayerActionResult>
  manageBansLink: ReactNode
  /** 白名单增删。 */
  onWhitelistAction: (payload: { action: 'add' | 'remove'; player: string }) => Promise<void>
  /** 提示通道。 */
  notify: PlayersNotice
}

// 管理口与读取名单是两种能力。只翻译已知回执，不把探针异常、参数或命令原文放进提示。
function playerActionHint(result: PlayerActionResult, t: ReturnType<typeof useTranslation>['t']) {
  if (result.results?.some(item => item.outcomeUnknown)) return t('players.receiptUnknown')
  if (!result.total) return t('players.operationNoTarget')
  const failure = result.results?.find(item => !item.ok)?.error?.trim()
  if (failure === '本平台未实现治理执行' || failure?.startsWith('UNSUPPORTED')) {
    return t('players.operationUnavailable')
  }
  return undefined
}

export default function InstancePlayersSegment(props: InstancePlayersSegmentProps) {
  // 聚合接口包含多个子服，摘要与明细共用同一份本实例数据。封禁保留全局视图。
  const { online, instanceId } = props
  const sectionId = useId()
  const scopedOnline = useMemo(() => online && ({
    players: online.players.filter((player) => player.instanceId === instanceId),
    backends: online.backends.filter((backend) => backend.instanceId === instanceId),
  }), [online, instanceId])
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <GovernanceSummary {...props} online={scopedOnline} sectionId={sectionId} />
      <div className="flex min-h-0 flex-1 flex-col gap-2 xl:flex-row">
        {/* 左栏 38%：两卡均内容驱动高度。xl 以下退成整页纵向堆叠，权重只在 xl 生效——
            窄屏若仍按权重分高度，两栏会互相挤压，页面该滚的时候滚不动。 */}
        <div className="flex min-w-0 flex-none flex-col gap-2 xl:min-h-0 xl:flex-1">
          <OnlinePlayersPanel {...props} online={scopedOnline} sectionId={sectionId + '-online'} />
          <WhitelistPanel {...props} sectionId={sectionId + '-whitelist'} />
        </div>

        {/* 右栏 62%：封禁记录是 7 列宽表，横向要空间、纵向要行数。 */}
        <div id={sectionId + '-bans'} tabIndex={-1} className="@container/bans flex min-w-0 flex-none scroll-mt-2 flex-col xl:min-h-0 xl:flex-[1.6]">
          <BansPanel {...props} />
        </div>
      </div>
    </div>
  )
}

function summaryLabel(t: ReturnType<typeof useTranslation>['t'], key: string, fallback: string): string {
  return t(key, { defaultValue: fallback })
}

function whitelistUnsupported(whitelist: InstancePlayersSegmentProps['whitelist']): boolean {
  return whitelist?.available === false && /unsupported|folia|不支持/i.test(whitelist.error ?? '')
}

/** 顶部治理摘要：把三类数据的当前规模与可用性放在同一视觉入口。 */
function GovernanceSummary({
  sectionId,
  online,
  onlineLoading = false,
  onlineError = false,
  bans,
  bansLoading = false,
  whitelist,
  whitelistLoading = false,
}: InstancePlayersSegmentProps & { sectionId: string }) {
  const { t } = useTranslation()
  const backend = online?.backends[0]
  const onlineCount = onlineError || !online || backend?.available === false
    ? '—'
    : backend?.onlineCount ?? (backend?.rosterIncomplete || (!backend && online.players.length === 0) ? '—' : online.players.length)
  const whitelistCount = whitelist?.available ? whitelist.players.length + (whitelist.unresolvedCount ?? 0) : '—'
  const activeBanCount = bans.filter((ban) => ban.active).length
  const isDegraded = onlineError || backend?.available === false || backend?.rosterIncomplete
    || (whitelist?.available === false && !whitelistUnsupported(whitelist))
  const dataStatus = onlineLoading || bansLoading || whitelistLoading
    ? summaryLabel(t, 'players.governanceLoading', '加载中')
    : isDegraded
      ? summaryLabel(t, 'players.governanceDegraded', '部分降级')
      : online && (backend || online.players.length > 0) && whitelist
        ? summaryLabel(t, 'players.governanceHealthy', '数据正常')
        : summaryLabel(t, 'players.governancePending', '等待数据')

  const cards = [
    { section: 'online', label: summaryLabel(t, 'players.governanceOnline', '在线'), value: onlineLoading ? '—' : onlineCount, tone: 'text-status-success' },
    { section: 'whitelist', label: summaryLabel(t, 'players.governanceWhitelist', '白名单'), value: whitelistLoading ? '—' : whitelistCount, tone: 'text-primary' },
    { section: 'bans', label: summaryLabel(t, 'players.governanceActiveBans', '有效封禁'), value: bansLoading ? '—' : activeBanCount, tone: 'text-status-danger' },
    { label: summaryLabel(t, 'players.governanceDataStatus', '数据状态'), value: dataStatus, tone: isDegraded ? 'text-status-warning' : 'text-status-success' },
  ]

  return (
    <section aria-label={summaryLabel(t, 'players.governanceSummary', '玩家治理摘要')} className="grid shrink-0 grid-cols-2 gap-1.5 sm:grid-cols-4">
      {cards.map((card) => {
        const body = <>
          <span className="text-xs text-muted-foreground">{card.label}</span>
          <span className={`min-w-0 truncate font-semibold tabular-nums sm:text-lg ${card.tone}`}>{card.value}</span>
        </>
        const style = 'flex min-w-0 items-center justify-between gap-1 rounded-md border bg-card px-2.5 py-2 sm:px-3'
        if (!card.section) return <div key={card.label} className={style}>{body}</div>
        const id = sectionId + '-' + card.section
        return (
          <button type="button" key={card.label} aria-controls={id} aria-label={card.label + ' ' + card.value} className={style + ' hover:border-primary/60 hover:bg-accent'}
            onClick={() => {
              const target = document.getElementById(id)
              target?.focus({ preventScroll: true })
              target?.scrollIntoView?.({ block: 'start' })
            }}>{body}</button>
        )
      })}
    </section>
  )
}


/** 表格行加载骨架（共享 Skeleton 原语拼装）。 */
function RowsSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <div className="space-y-2">
      {Array.from({ length: rows }, (_, i) => (
        <Skeleton key={i} className="h-8 w-full" />
      ))}
    </div>
  )
}

/** 
 * 行卡片列表容器。
 *
 * 700px 上限是验收项（「最长行宽 ≤ 700px」）而非审美偏好：左栏按比例分宽，
 * 在 2560 及更宽的屏上 38% 会重新超过 700px，视线距离又会涨回去，故显式兜住。
 */
function PlayerRowList({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ul aria-label={label} className="max-w-[700px] overflow-hidden rounded-lg border">
      {children}
    </ul>
  )
}

/** 
 * 玩家行卡片：头像块 + 名字 + 操作按钮收在同一行内。
 *
 * 取代原先的 2 列表格——表格把名字压到最左、操作按钮压到最右，中间的空列越宽视线越长。
 * 行卡片让「谁」和「怎么处理」贴在一处，配合 `PlayerRowList` 的宽度上限收口。
 */
function PlayerRow({ name, actions }: { name: string; actions: ReactNode }) {
  return (
    <li className="flex min-w-0 flex-wrap items-center gap-2.5 border-b px-2.5 py-1.5 last:border-b-0 hover:bg-muted/60 sm:flex-nowrap">
      {/* 头像统一取主色而不按名字哈希配色：status-* 那套色带语义（红=危险），
          拿来给玩家头像上色会读成「这人有问题」。 */}
      <span
        aria-hidden
        className="grid size-7 shrink-0 place-items-center rounded-md bg-accent text-meta font-semibold text-primary"
      >
        {name.slice(0, 1).toUpperCase()}
      </span>
      <span className="min-w-0 flex-1 truncate text-body font-medium">{name}</span>
      <div className="flex max-w-full shrink-0 flex-wrap items-center justify-end gap-1.5">{actions}</div>
    </li>
  )
}

/** 在线玩家：按本实例过滤的列表 + 踢/封（原因确认，scope 限定本实例）。 */
function OnlinePlayersPanel({
  sectionId,
  instanceId,
  online,
  onlineLoading = false,
  onlineError = false,
  onRetryOnline,
  onKick,
  onBan,
  notify,
}: InstancePlayersSegmentProps & { sectionId: string }) {
  const { t } = useTranslation()
  const reasonId = useId()
  const [confirm, setConfirm] = useState<{ kind: PlayerActionKind; player: OnlinePlayer } | null>(null)
  const [reason, setReason] = useState('')
  const [pending, setPending] = useState(false)

  const players = online?.players ?? []
  const backend = online?.backends[0]
  const degraded = backend?.available === false
  const incomplete = backend?.rosterIncomplete || (online && !backend && players.length === 0)

  const closeConfirm = () => {
    setConfirm(null)
    setReason('')
  }

  const runAction = async () => {
    if (!confirm) return
    setPending(true)
    try {
      // scope.instanceId 限定单实例执行（越权由后端 CanAccessInstance 拒）。
      const run = confirm.kind === 'kick' ? onKick : onBan
      const res = await run({ name: confirm.player.name, reason: reason || undefined })
      const message = t('players.actionResult', { succeeded: res.succeeded, failed: res.failed })
      const hint = playerActionHint(res, t)
      const failed = !!hint || res.failed > 0 || res.succeeded !== res.total || res.results?.some(item => !item.ok)
      notify(failed ? 'error' : 'success', hint ? (res.total ? message + ' · ' + hint : hint) : message)
    } catch {
      notify('error', t('common.error'))
    } finally {
      setPending(false)
      closeConfirm()
    }
  }

  return (
    // flex-none：玩家数少时不被拉高，空白落到栏位空隙（spec §3.2 内容驱动卡）。
    <Panel id={sectionId} tabIndex={-1} className="flex-none scroll-mt-2" icon={<Users className="size-3.5" />} title={t('players.tab_online')}>
      {degraded && (
        <Alert variant="warning" className="mb-3 py-2">
          <AlertDescription className="text-xs">
            {t('players.degraded', { names: backend?.instanceName ?? `#${instanceId}` })}
          </AlertDescription>
        </Alert>
      )}
      {incomplete && !degraded && (
        <Alert variant="warning" className="mb-3 py-2">
          <AlertDescription className="text-xs">
            {t('players.rosterIncomplete', { server: backend?.instanceName ?? `#${instanceId}`, total: backend?.onlineCount ?? '—' })}
          </AlertDescription>
        </Alert>
      )}
      {onlineLoading ? (
        <RowsSkeleton />
      ) : onlineError ? (
        <div className="flex items-center gap-3 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-3 text-sm">
          <p role="alert" className="min-w-0 flex-1 text-destructive">{summaryLabel(t, 'players.onlineLoadFailed', '在线玩家加载失败')}</p>
          <Button type="button" variant="outline" size="sm" onClick={onRetryOnline}>{t('common.refresh')}</Button>
        </div>
      ) : players.length === 0 ? (
        <EmptyState className="gap-1 px-2 py-4 [&_svg]:size-5"
          icon={<Users />}
          title={degraded
            ? summaryLabel(t, 'players.onlineUnavailable', '探针不可达，无法确认在线状态')
            : incomplete ? t('players.rosterUnavailable') : t('players.noOnline')}
          description={degraded
            ? summaryLabel(t, 'players.onlineUnavailableHint', '请检查该实例的探针连接后重试')
            : undefined}
          action={degraded || incomplete ? (
            <Button type="button" variant="outline" size="sm" onClick={onRetryOnline}>
              {t('common.refresh')}
            </Button>
          ) : undefined}
        />
      ) : (
        <PlayerRowList label={t('players.tab_online')}>
          {players.map((p) => (
            <PlayerRow
              key={p.name}
              name={p.name}
              actions={
                <>
                  <Button size="xs" variant="destructive" disabled={pending} onClick={() => setConfirm({ kind: 'kick', player: p })}>
                    {t('players.kick')}
                  </Button>
                  <Button size="xs" variant="destructive" disabled={pending} onClick={() => setConfirm({ kind: 'ban', player: p })}>
                    {t('players.ban')}
                  </Button>
                </>
              }
            />
          ))}
        </PlayerRowList>
      )}

      {/* 踢/封确认：需可填原因，复用独立页 Dialog+原因模式（属危险确认例外，非内联表单）。 */}
      <Dialog open={confirm !== null} onOpenChange={(open) => { if (!open) closeConfirm() }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{confirm?.kind === 'ban' ? t('players.banTitle') : t('players.kickTitle')}</DialogTitle>
            <DialogDescription>
              {confirm ? t('players.confirmTarget', { player: confirm.player.name, server: confirm.player.instanceName }) : ''}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2">
            <Label htmlFor={reasonId}>{t('players.reason')}</Label>
            <Input
              id={reasonId}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t('players.reasonPlaceholder')}
              autoFocus
            />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={closeConfirm}>
              {t('common.cancel')}
            </Button>
            <Button variant="destructive" onClick={() => void runAction()} disabled={pending}>
              {confirm?.kind === 'ban' ? t('players.ban') : t('players.kick')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Panel>
  )
}

/** 
 * 封禁列表：全量展示 + scope 徽章 + 解封。
 * 不按实例过滤：network/global 作用域的封禁同样影响本实例，隐藏会误导（spec §6 拍板）。
 *
 * 列宽显式约束：`table-fixed` 把宽度从「内容说了算」改成「布局说了算」——
 * 一条长封禁原因原先能把整表推宽、把时间/操作列挤出视野。现在只有原因列吃剩余宽度并省略号截断，
 * 全文走 title 悬停；其余六列按内容量给定宽，时间列右对齐等宽字体便于纵向比对。
 */
function BansPanel({ instanceId, manageBansLink, bans, bansLoading = false, onUnban, notify }: InstancePlayersSegmentProps) {
  const { t } = useTranslation()
  const [pendingUnban, setPendingUnban] = useState<BanRecord | null>(null)
  const [unbanning, setUnbanning] = useState(false)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<'all' | 'active' | 'lifted'>('all')

  const doUnban = async () => {
    if (!pendingUnban) return
    const target = pendingUnban
    setUnbanning(true)
    try {
      const result = await onUnban(target)
      const failure = unbanFailure(result, t)
      if (failure) {
        // 解封已有范围不完整、待核对和未知目标等专门提示，不让通用操作提示覆盖它们。
        const confirmed = result.total === 1 && !result.scopeIncomplete && !result.recheckRequired
          && !result.unknownTargets && !result.results?.some(item => item.outcomeUnknown)
        notify('error', confirmed ? playerActionHint(result, t) ?? failure : failure)
        return
      }
      notify('success', t(result.alreadyUnbanned ? 'players.alreadyUnbanned' : 'players.unbanned', { player: target.playerName }))
      setPendingUnban(null)
    } catch {
      notify('error', t('common.error'))
    } finally {
      setUnbanning(false)
    }
  }

  const scopeBadge = (b: BanRecord) => (
    <span className="inline-flex w-fit items-center rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">
      {t(`players.scope_${b.scope}`, { defaultValue: b.scope })}
    </span>
  )

  const filteredBans = useMemo(() => {
    const needle = query.trim().toLocaleLowerCase()
    return bans.filter((ban) => {
      if (filter === 'active' && !ban.active) return false
      if (filter === 'lifted' && ban.active) return false
      if (!needle) return true
      return [ban.playerName, ban.reason, ban.operator?.username].some((value) => (value ?? '').toLocaleLowerCase().includes(needle))
    })
  }, [bans, filter, query])

  const filterLabel = (value: 'all' | 'active' | 'lifted') => value === 'all'
    ? summaryLabel(t, 'players.banFilterAll', '全部')
    : value === 'active'
      ? t('players.banActive')
      : t('players.banLifted')

  return (
    // 内容驱动 + 栏高封顶：记录多时撑到栏高上限后卡内滚动，
    // 少时贴合内容——若写死 flex-1，2 条封禁也会撑满 800+px，正是本批要消灭的
    // 「矮内容被拉平成死区」。空白落到栏位空隙，与左栏两卡策略一致。
    <Panel
      className="max-h-full min-h-0 flex-none"
      bodyClassName="flex min-h-0 flex-col overflow-hidden p-0"
      icon={<ShieldBan className="size-3.5" />}
      title={t('players.tab_bans')}
    >
      {bansLoading ? (
        <div className="p-3">
          <RowsSkeleton />
        </div>
      ) : bans.length === 0 ? (
        <EmptyState className="gap-1 px-2 py-5 [&_svg]:size-5" icon={<ShieldBan />} title={t('players.noBans')} />
      ) : (
        <>
          <div className="flex flex-col gap-2 border-b px-3 py-2 sm:flex-row sm:items-center">
            <div className="relative min-w-0 flex-1">
              <Search aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                className="pl-8"
                placeholder={summaryLabel(t, 'players.banSearchPlaceholder', '搜索玩家、原因或操作者')}
                aria-label={summaryLabel(t, 'players.banSearchPlaceholder', '搜索玩家、原因或操作者')}
              />
            </div>
            <div className="flex shrink-0 gap-1" role="group" aria-label={summaryLabel(t, 'players.banFilterLabel', '封禁状态筛选')}>
              {(['all', 'active', 'lifted'] as const).map((value) => (
                <Button
                  key={value}
                  type="button"
                  size="sm"
                  variant={filter === value ? 'secondary' : 'ghost'}
                  aria-pressed={filter === value}
                  onClick={() => setFilter(value)}
                >
                  {filterLabel(value)}
                </Button>
              ))}
            </div>
          </div>
          <p className="px-3 py-1 text-xs text-muted-foreground">
            {t('players.banShowing', { defaultValue: '显示 {{shown}} / {{total}} 条', shown: filteredBans.length, total: bans.length })}
          </p>
          {filteredBans.length === 0 ? (
            <EmptyState className="gap-1 px-2 py-5 [&_svg]:size-5" icon={<Search />} title={summaryLabel(t, 'players.banNoMatch', '没有匹配的封禁记录')} description={summaryLabel(t, 'players.banNoMatchHint', '尝试清除搜索词或切换筛选条件')} />
          ) : (
          <div className="min-h-0 overflow-auto">
          {/* 移动端仍复用同一份记录数据，但把表头和行改成紧凑卡片，避免固定宽表横向挤压。 */}
          <Table className="block min-w-0 table-fixed @3xl/bans:table @3xl/bans:min-w-[760px]">
            <TableHeader className="hidden @3xl/bans:table-header-group">
              <TableRow>
                <TableHead className="w-[8.5rem]">{t('players.playerName')}</TableHead>
                {/* 无宽度 = 吃剩余空间：原因是唯一长度不可预期的列，让它当伸缩列。 */}
                <TableHead>{t('players.reason')}</TableHead>
                <TableHead className="w-[5rem]">{t('players.scope')}</TableHead>
                <TableHead className="w-[7rem]">{t('players.operator')}</TableHead>
                <TableHead className="w-[10.5rem] text-right">{t('players.banTime')}</TableHead>
                <TableHead className="w-[5.5rem]">{t('common.status')}</TableHead>
                <TableHead className="w-[4.5rem] text-right">{t('common.actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody className="block p-2 @3xl/bans:table-row-group @3xl/bans:p-0">
              {filteredBans.map((b) => (
                <TableRow
                  key={b.id}
                  className="mb-2 block rounded-lg border bg-card p-3 shadow-sm last:mb-0 @3xl/bans:mb-0 @3xl/bans:table-row @3xl/bans:rounded-none @3xl/bans:border-0 @3xl/bans:bg-transparent @3xl/bans:p-0 @3xl/bans:shadow-none"
                >
                  <TableCell className="flex items-center justify-between gap-2 border-0 p-0 font-medium @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5">
                    <span className="mr-2 text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('players.playerName')}</span>
                    <span className="min-w-0 truncate text-right @3xl/bans:text-left">{b.playerName}</span>
                  </TableCell>
                  {/* 桌面端截断，移动端允许换行，避免原因把卡片撑出视口。 */}
                  <TableCell
                    className="mt-2 block whitespace-normal border-0 p-0 text-muted-foreground @3xl/bans:mt-0 @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5 @3xl/bans:whitespace-nowrap"
                    title={b.reason || undefined}
                  >
                    <span className="mr-2 text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('players.reason')}</span>
                    <span className="@3xl/bans:block @3xl/bans:overflow-hidden @3xl/bans:text-ellipsis @3xl/bans:whitespace-nowrap">{b.reason || '--'}</span>
                  </TableCell>
                  <TableCell className="mt-2 block border-0 p-0 @3xl/bans:mt-0 @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5">
                    <span className="mr-2 text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('players.scope')}</span>
                    {scopeBadge(b)}
                  </TableCell>
                  <TableCell className="mt-2 block truncate border-0 p-0 text-muted-foreground @3xl/bans:mt-0 @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5">
                    <span className="mr-2 text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('players.operator')}</span>
                    {b.operator?.username || '--'}
                  </TableCell>
                  <TableCell className="mt-2 block border-0 p-0 text-left font-mono text-xs tabular-nums text-muted-foreground @3xl/bans:mt-0 @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5 @3xl/bans:text-right">
                    <span className="mr-2 font-sans text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('players.banTime')}</span>
                    {new Date(b.createdAt).toLocaleString()}
                  </TableCell>
                  <TableCell className="mt-2 block border-0 p-0 @3xl/bans:mt-0 @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5">
                    <span className="mr-2 text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('common.status')}</span>
                    <span className={`inline-flex items-center gap-1.5 text-xs ${b.active ? 'text-status-danger' : 'text-muted-foreground'}`}>
                      <span className={`h-2 w-2 shrink-0 rounded-full ${b.active ? 'bg-status-danger' : 'bg-muted-foreground'}`} />
                      {b.active ? t('players.banActive') : t('players.banLifted')}
                    </span>
                  </TableCell>
                  <TableCell className="mt-2 block border-0 p-0 text-left @3xl/bans:mt-0 @3xl/bans:table-cell @3xl/bans:px-2 @3xl/bans:py-1.5 @3xl/bans:text-right">
                    <span className="mr-2 text-xs font-medium text-muted-foreground @3xl/bans:hidden">{t('common.actions')}</span>
                    {b.active && (b.scope === 'instance' && b.scopeId === instanceId ? (
                      <Button variant="link" size="xs" className="h-auto p-0" onClick={() => setPendingUnban(b)}>
                        {t('players.unban')}
                      </Button>
                    ) : manageBansLink)}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          </div>
          )}
        </>
      )}

      <DangerConfirm
        open={pendingUnban !== null}
        title={t('players.unbanTitle')}
        description={t('players.unbanConfirm', { player: pendingUnban?.playerName || '', scope: t('players.scope_instance') + ' #' + instanceId })}
        confirmLabel={t('players.unban')}
        scope="group"
        pending={unbanning}
        onConfirm={() => void doUnban()}
        onCancel={() => setPendingUnban(null)}
      />
    </Panel>
  )
}

/** 白名单：实例原生作用域的添加/删除 + 探针不可达与查询失败的降级重试。 */
function WhitelistPanel({
  sectionId,
  whitelist,
  whitelistLoading = false,
  whitelistError = false,
  onRetryWhitelist,
  onWhitelistAction,
  notify,
}: InstancePlayersSegmentProps & { sectionId: string }) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [pending, setPending] = useState(false)

  const add = async (e: FormEvent) => {
    e.preventDefault()
    if (!name.trim()) return
    const player = name.trim()
    setPending(true)
    try {
      await onWhitelistAction({ action: 'add', player })
      notify('success', t('players.whitelistAdded', { player }))
      setName('')
    } catch {
      notify('error', t('common.error'))
    } finally {
      setPending(false)
    }
  }

  const remove = async (player: string) => {
    setPending(true)
    try {
      await onWhitelistAction({ action: 'remove', player })
      notify('success', t('players.whitelistRemoved', { player }))
    } catch {
      notify('error', t('common.error'))
    } finally {
      setPending(false)
    }
  }

  return (
    // 同为内容驱动卡：白名单通常十几人，撑高只会在卡内留死区。
    <Panel id={sectionId} tabIndex={-1} className="flex-none scroll-mt-2" icon={<ListChecks className="size-3.5" />} title={t('players.tab_whitelist')}>
      <div className="mb-2 flex items-center justify-between rounded-md bg-muted/40 px-2 py-1 text-xs">
        <span className="text-muted-foreground">{summaryLabel(t, 'players.whitelistCountLabel', '白名单成员')}</span>
        <span className="font-semibold tabular-nums">{!whitelistLoading && whitelist?.available ? whitelist.players.length + (whitelist.unresolvedCount ?? 0) : '—'}</span>
      </div>
      {/* 单行输入添加：行内微交互，不属「弹出表单」模态纪律范畴。
          宽度与下方行卡片列表取同一上限——原先表单 max-w-md、列表 max-w-md、
          而在线列表却铺满整宽，同一页三种宽度策略本身就是病症之一。 */}
      {!!whitelist?.unresolvedCount && (
        <p role="status" className="mb-2 text-sm text-status-warning">{t('players.whitelistUnresolved', { count: whitelist.unresolvedCount })}</p>
      )}
      {whitelist?.readOnly && <p className="mb-2 text-sm text-muted-foreground">{t('players.whitelistReadOnly')}</p>}
      {whitelist?.available && !whitelist.readOnly && (
        <form onSubmit={(e) => void add(e)} className="mb-3 flex max-w-[700px] flex-col gap-2 sm:flex-row">
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('players.whitelistAddPlaceholder')}
            className="min-w-0"
          />
          <Button type="submit" className="w-full shrink-0 sm:w-auto" disabled={pending || !name.trim()}>
            {t('players.whitelistAdd')}
          </Button>
        </form>
      )}

      {whitelistLoading ? (
        <RowsSkeleton />
      ) : whitelistError ? (
        /* 查询失败不落空表：显式错误提示 + 重试（复用 WhitelistTab 模式）。 */
        <div className="flex items-center gap-3">
          <p className="text-sm text-destructive">{t('common.error')}</p>
          <Button type="button" variant="outline" size="sm" onClick={onRetryWhitelist}>
            {t('common.refresh')}
          </Button>
        </div>
      ) : whitelist && !whitelist.available ? (
        whitelistUnsupported(whitelist)
          ? <p className="text-sm text-muted-foreground">{t('players.whitelistUnsupported')}</p>
          : <p className="text-sm text-status-warning">{whitelist.error || t('players.whitelistUnavailable')}</p>
      ) : !whitelist || whitelist.players.length === 0 ? !whitelist?.unresolvedCount && (
        <EmptyState className="gap-1 px-2 py-4 [&_svg]:size-5"
          icon={<ListChecks />}
          title={t('players.whitelistEmpty')}
          description={whitelist?.readOnly ? undefined : summaryLabel(t, 'players.whitelistEmptyHint', '在上方输入玩家名并点击添加，即可授予该实例白名单权限')}
        />
      ) : (
        <PlayerRowList label={t('players.tab_whitelist')}>
          {whitelist.players.map((p) => (
            <PlayerRow
              key={p}
              name={p}
              actions={!whitelist.readOnly && (
                <Button
                  variant="link"
                  size="xs"
                  className="h-auto p-0 text-status-danger hover:text-status-danger"
                  onClick={() => void remove(p)}
                >
                  {t('common.delete')}
                </Button>
              )}
            />
          ))}
        </PlayerRowList>
      )}
    </Panel>
  )
}
