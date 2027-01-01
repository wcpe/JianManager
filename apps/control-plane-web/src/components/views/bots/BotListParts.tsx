/* eslint-disable react-refresh/only-export-components -- 视图与随其导出的纯逻辑/变体同文件（沿用原组织方式），非组件导出按仓库约定在此豁免 */
import { Activity } from 'lucide-react'
import { managed, validTarget, normalizedTarget } from '@/lib/bots/bot-control'
import { BehaviorTarget } from './BehaviorFields'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Card } from '@jianmanager/ui/components/card'
import { BotHealthBar } from '@/components/views/console/BotHealthBar'
import type { BotInfo } from '@/lib/bots/bot'
import type { BotStatusCounts } from '@/lib/bots/bot-list'
import type { Distribution } from '@/lib/bots/bots-overview'
import type { BotRealtimeEvent } from '@/lib/bots/bot-realtime-types'
export function SummaryCards({ counts, dist, loading, fleetTotal, byStatus, status, onStatus }: {
  counts: BotStatusCounts
  dist: Distribution
  loading: boolean
  fleetTotal: number
  byStatus?: Record<string, number>
  status: string
  onStatus: (value: string) => void
}) {
  const { t } = useTranslation()
  const cards = [
    { key: '', label: t('bots.total'), value: counts.total, tone: 'bg-primary' },
    { key: 'connected', label: t('bots.online'), value: counts.online, tone: 'bg-status-success' },
    { key: 'connecting', label: t('bots.connecting'), value: counts.connecting, tone: 'bg-status-warning' },
    { key: 'error', label: t('bots.abnormal'), value: counts.error, tone: 'bg-status-danger' },
    { key: 'disconnected', label: t('bots.disconnected'), value: byStatus?.disconnected ?? 0, tone: 'bg-muted-foreground/60' },
    { key: 'stopped', label: t('bots.status_stopped'), value: byStatus?.stopped ?? 0, tone: 'bg-muted-foreground/40' },
  ]
  return (
    <Card className="gap-2.5 p-3">
      <div className="flex items-center justify-between gap-2 text-xs">
        <h3 className="font-medium">{t('bots.fleetHealth')}</h3>
        <span className="text-muted-foreground">{t('bots.distribution', { instances: dist.instances, nodes: dist.nodes })}</span>
      </div>
      <div className="grid grid-cols-3 gap-1.5 md:grid-cols-6">
        {cards.map(card => (
          <Button key={card.key} variant="ghost" aria-pressed={status === card.key} onClick={() => onStatus(status === card.key ? '' : card.key)}
            className={cn('h-auto flex-wrap justify-between gap-1 rounded-lg border border-transparent bg-muted/40 px-2 py-1.5 text-xs', status === card.key && 'border-primary/30 bg-primary/10 text-primary')}>
            <LegendDot className={card.tone} label={card.label} />
            <strong className="text-base tabular-nums">{loading ? '—' : card.value}</strong>
          </Button>
        ))}
      </div>
      {fleetTotal > 0 && <BotHealthBar className="h-1.5" total={fleetTotal} online={counts.online} byStatus={byStatus} />}
    </Card>
  )
}

