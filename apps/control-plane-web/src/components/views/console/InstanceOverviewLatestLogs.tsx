import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Copy, FileText, Search } from 'lucide-react'

import { copyToClipboard } from '@/lib/shared/clipboard'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import { cn } from '@jianmanager/ui'
import type { LogEntry } from '@/lib/console/console-log-types'

export interface InstanceOverviewLatestLogsLinkArgs {
  to: string
  className?: string
  children: ReactNode
}

export interface InstanceOverviewLatestLogsProps {
  logs: LogEntry[]
  hours?: 1 | 24
  onHoursChange?: (hours: 1 | 24) => void
  isLoading?: boolean
  isError?: boolean
  isIncomplete?: boolean
  renderLink?: (args: InstanceOverviewLatestLogsLinkArgs) => ReactNode
  onOpenLogs?: () => void
}

type LevelFilter = 'all' | 'error' | 'warn' | 'info'

/**
 * 最近日志：紧凑高密度列表 + 关键信息优先，不再把内容锁在小高度滚动区里。
 * 搜索与级别筛选只作用于当前快照，完整查询仍由「查看日志」入口承接。
 */
export function InstanceOverviewLatestLogs({ logs, hours = 1, onHoursChange, isLoading, isError, isIncomplete, renderLink, onOpenLogs }: InstanceOverviewLatestLogsProps) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [level, setLevel] = useState<LevelFilter>('all')
  const [copiedId, setCopiedId] = useState<string | null>(null)

  const title = t('serverConsole.overviewLatestLogs', { defaultValue: '最近日志' })
  const sorted = useMemo(() => [...logs].sort((a, b) => timestamp(b.time) - timestamp(a.time)), [logs])
  const counts = useMemo(() => ({
    all: sorted.length,
    error: sorted.filter((log) => log.level === 'error').length,
    warn: sorted.filter((log) => log.level === 'warn').length,
    info: sorted.filter((log) => log.level !== 'error' && log.level !== 'warn').length,
  }), [sorted])
  const rows = useMemo(() => {
    const needle = query.trim().toLowerCase()
    return sorted
      .filter((log) => {
        if (level === 'error' && log.level !== 'error') return false
        if (level === 'warn' && log.level !== 'warn') return false
        if (level === 'info' && (log.level === 'error' || log.level === 'warn')) return false
        if (!needle) return true
        return `${log.message} ${log.level}`.toLowerCase().includes(needle)
      })
      .slice(0, 30)
  }, [sorted, query, level])

  const openLogs = renderLink
    ? renderLink({ to: '/logs', className: 'text-[11px] text-muted-foreground hover:text-primary', children: `${t('serverConsole.overviewOpenLogs', { defaultValue: '查看日志' })} →` })
    : <Button type="button" size="sm" variant="invisible" onClick={() => onOpenLogs?.()}>{t('serverConsole.overviewOpenLogs', { defaultValue: '查看日志' })} →</Button>

  const copyLog = async (log: LogEntry, key: string) => {
    const ok = await copyToClipboard(`${new Date(log.time).toLocaleString()} [${log.level.toUpperCase()}] ${log.message}`)
    if (ok) {
      setCopiedId(key)
      window.setTimeout(() => setCopiedId((current) => (current === key ? null : current)), 1200)
    }
  }

  const filters: { key: LevelFilter; label: string; count: number }[] = [
    { key: 'all', label: t('serverConsole.logFilterAll', '全部'), count: counts.all },
    { key: 'error', label: t('serverConsole.logFilterError', '错误'), count: counts.error },
    { key: 'warn', label: t('serverConsole.logFilterWarn', '警告'), count: counts.warn },
    { key: 'info', label: t('serverConsole.logFilterInfo', '信息'), count: counts.info },
  ]

  return (
    <Card data-testid="overview-latest-logs" className="min-w-0 gap-0 overflow-hidden py-0">
      <div className="flex items-center justify-between gap-2 border-b px-3 py-2">
        <h2 className="flex items-center gap-1.5 text-xs font-semibold">
          <FileText className="size-3.5" />
          {title}
          <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] font-normal text-muted-foreground">
            {rows.length}{rows.length !== sorted.length ? `/${sorted.length}` : ''}
          </span>
        </h2>
        {onHoursChange && (
          <div role="group" aria-label={t('opsDetail.logWindow')} className="ml-auto flex items-center gap-0.5">
            {([1, 24] as const).map(h => (
              <Button key={h} size="xs" variant={hours === h ? 'secondary' : 'ghost'}
                aria-pressed={hours === h} onClick={() => onHoursChange(h)}>{h}h</Button>
            ))}
          </div>
        )}
        {openLogs}
      </div>

      <div className="flex flex-wrap items-center gap-2 border-b bg-muted/20 px-3 py-1.5">
        {onHoursChange && <span className="w-full text-[11px] text-muted-foreground">{t('opsDetail.logScope', { hours })}</span>}
        <div className="relative min-w-[140px] flex-1">
          <Search aria-hidden className="pointer-events-none absolute left-2 top-1/2 size-3 -translate-y-1/2 text-muted-foreground" />
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder={t('serverConsole.logSearchPlaceholder', '搜索最近日志…')}
            aria-label={t('serverConsole.logSearchLabel', '搜索最近日志')}
            className="h-6 w-full rounded-md border border-border/70 bg-background pl-7 pr-2 text-[11px] outline-none transition-colors placeholder:text-muted-foreground/70 focus-visible:border-primary focus-visible:ring-1 focus-visible:ring-primary/30"
          />
        </div>
        <div role="group" aria-label={t('serverConsole.logLevelFilter', '日志级别')} className="flex shrink-0 items-center gap-0.5">
          {filters.map((item) => (
            <button
              key={item.key}
              type="button"
              aria-pressed={level === item.key}
              data-testid={`overview-log-filter-${item.key}`}
              onClick={() => setLevel(item.key)}
              className={cn(
                'inline-flex h-6 items-center gap-1 rounded px-1.5 text-[10px] transition-colors',
                level === item.key
                  ? 'bg-primary/12 font-medium text-primary'
                  : 'text-muted-foreground hover:bg-muted hover:text-foreground',
              )}
            >
              {item.label}
              <span className="font-mono text-[9px] opacity-70">{item.count}</span>
            </button>
          ))}
        </div>
      </div>

      {isIncomplete && !isError && <p role="note" className="border-b bg-muted/10 px-3 py-1 text-[10px] text-muted-foreground">{t('serverConsole.overviewLogsIncomplete', { defaultValue: '最近一小时快照，覆盖尚未确认；更多信息请查看日志页。' })}</p>}
      {isError && <p role="alert" className="border-b bg-status-warning/10 px-3 py-1 text-[10px] text-status-warning">{t('serverConsole.overviewLogsFailed', { defaultValue: '暂时无法读取最近日志，可前往日志页查看。' })}</p>}
      {isLoading && <p role="status" className="px-3 py-2 text-[11px] text-muted-foreground">{t('common.loading')}</p>}

      <div role="region" aria-label={title} tabIndex={0} className={cn(
        'min-w-0 overflow-y-auto text-[11px] focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/30',
        rows.length > 0 ? 'h-[300px] sm:h-[360px]' : 'py-3 text-center',
      )}>
        {rows.length > 0 && (
          <div aria-hidden className="grid grid-cols-[auto_auto_minmax(0,1fr)_auto] gap-x-2 border-b bg-muted/10 px-3 py-1 font-mono text-[10px] text-muted-foreground/70">
            <span>{t('serverConsole.logColumnTime', '时间')}</span>
            <span>{t('serverConsole.logColumnLevel', '级别')}</span>
            <span>{t('serverConsole.logColumnMessage', '内容')}</span>
            <span className="w-4" />
          </div>
        )}
        {rows.length === 0 && !isLoading && !isError && (
          <p className="px-3 py-2 text-muted-foreground">
            {sorted.length > 0 ? t('serverConsole.logFilterEmpty', '没有匹配的日志') : onHoursChange ? t('opsDetail.noLogs', { hours }) : t('serverConsole.noLogs')}
          </p>
        )}
        <ol className="divide-y divide-border/35 font-mono">
          {rows.map((log, index) => {
            const key = `${log.id}-${index}`
            const isErrorLevel = log.level === 'error'
            const isWarnLevel = log.level === 'warn'
            return (
              <li
                key={key}
                data-testid="overview-log-line"
                className="group grid grid-cols-[auto_auto_minmax(0,1fr)_auto] items-start gap-x-2 px-3 py-1 text-[11px] leading-4 hover:bg-muted/40"
              >
                <time dateTime={Number.isFinite(Date.parse(log.time)) ? log.time : undefined} className="whitespace-nowrap text-muted-foreground/80">{formatClock(log.time)}</time>
                <span className={cn(
                  'w-[42px] truncate text-[10px] font-semibold leading-4',
                  isErrorLevel ? 'text-status-danger' : isWarnLevel ? 'text-status-warning' : 'text-muted-foreground/80',
                )}>
                  {log.level.toUpperCase()}
                </span>
                <span className="min-w-0 whitespace-pre-wrap break-words text-foreground/90">{log.message}</span>
                <button
                  type="button"
                  aria-label={t('serverConsole.logCopyLine', '复制此条日志')}
                  title={t('common.copy')}
                  onClick={() => void copyLog(log, key)}
                  className="grid size-4 shrink-0 place-items-center rounded text-muted-foreground opacity-0 transition-opacity hover:bg-muted hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100"
                >
                  {copiedId === key ? <Check className="size-3 text-status-success" /> : <Copy className="size-3" />}
                </button>
              </li>
            )
          })}
        </ol>
      </div>
    </Card>
  )
}

function timestamp(time: string): number {
  const parsed = Date.parse(time)
  return Number.isFinite(parsed) ? parsed : 0
}

function formatClock(time: string): string {
  const ts = timestamp(time)
  if (ts === 0) return '—'
  return new Date(ts).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
}
