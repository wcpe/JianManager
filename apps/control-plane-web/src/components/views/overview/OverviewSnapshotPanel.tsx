/**
 * 首页「时刻拆解」面板：点击资源趋势图某个时间点弹出，回答「那一刻发生了什么」。
 *
 * 这是「可下钻分析定位」的核心交互。趋势图本身只是跨节点聚合曲线——它告诉你
 * 「14:20 有个突刺」，但答不出「是哪台/哪个实例」。本面板把那一刻拆解成三层：
 *
 * 1. **节点水位**：那一刻每个节点的 CPU/负载/内存（按水位排序，红的在前）——空间定位「在哪台机器」；
 * 2. **Top 实例进程**：那一刻正在吃资源的受管实例进程——定位「是哪个实例」；
 * 3. **当时告警**：那一刻仍在燃烧的告警——印证「是不是已经在报警」。
 *
 * 三层每条都可点击跳详情，从「定位」直达「排查」。
 *
 * 数据边界（诚实呈现，不编造）：
 * - 进程快照只留 48h：点击更早的时刻，进程区显示「超出快照保留期」而非空图表；
 * - 节点水位 rollup 档可到数百天，但越老精度越粗（5m/1h 桶的最后值）；
 * - 整个接口是平台管理员限定：非管理员点击时刻显示降级文案，不发必现 403 的请求。
 */
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { X, AlertTriangle, Server, Cpu, ArrowRight, Clock, Users } from 'lucide-react'
import type { ReactNode } from 'react'

import { resourceLevel, statusTextClass } from '@jianmanager/ui/lib/threshold'
import { Skeleton } from '@jianmanager/ui/components/skeleton'
import { useClusterSnapshot, type ClusterSnapshot, type ClusterSnapshotNode } from '@/api/metrics'
import { fmtBytes } from '@/lib/metrics/metrics-format'
import { trendBucketBounds } from '@/lib/metrics/trend-bucket'
import { OverviewLink, type OverviewLinkArgs } from '@/components/views/overview/OverviewPageView'

/** 分辨率档位 → 桶名称的 i18n 键与兜底文案。 */
const BUCKET_LABEL: Record<string, { key: string; fallback: string }> = {
  raw: { key: 'dashboard.snapshotBucketRaw', fallback: '1 分钟桶' },
  '5m': { key: 'dashboard.snapshotBucket5m', fallback: '5 分钟桶' },
  '1h': { key: 'dashboard.snapshotBucket1h', fallback: '1 小时桶' },
}

/** 单个节点水位条目的展示。mem 百分比：有 total 时按 used/total 算，没有 total 退化为只显字节。 */
function memPctOf(n: ClusterSnapshotNode): number | null {
  if (n.memUsedBytes == null || n.memTotalBytes == null || n.memTotalBytes <= 0) return null
  return (n.memUsedBytes / n.memTotalBytes) * 100
}

/** 节点「最严重维度」的水位（用于排序：越红越靠前）。取 cpu/mem 中的较高者。 */
function nodeSeverity(n: ClusterSnapshotNode): number {
  const cpu = n.cpuPct ?? 0
  const mem = memPctOf(n) ?? 0
  return Math.max(cpu, mem)
}

/** 水位百分比的着色（复用 resourceLevel 三档判据，与仪表/健康墙同色）。 */
function levelClass(pct: number | null): string {
  if (pct == null) return 'text-muted-foreground'
  return statusTextClass(resourceLevel(pct))
}

/** 数值或 `--`（缺测不画 0）。 */
function pctText(v: number | null, decimals = 0): string {
  return v == null ? '--' : `${v.toFixed(decimals)}%`
}

export interface OverviewSnapshotPanelProps {
  /**
   * 快照查询上界（RFC3339，精确上界语义）：服务端取 `sampledAt ≤ at` 的最近一拍。
   * 点击趋势桶时由 `trendBucketDrilldownAt` 换算为「桶结束前 1ns（未结束的桶按当前时间截断）」，
   * 不再是桶起点本身。
   */
  at: string
  /**
   * 点击的趋势桶起点（趋势点 ts）。提供时头部显示桶区间而不是把查询上界 `at`
   * 当作「选中时刻」展示——`at` 是 14:24:59.999999999 这类精确上界，直接显示会误导。
   */
  bucketStart?: string | null
  /** 趋势响应给出的分辨率（raw / 5m / 1h），与 `bucketStart` 一起决定桶区间文案。 */
  resolution?: string | null
  /** 是否平台管理员（决定是否发请求 + 降级文案）。 */
  isPlatformAdmin: boolean
  /** 关闭面板。 */
  onClose: () => void
  /** 链接渲染插槽。 */
  renderLink?: (args: OverviewLinkArgs) => ReactNode
}