/** 图例点：色块 + 文案，用于舰队健康条说明各段语义。 */
export function LegendDot({ className, label }: { className: string; label: string }) {
  return (
    <span className="inline-flex items-center gap-1">
      <span className={cn('size-2 rounded-full', className)} />
      {label}
    </span>
  )
}
export function BehaviorConfigDialog({
  open,
  behavior,
  target,
  onApply,
  onClose,
}: {
  open: boolean
  behavior: string
  target: string
  onApply: (target: string) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [value, setValue] = useState(target)
  const [prevOpen, setPrevOpen] = useState(open)
  // 打开时以当前 target 回填（渲染期同步，避免 effect）。
  if (open !== prevOpen) {
    setPrevOpen(open)
    if (open) setValue(target)
  }

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v) onClose() }}>
      <DialogContent className={cn(scrollableDialogContentClass, 'sm:max-w-md')}>
        <DialogHeader>
          <DialogTitle>{t('bots.behaviorConfigTitle', { behavior: t(`bots.${behavior}`, behavior) })}</DialogTitle>
        </DialogHeader>
        <ScrollableDialogBody className="py-1">
          <BehaviorTarget behavior={behavior} target={value} onTarget={setValue} />
        </ScrollableDialogBody>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button disabled={!validTarget(behavior, value)} onClick={() => onApply(normalizedTarget(behavior, value))}>{t('common.save')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
const STATUS_COLOR: Record<string, string> = {
  connected: 'text-status-success',
  connecting: 'text-status-warning',
  error: 'text-status-danger',
  stopped: 'text-muted-foreground',
  pending: 'text-muted-foreground',
}

/** 窥视行：单个 Bot 的名称 / 状态 / 行为，并可打开实时详情。 */
export function PeekRow({ bot, onOpen, select }: { bot: BotInfo; onOpen: () => void; select?: ReactNode }) {
  const { t } = useTranslation()
  return (
    <li className="flex flex-wrap items-center justify-between gap-1 py-1.5">
      {select}
      <Button
        type="button"
        variant="invisible"
        size="auto"
        // 窥视行里的 Bot 名本身就是入口：无按钮外壳，只是可点文字。
        // `block`：Button 基础类是 inline-flex，而 truncate（text-overflow）在 flex 容器上
        // 对匿名文本项不生效；它作为 flex 子项本就会被块化成块级盒，故显式写 block 保住省略号。
        className="block min-w-0 flex-1 truncate text-left font-medium hover:underline"
        onClick={onOpen}
      >
        {bot.name}
      </Button>
      {managed(bot) && <span className="text-xs text-muted-foreground">{t('botControl.fleet')}</span>}
      <div className="flex items-center gap-2">
        <span className={cn('text-xs', STATUS_COLOR[bot.status] ?? 'text-muted-foreground')}>
          {t(`bots.status_${bot.status}`, bot.status)}
        </span>
        <span className="w-16 text-right text-xs text-muted-foreground">
          {t(`bots.${bot.behavior}`, bot.behavior)}
        </span>
        <Button size="xs" variant="ghost" onClick={onOpen}>
          <Activity className="size-3" />
          {t('bots.detail')}
        </Button>
      </div>
      {bot.location && <p className="w-full text-xs text-muted-foreground">{bot.location}</p>}
      {bot.lastError && <p className="w-full break-all text-xs text-destructive">{bot.lastError}</p>}
    </li>
  )
}
export function BotMetric({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border px-3 py-2">
      <p className="text-xs text-muted-foreground">{label}</p>
      <p className="mt-1 truncate font-medium">{value}</p>
    </div>
  )
}

export function formatPosition(pos: { x: number; y: number; z: number }) {
  return `${pos.x.toFixed(1)}, ${pos.y.toFixed(1)}, ${pos.z.toFixed(1)}`
}

/** 
 * 事件时间格式化——**已移到 `@/lib/format/event-time` 作为单一真源**。
 *
 * 这里保留 re-export 只为不动既有调用点；新增代码请直接从 lib 导入，
 * 不要在这里再写一份乘除逻辑（跨端秒/毫秒混用正是这样积累起来的）。
 */
export { formatEventTime } from '@/lib/format/event-time'

export function formatBotEvent(event: BotRealtimeEvent) {
  const data = event.data
  if (event.type === 'chat') {
    return `${data.username ?? ''}: ${data.message ?? ''}`.trim()
  }
  if (event.type === 'error') {
    return String(data.error ?? '')
  }
  if (event.type === 'behavior-changed') {
    return String(data.behavior ?? '')
  }
  if (event.type === 'command-sent') {
    return String(data.command ?? '')
  }
  return JSON.stringify(data)
}
