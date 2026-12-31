import { useMemo, useState, type CSSProperties, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { MiniBar } from '@jianmanager/ui/components/mini-bar'
import { Panel } from '@jianmanager/ui/components/panel'
import { HoverCard, HoverCardContent, HoverCardTrigger } from '@jianmanager/ui/components/hover-card'
import { cn } from '@jianmanager/ui'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { HEALTH_WALL_SORTS, formatPct, healthLevelTone, summarizeHealthWall } from '@/lib/metrics/health-wall'
import { toneChipClass } from '@jianmanager/ui/lib/tone'
import type { HealthLevel, HealthWallNode, HealthWallSort } from '@/lib/metrics/health-wall-types'

/**
 * 分级 → 单元格视觉（边条标签式）。
 *
 * 【为什么是边条而不是整块色底】旧版整格淡色底（/20 透明度）：分级间色差小、
 * 降级橙与健康绿一眼难分，且大面积色块在节点少时显得「一滩颜色」。
 * 边条标签式：左侧 3px 全饱和状态色条承担「一眼定位分级」，
 * 底色降到 /10 保持轻量，右上角文字徽标把分级写成字——颜色不再是唯一信息通道
 * （色盲友好，也是 hover 之外的第二读数）。
 */
const CELL_BG: Record<HealthLevel, string> = {
  offline: 'bg-status-danger/10 hover:bg-status-danger/20',
  stale: 'bg-status-info/10 hover:bg-status-info/20',
  degraded: 'bg-status-warning/10 hover:bg-status-warning/20',
  healthy: 'bg-status-success/10 hover:bg-status-success/20',
}

/** 分级 → 左侧边条全色（inline style：border-l-<token> 的 Tailwind 工具类不经 @theme 注册，用 CSS 变量直写最稳）。 */
const CELL_BAR: Record<HealthLevel, string> = {
  offline: 'var(--status-danger)',
  stale: 'var(--status-info)',
  degraded: 'var(--status-warning)',
  healthy: 'var(--status-success)',
}

/** 单元格链接渲染插槽（应用侧注入 react-router Link；缺省渲染原生 `<a>`）。 */
export interface HealthWallCellLinkArgs {
  href: string
  ariaLabel: string
  className: string
  style?: CSSProperties
  level: HealthLevel
  children: ReactNode
}

/** 单个健康格：左侧状态色条 + 状态文字徽标 + 标注化读数，点击一键下钻单台监控。 */
function HealthCell({
  node,
  renderLink,
}: {
  node: HealthWallNode
  renderLink?: (args: HealthWallCellLinkArgs) => ReactNode
}) {
  const { t } = useTranslation()
  /*
    边框语义分两层：
    - 左 3px 实色条：分级主视觉（全饱和状态色）；
    - 其余三边：stale/offline 用虚线暗示「数据不新鲜/不可达」，其余透明占位防跳动。
    border 颜色不经 Tailwind 工具类（per-side 色板未注册），统一走 inline style + token 变量。
  */
  const stale = node.level === 'offline' || node.level === 'stale'
  const className = cn(
    'flex min-w-0 flex-col gap-1 rounded-md p-2 pl-2.5 text-xs transition-all hover:shadow-soft-2',
    CELL_BG[node.level],
  )
  const style: CSSProperties = {
    borderLeft: `3px solid ${CELL_BAR[node.level]}`,
    borderTop: stale ? '1px dashed var(--border)' : '1px solid transparent',
    borderRight: stale ? '1px dashed var(--border)' : '1px solid transparent',
    borderBottom: stale ? '1px dashed var(--border)' : '1px solid transparent',
  }
  const levelText = t(`healthWall.level.${node.level}`, node.level)
  const readings = [
    ['CPU', node.cpuPct],
    [t('healthWall.sortMem'), node.memPct],
    [t('healthWall.sortDisk'), node.diskPct],
  ] as const

  const children = (
    <>
      {/* 行 1：节点名 + 状态文字徽标（颜色不再是唯一信息通道）。 */}
      <span className="flex min-w-0 items-center justify-between gap-1">
        <span className="truncate font-medium text-foreground">{node.name}</span>
        <span
          className={cn('shrink-0 rounded px-1 py-px text-[10px] leading-4', toneChipClass(healthLevelTone(node.level)))}
        >
          {levelText}
        </span>
      </span>
      <span className="jm-health-values">
        {readings.map(([label, value]) => (
          <span key={label}>
            <span>{label}</span>
            <b>{formatPct(value)}</b>
          </span>
        ))}
      </span>
      {/* 窄卡片按组换行，避免英文标签与数字分离或跨入邻卡。 */}
      <span className="flex flex-wrap items-center gap-1.5 text-[10px] whitespace-nowrap text-muted-foreground">
        <span>
          {t('healthWall.cell.running', '运行')} {node.running}
        </span>
        <span className={node.crashed > 0 ? 'font-medium text-status-danger' : undefined}>
          {t('healthWall.cell.crashed', '崩溃')} {node.crashed}
        </span>
        <span>
          {t('healthWall.cell.stopped', '停止')} {node.stopped}
        </span>
      </span>
    </>
  )

  const ariaLabel = node.name + ' ' + levelText
  const cell = renderLink
    ? renderLink({ href: node.href, ariaLabel, className, style, level: node.level, children })
    : (
      <a href={node.href} aria-label={ariaLabel} data-testid="health-wall-cell" data-level={node.level} className={className} style={style}>
        {children}
      </a>
    )

  return (
    <HoverCard openDelay={240} closeDelay={100}>
      <HoverCardTrigger asChild>{cell}</HoverCardTrigger>
      <HoverCardContent align="center" side="top" collisionPadding={12} data-testid="health-wall-preview" className="jm-health-preview">
        <div className="flex items-center justify-between gap-2">
          <strong className="truncate">{node.name}</strong>
          <span className={cn('rounded px-1.5 py-0.5', toneChipClass(healthLevelTone(node.level)))}>{levelText}</span>
        </div>
        <p className="truncate text-muted-foreground">
          {node.zone && node.zone + ' · '}{t('healthWall.cell.freshness')} · {t('dashboard.freshness.' + node.freshness)}
        </p>
        {readings.map(([name, value]) => (
          <div key={name} className="jm-reading-row">
            <span>{name}</span>
            {value != null && <MiniBar value={value} className="jm-reading-meter" />}
            <b>{formatPct(value)}</b>
          </div>
        ))}
        <div className="mt-1 flex justify-between gap-2 border-t pt-2">
          <span>{t('healthWall.cell.activeAlerts')} {node.activeAlerts}</span>
          <span className="text-primary">{t('dashboard.reading.detail')} →</span>
        </div>
      </HoverCardContent>
    </HoverCard>
  )
}

/**
 * 分级图例：各级计数与配色，**可点击过滤**。
 *
 * 服务端会按当前排序截断结果。图例按本次返回的全部节点计数，
 * 不受客户端筛选和分批渲染影响。
 */
function HealthLegend({
  nodes,
  filter,
  onFilterChange,
}: {
  nodes: HealthWallNode[]
  filter: HealthLevel | null
  onFilterChange: (level: HealthLevel | null) => void
}) {
  const { t } = useTranslation()
  const summary = summarizeHealthWall(nodes)
  const entries: { level: HealthLevel; count: number }[] = [
    { level: 'offline', count: summary.offline },
    { level: 'stale', count: summary.stale },
    { level: 'degraded', count: summary.degraded },
    { level: 'healthy', count: summary.healthy },
  ]
  return (
    <div
      data-testid="health-wall-legend"
      className="mb-3 flex flex-wrap items-center gap-1.5 border-b pb-3 text-xs text-muted-foreground"
    >
      <button type="button" data-testid="health-wall-filter-all" aria-pressed={!filter}
        onClick={() => onFilterChange(null)}
        className="min-h-8 rounded-md px-2 py-1 hover:bg-accent/60 aria-pressed:bg-accent aria-pressed:font-medium aria-pressed:text-foreground max-sm:min-h-10">
        {t('dashboard.all')} {nodes.length}
      </button>
      {entries.map(({ level, count }) => {
        const active = filter === level
        return (
          <button
            key={level}
            type="button"
            data-testid={`health-wall-filter-${level}`}
            data-active={active || undefined}
            aria-pressed={active}
            /* 计数为 0 的级仍可点击（过滤出空墙本身就是有效信息），但视觉上弱化。 */
            onClick={() => onFilterChange(active ? null : level)}
            className={cn(
              'inline-flex min-h-8 items-center gap-1.5 rounded-md px-2 py-1 transition-colors max-sm:min-h-10',
              active ? 'bg-accent font-medium text-foreground' : 'hover:bg-accent/60',
              count === 0 && !active && 'opacity-60',
            )}
          >
            <span
              className={cn('inline-block size-2.5 rounded-sm', toneChipClass(healthLevelTone(level)))}
              aria-hidden="true"
            />
            {t(`healthWall.level.${level}`, level)} {count}
          </button>
        )
      })}
      {filter && (
        <span data-testid="health-wall-filter-hint" className="ml-1 text-[11px] text-muted-foreground">
          {t('healthWall.filterActive', { level: t(`healthWall.level.${filter}`, filter) })}
        </span>
      )}
    </div>
  )
}

/** 排序键 → i18n 键（选项文案）。 */
const SORT_LABEL_KEYS: Record<HealthWallSort, string> = {
  level: 'healthWall.sortLevel',
  cpu: 'healthWall.sortCpu',
  mem: 'healthWall.sortMem',
  disk: 'healthWall.sortDisk',
  instances: 'healthWall.sortInstances',
}

/** 大集群下默认分批渲染的批大小。 */
const HEALTH_WALL_PAGE_SIZE = 200

export interface HealthWallProps {
  /** 节点快照（容器经 useHealthWall 取数）。 */
  nodes: HealthWallNode[]
  /** 结果被服务端截断（节点过多）。 */
  truncated?: boolean
  /** 取数失败。 */
  isError?: boolean
  /** 当前排序键（容器持有：它决定取数）。 */
  sort: HealthWallSort
  onSortChange: (sort: HealthWallSort) => void
  /** 单元格链接渲染插槽。 */
  renderLink?: (args: HealthWallCellLinkArgs) => ReactNode
}

/** 
 * 集群健康墙：逐节点热力矩阵 + 分级 + 排序 + 图例过滤 + 一键下钻。
 * 只读 CP 快照（零 Worker RPC），服务端按 ?sort 排序后再截断。
 * 大集群下默认分批渲染（避免一次挂载数百 DOM 节点），可「显示更多」逐批展开。
 */
export function HealthWall({
  nodes,
  truncated = false,
  isError = false,
  sort,
  onSortChange,
  renderLink,
}: HealthWallProps) {
  const { t } = useTranslation()
  const [visible, setVisible] = useState(HEALTH_WALL_PAGE_SIZE)
  const [filter, setFilter] = useState<HealthLevel | null>(null)
  const filtered = useMemo(() => (filter ? nodes.filter((n) => n.level === filter) : nodes), [nodes, filter])
  const shown = filtered.slice(0, visible)

  let body
  if (isError) {
    body = <p className="py-8 text-center text-sm text-destructive">{t('healthWall.loadFailed', '健康墙加载失败')}</p>
  } else if (nodes.length === 0) {
    body = <p className="py-8 text-center text-sm text-muted-foreground">{t('healthWall.empty', '暂无节点')}</p>
  } else {
    body = (
      <>
        <HealthLegend nodes={nodes} filter={filter} onFilterChange={setFilter} />
        <div
          data-testid="health-wall-grid"
          className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,9.5rem),1fr))] gap-2"
        >
          {shown.map((node) => (
            <HealthCell key={node.nodeId} node={node} renderLink={renderLink} />
          ))}
        </div>
        {filtered.length === 0 && filter && (
          <p className="py-4 text-center text-xs text-muted-foreground">
            {t('healthWall.filteredEmpty', '已返回的节点中无匹配项')}
          </p>
        )}
        {filtered.length > shown.length && (
          <div className="mt-3 text-center">
            {/* 朴素的次级按钮：描边 + 小号，直接落 outline + xs。 */}
            <Button
              type="button"
              variant="outline"
              size="xs"
              data-testid="health-wall-more"
              onClick={() => setVisible((v) => v + HEALTH_WALL_PAGE_SIZE)}
              className="text-muted-foreground hover:text-foreground"
            >
              {t('healthWall.showMore', { count: filtered.length - shown.length })}
            </Button>
          </div>
        )}
        {truncated && (
          <p data-testid="health-wall-truncated" className="mt-2 text-center text-xs text-muted-foreground">
            {t('healthWall.truncated', { count: nodes.length })}
          </p>
        )}
      </>
    )
  }

  return (
    <Panel
      data-testid="health-wall"
      title={t('healthWall.title', '集群健康墙')}
      actions={
        // 排序是固定枚举（4 个键），本可走 Radix Select；但这是页头 actions 里的窄条控件，
        // 原生 select 的紧凑高度与「点开就是系统列表」更贴合此处（也是测试按 testid 直接
        // selectOptions 的既有契约），故只换成统一外观的 NativeSelect，语义与交互不变。
        <label className="flex items-center gap-2 text-xs text-muted-foreground">
          {t('healthWall.sortLabel', '排序')}
          <NativeSelect
            value={sort}
            onChange={(event) => onSortChange(event.target.value as HealthWallSort)}
            data-testid="health-wall-sort"
            size="sm"
            className="w-auto text-xs"
          >
            {HEALTH_WALL_SORTS.map((key) => (
              <option key={key} value={key}>
                {t(SORT_LABEL_KEYS[key], key)}
              </option>
            ))}
          </NativeSelect>
        </label>
      }
      bodyClassName="p-3"
    >
      {body}
    </Panel>
  )
}