export function OverviewSnapshotPanel({
  at,
  bucketStart,
  resolution,
  isPlatformAdmin,
  onClose,
  renderLink,
}: OverviewSnapshotPanelProps) {
  const { t } = useTranslation()
  // 仅平台管理员发请求（非管理员点必现 403，干脆不发、直接降级文案）。
  const { data, isLoading, isError } = useClusterSnapshot({ at, enabled: isPlatformAdmin })

  /** 节点按最严重维度水位排序（红的在前），让人第一眼看到「哪台最危险」。 */
  const sortedNodes = useMemo(() => {
    if (!data?.nodes) return []
    return [...data.nodes].sort((a, b) => nodeSeverity(b) - nodeSeverity(a))
  }, [data])

  /** 直接以 at 为显示时的兜底标签（没有传入桶信息时沿用旧行为）。 */
  const atLabel = useMemo(() => {
    const d = new Date(at)
    return Number.isNaN(d.getTime()) ? at : d.toLocaleString()
  }, [at])

  /**
   * 桶区间标签：把「用户点中的桶」讲清楚（桶起点 – 桶结束 + 粒度），
   * 避免把查询上界（桶结束前 1ns）误显示成选中时刻。
   */
  const bucketLabel = useMemo(() => {
    if (!bucketStart) return null
    const bounds = trendBucketBounds(bucketStart, resolution)
    if (!bounds) return null
    const start = new Date(bounds.startMs)
    const end = new Date(bounds.endMs)
    const startText = start.toLocaleString()
    // 同一天只显示结束时刻（时:分），跨天则两端都带日期，避免「23:55 – 00:00」看不出跨日。
    const sameDay = start.toDateString() === end.toDateString()
    const endText = sameDay
      ? end.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
      : end.toLocaleString()
    const bucket = BUCKET_LABEL[resolution ?? '']
    const bucketText = bucket ? t(bucket.key, bucket.fallback) : String(resolution ?? '')
    return {
      rangeText: t('dashboard.snapshotBucketRange', '{{start}} – {{end}}（{{bucket}}）', {
        start: startText,
        end: endText,
        bucket: bucketText,
      }),
    }
  }, [bucketStart, resolution, t])

  return (
    <div
      data-testid="overview-snapshot-panel"
      className="flex max-h-full w-full flex-col overflow-hidden rounded-lg border border-border bg-popover shadow-soft-3"
      role="dialog"
      aria-label={t('dashboard.snapshotTitle', '时刻拆解')}
    >
      {/* 头部：选中的时刻 + 关闭。右侧「查看完整监控」跳平台全景监控页。 */}
      <div className="flex shrink-0 items-center gap-2 border-b border-border px-3 py-2">
        <Clock className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        <div className="min-w-0 flex-1">
          <div className="truncate text-xs font-medium">{t('dashboard.snapshotTitle', '时刻拆解')}</div>
          {/*
            有桶信息时显示桶区间（用户点中的那一桶），而不是 `at`（桶结束前 1ns 的查询上界）：
            把 14:24:59.999999999 标成「选中时刻」会误导读者以为点的是这一刻。
          */}
          <div
            data-testid="snapshot-at-label"
            data-at={at}
            className="truncate text-[11px] tabular-nums text-muted-foreground"
          >
            {bucketLabel ? bucketLabel.rangeText : atLabel}
          </div>
          {bucketLabel && (
            <div data-testid="snapshot-bucket-hint" className="truncate text-[10px] text-muted-foreground">
              {t('dashboard.snapshotBucketHint', '取该桶内最后一条样本')}
            </div>
          )}
        </div>
        <OverviewLink href="/monitor" className="hidden shrink-0 items-center gap-0.5 text-[11px] text-primary hover:underline sm:flex" renderLink={renderLink}>
          {t('dashboard.viewFullMonitor', '查看完整监控')}
          <ArrowRight className="size-3" aria-hidden />
        </OverviewLink>
        <button
          type="button"
          onClick={onClose}
          aria-label={t('common.close', '关闭')}
          className="shrink-0 rounded-md p-1 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
        >
          <X className="size-3.5" aria-hidden />
        </button>
      </div>

      {/* 内容区：固定高度内滚动（面板盖在趋势图上，不能把整页顶穿）。 */}
      <div data-testid="overview-snapshot-scroll" className="min-h-0 flex-1 overflow-y-auto px-3 py-2">
        {!isPlatformAdmin ? (
          // 非管理员：拆解接口是管理员限定，直接给降级文案，不发必现 403 的请求。
          <p className="py-6 text-center text-sm text-muted-foreground">
            {t('dashboard.snapshotAdminOnly', '时刻拆解需要平台管理员权限')}
          </p>
        ) : isError ? (
          <p className="py-6 text-center text-sm text-destructive">{t('dashboard.snapshotUnavailable', '时刻拆解加载失败')}</p>
        ) : isLoading ? (
          <div className="space-y-2 py-1">
            <Skeleton className="h-16 w-full" />
            <Skeleton className="h-16 w-full" />
            <Skeleton className="h-12 w-full" />
          </div>
        ) : data ? (
          <div className="space-y-3">
            {/* ── 节点水位：空间定位「在哪台机器」 ── */}
            <section>
              <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                <Server className="size-3" aria-hidden />
                {t('dashboard.snapshotNodes', '节点水位')}
              </div>
              {sortedNodes.length === 0 ? (
                <p className="py-2 text-[11px] text-muted-foreground">{t('dashboard.snapshotEmpty', '该时刻无数据')}</p>
              ) : (
                <ul className="space-y-1">
                  {sortedNodes.map((n) => {
                    const memPct = memPctOf(n)
                    return (
                      <li key={n.nodeUuid}>
                        <OverviewLink
                          href={`/monitor?node=${n.nodeUuid}`}
                          className="group flex items-center gap-2 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent"
                          renderLink={renderLink}
                        >
                          <span className="min-w-0 flex-1 truncate font-medium">{n.nodeName || n.nodeUuid}</span>
                          <span className={`shrink-0 tabular-nums ${levelClass(n.cpuPct)}`} title={t('dashboard.totalCpu')}>
                            CPU {pctText(n.cpuPct)}
                          </span>
                          <span className={`shrink-0 tabular-nums ${levelClass(memPct)}`} title={t('dashboard.totalMem')}>
                            {n.memUsedBytes == null ? '--' : fmtBytes(n.memUsedBytes)}
                          </span>
                          <span className="shrink-0 tabular-nums text-muted-foreground" title={t('dashboard.totalLoad')}>
                            {n.loadPct == null ? '--' : `${n.loadPct.toFixed(2)}×`}
                          </span>
                          <ArrowRight className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
                        </OverviewLink>
                      </li>
                    )
                  })}
                </ul>
              )}
            </section>

            {/* ── Top 实例进程：定位「是哪个实例在吃资源」 ── */}
            <section>
              <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                <Cpu className="size-3" aria-hidden />
                {t('dashboard.snapshotProcesses', '资源占用 Top 实例')}
              </div>
              {data.topProcesses.length === 0 ? (
                // 空有两种可能：当时没有受管进程，或 at 超出 48h 快照保留期被清理。
                // 后端无法区分（都是空数组），故文案讲清两种可能而非武断其一。
                <p className="py-2 text-[11px] text-muted-foreground">
                  {t('dashboard.snapshotNoProcess', '无进程快照（当时无受管进程，或已超出 48h 快照保留期）')}
                </p>
              ) : (
                <ul className="space-y-1">
                  {data.topProcesses.map((p) => (
                    <li key={`${p.instanceUuid}-${p.pid}`}>
                      <OverviewLink
                        href={`/monitor?instance=${p.instanceUuid}`}
                        className="group flex items-center gap-2 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent"
                        renderLink={renderLink}
                      >
                        <span className="min-w-0 flex-1 truncate font-medium" title={p.commandSummary}>{p.name}</span>
                        <span className={`shrink-0 tabular-nums ${levelClass(p.cpuPercent)}`}>{p.cpuPercent.toFixed(0)}%</span>
                        <span className="shrink-0 tabular-nums text-muted-foreground">{fmtBytes(p.rssBytes)}</span>
                        <ArrowRight className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
                      </OverviewLink>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            {/* ── 当时玩家分布：玩家在线图钻取回答「那一刻人在哪个服」 ── */}
            <PlayerDistributionSection data={data} renderLink={renderLink} />

            {/* ── 当时告警：印证「是不是已经在报警」 ── */}
            <section>
              <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                <AlertTriangle className="size-3" aria-hidden />
                {t('dashboard.snapshotAlerts', '当时告警')}
              </div>
              {data.burningAlerts.length === 0 ? (
                <p className="py-2 text-[11px] text-muted-foreground">{t('dashboard.snapshotNoAlert', '该时刻无燃烧中的告警')}</p>
              ) : (
                <ul className="space-y-1">
                  {data.burningAlerts.map((a) => {
                    const critical = a.level.toLowerCase() === 'critical' || a.level.toLowerCase() === 'error'
                    // 实例维度告警直达实例详情；节点/全局维度没有可用详情定位，跳告警页。
                    const href = a.instanceName && a.targetId > 0 ? `/instances/${a.targetId}` : '/alerts'
                    return (
                      <li key={a.id}>
                        <OverviewLink
                          href={href}
                          className="group flex items-center gap-2 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent"
                          renderLink={renderLink}
                        >
                          <span className={`size-1.5 shrink-0 rounded-full ${critical ? 'bg-status-danger' : 'bg-status-warning'}`} aria-hidden />
                          <span className="min-w-0 flex-1 truncate">
                            {a.instanceName ? `${a.instanceName} · ${a.message}` : a.message}
                          </span>
                          <ArrowRight className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
                        </OverviewLink>
                      </li>
                    )
                  })}
                </ul>
              )}
            </section>
          </div>
        ) : null}
      </div>
    </div>
  )
}

/**
 * 「当时玩家分布」区块：玩家在线图点击钻取的核心内容。
 *
 * 【为什么独立成组件】面板主体已经很长，这一区有自己的合计计算、占比条与空态文案，
 * 抽出来让各区结构对称（节点水位 / Top 进程 / 玩家分布 / 当时告警各一块）。
 *
 * 【占比条口径】相对**本榜最大值**归一（不是相对合计）——分布回答的是「人集中在哪」，
 * 相对最大者的比例让第一名恒满条、其余按其相对于第一名的规模递减，一眼看出集中度。
 */
function PlayerDistributionSection({
  data,
  renderLink,
}: {
  data: ClusterSnapshot
  renderLink?: (args: OverviewLinkArgs) => ReactNode
}) {
  const { t } = useTranslation()
  const players = data.playerInstances ?? []
  // 合计：榜上各实例求和。注意 Top 8 截断——实例更多时合计是「榜上合计」而非全网精确值，
  // 但玩家分布的意义在集中度，精确全网合计已由趋势读数表的「当前在线」承担。
  const total = players.reduce((sum, p) => sum + p.players, 0)
  const max = players.length > 0 ? Math.max(...players.map((p) => p.players), 1) : 1

  return (
    <section data-testid="snapshot-player-distribution">
      <div className="mb-1 flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
        <Users className="size-3" aria-hidden />
        {t('dashboard.snapshotPlayers', '当时玩家分布')}
        {players.length > 0 && (
          <span className="tabular-nums">
            · {t('dashboard.snapshotPlayersTotal', '合计 {{count}} 人', { count: Math.round(total) })}
          </span>
        )}
      </div>
      {players.length === 0 ? (
        <p className="py-2 text-[11px] text-muted-foreground">
          {t('dashboard.snapshotNoPlayers', '该时刻无玩家采样（当时无在线上报，或样本已超保留期）')}
        </p>
      ) : (
        <ul className="space-y-1">
          {players.map((p) => (
            <li key={p.instanceUuid}>
              <OverviewLink
                href={`/monitor?instance=${p.instanceUuid}`}
                className="group flex items-center gap-2 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent"
                renderLink={renderLink}
              >
                <span className="min-w-0 flex-1 truncate font-medium">{p.name || p.instanceUuid}</span>
                {/* 占比细条：相对榜上最大者，第一名恒满。 */}
                <span className="h-1.5 w-16 shrink-0 overflow-hidden rounded-full bg-muted" aria-hidden>
                  <span
                    className="block h-full rounded-full bg-primary/70"
                    style={{ width: `${Math.max((p.players / max) * 100, p.players > 0 ? 4 : 0)}%` }}
                  />
                </span>
                <span className="shrink-0 tabular-nums text-muted-foreground">
                  {t('dashboard.playersOnlineCount', '{{count}} 人', { count: Math.round(p.players) })}
                </span>
                <ArrowRight className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" aria-hidden />
              </OverviewLink>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
