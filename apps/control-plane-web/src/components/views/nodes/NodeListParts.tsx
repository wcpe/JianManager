import { useTranslation } from 'react-i18next'
import type { ReactNode } from 'react'
import { Box, Boxes, Ellipsis, Plus, Server } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Badge } from '@jianmanager/ui/components/badge'
import { Card } from '@jianmanager/ui/components/card'
import { MiniBar } from '@jianmanager/ui/components/mini-bar'
import { nodeStatusLevel } from '@/lib/nodes/node-list'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Button } from '@jianmanager/ui/components/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { formatFileSize } from '@/lib/shared/format-file-size'
import type { ArchivedNode, NodeInfo } from '@/lib/nodes/node-types'
/**
 * 节点身份块操作菜单：进入/解除维护、排空、下线收入「⋯」kebab。
 * 排空与下线标危险色；下线在线节点禁用 + tooltip。
 */
export function NodeActionsMenu({
  node,
  onToggleMaintenance,
  onDrain,
  onDelete,
  onShowDiagnostics,
  canManage = true,
  busy = false,
}: {
  canManage?: boolean
  busy?: boolean
  node: NodeInfo
  onToggleMaintenance: () => void
  onDrain: () => void
  onDelete: () => void
  /**
   * 打开进程日志诊断抽屉。可选：不传则不渲染该菜单项。
   *
   * 为什么放在菜单里：现场通常是「服务器起不来」，用户第一个想看的是进程日志，
   * 而入口藏在列表卡片上会多一次导航。由应用层注入是因为它要控制抽屉的开关状态。
   */
  onShowDiagnostics?: () => void
}) {
  const { t } = useTranslation()
  const reachable = node.status === 1 && node.tunnelConnected
  const canRetire = node.status === 0 && !node.tunnelConnected
  if (!canManage && !onShowDiagnostics) return null
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="sm" aria-label={t('nodes.actions')} title={t('nodes.actions')} className="size-9 shrink-0 p-0">
          <Ellipsis className="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="min-w-40 [&_[role=menuitem]]:min-h-10">
        {canManage && (
          <DropdownMenuItem onSelect={onToggleMaintenance} disabled={busy}>
            {node.maintenance ? t('nodes.uncordon') : t('nodes.cordon')}
          </DropdownMenuItem>
        )}
        {onShowDiagnostics && (
          <DropdownMenuItem onSelect={onShowDiagnostics} disabled={!reachable} title={!reachable ? t('diagnostics.offlineHint') : undefined}>
            {t('diagnostics.openNodeLog')}
          </DropdownMenuItem>
        )}
        {canManage && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={onDrain} disabled={busy || !reachable} title={!reachable ? t('nodes.waitingTunnel') : undefined}>
              {t('nodes.drain')}
            </DropdownMenuItem>
            <DropdownMenuItem variant="destructive" onSelect={onDelete} disabled={busy || !canRetire} title={!canRetire ? t('nodes.deleteOnlineHint') : undefined}>
              {t('nodes.delete')}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** 左栏列表中的单条资源 mini 水位（离线置灰为空轨）。 */
/** 
 * 单条资源水位。
 *
 * 【离线不画 0% 空轨】原先写的是 `value={online ? pct : 0}`：离线节点渲染成一条空轨，
 * 既不像「无数据」（看着像真的是 0%），又占着三格宽度，是最没信息量的一种表达。
 * 现在离线时直接不画条、改成一个明确的「无实时数据」占位短横，
 * 并保留 label 让用户知道这里本该有什么。
 */
function RowUsage({ label, pct, online }: { label: string; pct: number; online: boolean }) {
  const { t } = useTranslation()
  return (
    <div className="flex items-center gap-1">
      <span className="text-[9px] font-medium text-muted-foreground">{label}</span>
      {online ? (
        <MiniBar value={pct} className="w-10" />
      ) : (
        <span
          className="text-[9px] tabular-nums text-muted-foreground/50"
          title={t('nodes.noLiveData', '离线，无实时数据')}
          aria-label={t('nodes.noLiveData', '离线，无实时数据')}
        >
          --
        </span>
      )}
    </div>
  )
}

function formatNodeCapacity(ratio: number | null | undefined, totalMb: number, online: boolean): string {
  if (!online || ratio == null || !Number.isFinite(ratio) || totalMb <= 0) return '--'
  const totalBytes = totalMb * 1024 * 1024
  return `${Math.round(ratio * 100)}% · ${formatFileSize(ratio * totalBytes)} / ${formatFileSize(totalBytes)}`
}

function formatNodeCpu(ratio: number | null | undefined, cores: number, online: boolean, unit: string): string {
  if (!online || ratio == null || !Number.isFinite(ratio) || cores <= 0) return '--'
  return `${Math.round(ratio * 100)}% · ${(ratio * cores).toFixed(1)} / ${cores} ${unit}`
}

/** 节点卡片：按内容自适应高度，展示巡检所需的容量与实时信号。 */
export function NodeCard({
  node,
  instanceCount,
  onOpen,
  selectable,
  selected,
  onToggleSelect,
  onInstances,
  onCreate,
  menu,
}: {
  onInstances?: () => void
  onCreate?: () => void
  menu?: ReactNode
  node: NodeInfo
  instanceCount: number
  onOpen: () => void
  /** 显示勾选框（批量操作）。 */
  selectable?: boolean
  selected?: boolean
  onToggleSelect?: (id: number) => void
}) {
  const { t } = useTranslation()
  const online = node.status === 1
  const level = nodeStatusLevel(node.status)
  const statusLabel = node.maintenance ? t('nodes.maintenance') :
    online ? t('nodes.online') : node.status === 2 ? t('nodes.starting') : t('nodes.offline')
  const resources = [
    { key: 'cpu', value: node.cpuUsage, text: formatNodeCpu(node.cpuUsage, node.cpuCores, online, t('nodes.coreUnit', '核')) },
    { key: 'memory', value: node.memoryUsage, text: formatNodeCapacity(node.memoryUsage, node.memoryMb, online) },
    { key: 'disk', value: node.diskUsage, text: formatNodeCapacity(node.diskUsage, node.diskTotalMb, online) },
  ]
  return (
    <Card
      data-testid={`node-card-${node.id}`}
      data-selected={selected || undefined}
      className={cn('jm-node-card flex min-w-0 flex-col gap-2 rounded-lg px-4 py-3', selected && 'border-primary bg-primary/5 ring-1 ring-primary/50 ring-inset')}
    >
      <div className="flex min-w-0 items-center gap-2">
        {selectable && (
          <label className="-ml-1.5 flex size-9 shrink-0 cursor-pointer items-center justify-center">
            <Checkbox
              checked={!!selected}
              onCheckedChange={() => onToggleSelect?.(node.id)}
              aria-label={t('nodes.selectNode', { name: node.name })}
              data-testid={`node-card-select-${node.id}`}
            />
          </label>
        )}
        <button
          type="button" onClick={onOpen} title={node.name}
          aria-label={`${node.name} ${statusLabel}`}
          className="flex h-10 min-w-0 flex-1 items-center gap-1.5 rounded-md text-left text-sm font-semibold hover:text-primary focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Server className="size-4 shrink-0 text-muted-foreground" aria-hidden />
          <span className="truncate">{node.name}</span>
        </button>
        <StatusBadge level={node.maintenance ? 'warning' : level} label={statusLabel} />
        {menu}
      </div>
      <div className="jm-node-facts flex min-w-0 flex-col gap-2">
        <div className="flex min-w-0 items-center justify-between gap-2 text-xs text-muted-foreground">
          <span className="truncate font-mono" title={node.host}>{node.host || '--'}</span>
          <span className="shrink-0">{node.os || '--'} / {node.arch || '--'}</span>
        </div>
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
          <span title={t('nodes.grpcPort')}>{node.grpcPort > 0 ? node.grpcPort : '--'} / {node.wsPort || '--'}</span>
          <span className={online && !node.tunnelConnected ? 'text-status-warning' : ''}>
            {node.tunnelConnected ? t('nodes.tunnelConnected') : t('nodes.tunnelDirect')}
          </span>
          <span className="ml-auto" title={node.lastHeartbeat ?? undefined}>{t('nodes.heartbeat')} {relativeAge(node.lastHeartbeat)}</span>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-x-2 text-[11px] tabular-nums text-muted-foreground">
          <span>{t('nodes.cpuCores')} {node.cpuCores > 0 ? `${node.cpuCores} ${t('nodes.coreUnit')}` : '--'}</span>
          <span>{t('nodes.memoryTotal')} {node.memoryMb > 0 ? formatFileSize(node.memoryMb * 1024 * 1024) : '--'}</span>
          <span>{t('nodes.load')} {online && Number.isFinite(node.loadAvg1) ? node.loadAvg1.toFixed(2) : '--'}</span>
        </div>
      </div>
      <div className="jm-node-resources grid min-w-0 gap-2 text-xs tabular-nums">
        {resources.map(({ key, value, text }) => (
          <div key={key} className="space-y-1">
            <div className="flex flex-wrap justify-between gap-x-1">
              <span className="text-muted-foreground">{t('nodes.' + key)} </span>
              <span>{text}</span>
            </div>
            {online && Number.isFinite(value) && <MiniBar value={value * 100} className="w-full" />}
          </div>
        ))}
      </div>
      <div className="mt-auto flex min-w-0 flex-wrap items-center justify-between gap-1 border-t pt-2">
        {onInstances ? (
          <Button size="sm" variant="ghost" className="h-9 gap-1 px-2 text-xs" onClick={onInstances}>
            <Boxes className="size-4" />{t('nodes.showInstances')} {instanceCount}
          </Button>
        ) : <span className="text-xs">{t('nodes.instances')} {instanceCount}</span>}
        {onCreate && online && node.tunnelConnected && !node.maintenance ? (
          <Button size="sm" variant="outline" onClick={onCreate} className="h-9 gap-1 px-2 text-xs">
            <Plus className="size-4" />{t('nodes.quickCreate')}
          </Button>
        ) : (
          <Button size="sm" variant="outline" onClick={onOpen} className="h-9 px-2 text-xs">{t('common.details')}</Button>
        )}
      </div>
    </Card>
  )
}

/** 心跳相对时间（卡片用）：`3s` / `5m` / `2h` / `3d`。 */
function relativeAge(iso: string | null): string {
  if (!iso) return '--'
  const sec = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (!Number.isFinite(sec)) return '--'
  if (sec < 60) return `${sec}s`
  const min = Math.round(sec / 60)
  if (min < 60) return `${min}m`
  const hour = Math.round(min / 60)
  if (hour < 24) return `${hour}h`
  return `${Math.round(hour / 24)}d`
}

/** 左栏节点列表行：状态点呼吸灯 + 名 + host + mini 水位（CPU/内存）+ 实例数；选中高亮、离线置灰。 */
export function NodeListRow({
  node,
  instanceCount,
  selected,
  onSelect,
}: {
  node: NodeInfo
  instanceCount: number
  selected: boolean
  onSelect: () => void
}) {
  const { t } = useTranslation()
  const online = node.status === 1
  const level = nodeStatusLevel(node.status)
  return (
    // 列表行整行可点：卡片式外观（描边/圆角/选中态）全由 className 决定，
    // 故取 invisible + auto —— 按钮语义与焦点环交给 Button，视觉保持原样。
    <Button
      type="button"
      variant="invisible"
      size="auto"
      onClick={onSelect}
      aria-current={selected}
      className={cn(
        // block + font-normal：Button 基类是 inline-flex/font-medium，会把三行子块排成一行、
        // 且把 host 与水位的弱化文字一并加粗，故在此显式还原。
        'block w-full rounded-lg border px-2.5 py-2 text-left font-normal transition-colors',
        selected ? 'border-primary/40 bg-accent' : 'border-transparent hover:bg-accent/50',
        !online && 'opacity-60',
      )}
    >
      <div className="flex items-center gap-2">
        <span
          className={cn('size-2 shrink-0 rounded-full', online && 'animate-breathing')}
          style={{ backgroundColor: `var(--status-${level === 'neutral' ? 'info' : level})`, color: `var(--status-${level === 'neutral' ? 'info' : level})` }}
          aria-hidden
        />
        <span className="min-w-0 flex-1 truncate text-sm font-medium" title={node.name}>
          {node.name}
        </span>
        <span className="inline-flex shrink-0 items-center gap-0.5 text-[11px] text-muted-foreground">
          <Box className="size-3" />
          <span className="tabular-nums">{instanceCount}</span>
        </span>
      </div>
      <div className="mt-0.5 truncate pl-4 text-[11px] text-muted-foreground" title={node.host}>
        {node.host}
      </div>
      <div className="mt-1.5 flex items-center gap-2 pl-4">
        <RowUsage label="C" pct={(node.cpuUsage ?? 0) * 100} online={online} />
        <RowUsage label="M" pct={(node.memoryUsage ?? 0) * 100} online={online} />
        {node.maintenance && (
          <Badge variant="outline" className="ml-auto h-4 px-1 text-[9px] text-status-warning border-status-warning/50">
            {t('nodes.maintenance')}
          </Badge>
        )}
      </div>
    </Button>
  )
}

/** 收缩态窄轨中的单节点（仅状态点 + 名首字，hover tooltip 显名，点选中）。 */
export function NodeRailIcon({
  node,
  selected,
  onSelect,
}: {
  node: NodeInfo
  selected: boolean
  onSelect: () => void
}) {
  const online = node.status === 1
  const level = nodeStatusLevel(node.status)
  return (
    // 窄轨节点格：36px 方块的描边/选中态都是自绘，故取 invisible + auto。
    <Button
      type="button"
      variant="invisible"
      size="auto"
      onClick={onSelect}
      aria-current={selected}
      title={`${node.name} · ${node.host}`}
      className={cn(
        'relative grid size-9 place-items-center rounded-lg border text-xs font-semibold uppercase transition-colors',
        selected ? 'border-primary/40 bg-accent text-primary' : 'border-transparent text-foreground/70 hover:bg-accent/60',
        !online && 'opacity-60',
      )}
    >
      {node.name.slice(0, 1) || '?'}
      <span
        className={cn('absolute -right-0.5 -top-0.5 size-2 rounded-full ring-2 ring-card', online && 'animate-breathing')}
        style={{ backgroundColor: `var(--status-${level === 'neutral' ? 'info' : level})` }}
        aria-hidden
      />
    </Button>
  )
}
/** 归档列表行：名称 / host / 下线时间。 */
export function ArchivedNodeListRow({
  node,
  selected,
  onSelect,
}: {
  node: ArchivedNode
  selected: boolean
  onSelect: () => void
}) {
  const { t } = useTranslation()
  const when = node.deletedAt ? new Date(node.deletedAt).toLocaleString() : '--'
  return (
    // 归档列表行：整行可点、外观自绘，故取 invisible + auto。
    <Button
      type="button"
      variant="invisible"
      size="auto"
      onClick={onSelect}
      className={cn(
        // font-normal：抵消基类的 font-medium，三行里只有名称该加粗（由子元素控制）。
        'flex w-full flex-col gap-0.5 rounded-lg border px-3 py-2 text-left font-normal transition-colors',
        selected ? 'border-primary/40 bg-primary/5' : 'border-transparent hover:bg-accent/50',
      )}
    >
      <span className="truncate text-sm font-medium" title={node.name}>{node.name}</span>
      <span className="truncate text-xs text-muted-foreground" title={node.host}>{node.host}</span>
      <span className="truncate text-[11px] text-muted-foreground">
        {t('nodes.deletedAt')}: {when}
      </span>
    </Button>
  )
}

/**
 * 归档节点列表（已下线节点）。
 *
 * 【为什么单独一个表】归档节点没有实时水位（CPU/内存/磁盘用量），塞进 `NodeTable`
 * 会出现一整列空条；这里只展示「它是谁、什么时候下线的、还剩什么要清理」。
 * 它也是归档视图唯一的入口——此前 `?view=archive` 只能手输 URL 到达，列表还显示活跃节点。
 */
export function ArchivedNodeList({
  nodes,
  onOpen,
  onPurge,
  purging,
  canManage = true,
}: {
  canManage?: boolean
  nodes: ArchivedNode[]
  onOpen: (id: number) => void
  onPurge: (node: ArchivedNode) => void
  purging: boolean
}) {
  const { t } = useTranslation()
  if (nodes.length === 0) {
    return <p className="py-10 text-center text-sm text-muted-foreground">{t('nodes.archivedEmpty')}</p>
  }
  return (
    <ul className="divide-y rounded-lg border bg-card/60">
      {nodes.map((n) => (
        <li key={n.id} className="flex flex-wrap items-start gap-3 px-3 py-2 max-sm:flex-col max-sm:[&>div]:w-full">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <span className="truncate text-sm font-medium text-foreground">{n.name}</span>
              <Badge variant="outline" className="text-[10px] text-muted-foreground">
                {t('nodes.viewArchive')}
              </Badge>
            </div>
            <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground">
              <span className="font-mono">{n.host || '--'}</span>
              <span className="tabular-nums">
                {n.grpcPort || '--'} / {n.wsPort || '--'}
              </span>
              <span>{t('nodes.archivedAt')} {formatArchivedAt(n.deletedAt)}</span>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <Button variant="ghost" size="sm" onClick={() => onOpen(n.id)}>
              {t('common.details')}
            </Button>
            {canManage && <Button variant="outline" size="sm" className="h-9 text-destructive" disabled={purging} onClick={() => onPurge(n)}>
              {t('nodes.purge')}
            </Button>}
          </div>
        </li>
      ))}
    </ul>
  )
}

/** 归档时间：`YYYY-MM-DD HH:mm`；无效值回退 `--`。 */
function formatArchivedAt(iso: string | null | undefined): string {
  if (!iso) return '--'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '--'
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}
