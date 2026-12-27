import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertTriangle, Copy } from 'lucide-react'

import { copyToClipboard } from '@/lib/shared/clipboard'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'

/** 一条近期日志（结构化子集）。 */
export interface ActivityLogEntry {
  id: number
  level: string
  message: string
  time: string
}

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type ActivityNotice = (kind: 'success' | 'error', message: string) => void

export interface InstanceActivityFeedProps {
  /** 近期实例日志（新的在前）。 */
  logs: ActivityLogEntry[]
  /** 当前关注事项（buildWatchItems 产出，空数组即一切正常）。 */
  watchItems: string[]
  /** 运行时长（秒），用于「运行状态正常」行的持续时间。 */
  uptimeSeconds?: number
  /** 时间线中最多展示的事件条数，避免概览右栏被日志无限拉长。 */
  maxLogs?: number
  /** 
   * 崩溃现场区块（外壳渲染——它自带快照/趋势取数，只有接线层持有）。
   * 包内不自行实例化。
   */
  crashDiagnostics?: ReactNode
  /** 提示通道。 */
  notify: ActivityNotice
}

/** 
 * 动态与告警：把「当前关注 / 崩溃诊断 / 近期事件」合成一条紧凑时间线。
 *
 * 高度随内容自然撑开，由页签外层统一滚动；本组件内部不再制造第二层滚动裁切。
 * 信息密度：顶部汇总运行态与计数，关注/崩溃/事件各占紧凑段，事件最多展示 maxLogs 条。
 */
export default function InstanceActivityFeed({
  logs,
  watchItems,
  uptimeSeconds,
  maxLogs = 12,
  crashDiagnostics,
  notify,
}: InstanceActivityFeedProps) {
  const { t } = useTranslation()

  const sortedLogs = [...logs]
    .sort((a, b) => timestamp(b.time) - timestamp(a.time))
    .slice(0, maxLogs)
  const errorCount = sortedLogs.filter((log) => log.level === 'error').length
  const warnCount = sortedLogs.filter((log) => log.level === 'warn').length

  const copyLine = async (text: string) => {
    const ok = await copyToClipboard(text)
    // 复制成功/失败都给回执：静默 void 掉返回值会让用户以为「点了没反应」。
    if (ok) notify('success', t('common.copied'))
    else notify('error', t('common.copyFailed'))
  }

  return (
    <div data-testid="instance-activity-feed" className="flex min-w-0 flex-col">
      {/* 顶部汇总：状态 + 运行时长 + 关注/事件计数，一眼掌握当前是否需要处理。 */}
      <div className={cn(
        'flex flex-wrap items-center gap-x-2 gap-y-1 border-b px-3 py-2 text-[11px]',
        watchItems.length > 0 ? 'bg-status-warning/8' : 'bg-status-success/6',
      )}>
        <span className={cn(
          'inline-flex items-center gap-1.5 font-medium',
          watchItems.length > 0 ? 'text-status-warning' : 'text-status-success',
        )}>
          <span aria-hidden className={cn('size-1.5 rounded-full', watchItems.length > 0 ? 'bg-status-warning' : 'bg-status-success')} />
          {watchItems.length > 0
            ? t('serverConsole.activityAttentionCount', '当前关注 {{count}} 项', { count: watchItems.length })
            : t('serverConsole.healthyNow')}
        </span>
        {uptimeSeconds ? (
          <span className="rounded-full bg-background/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
            {t('serverConsole.healthyFor', { duration: formatDuration(uptimeSeconds) })}
          </span>
        ) : null}
        <span className="ml-auto flex items-center gap-1.5 text-[10px] text-muted-foreground">
          {errorCount > 0 && <span className="text-status-danger">{t('serverConsole.activityErrorCount', '错误 {{count}}', { count: errorCount })}</span>}
          {warnCount > 0 && <span className="text-status-warning">{t('serverConsole.activityWarnCount', '警告 {{count}}', { count: warnCount })}</span>}
          <span>{t('serverConsole.activityEventCount', '事件 {{count}}', { count: sortedLogs.length })}</span>
        </span>
      </div>

      {/* 当前关注：逐条可复制，便于贴到排障群。 */}
      {watchItems.length > 0 && (
        <section aria-label={t('serverConsole.activityAttention', '当前关注')} className="border-b">
          <SectionHeading title={t('serverConsole.activityAttention', '当前关注')} count={watchItems.length} tone="warning" />
          {watchItems.map((item) => (
            <FeedRow
              key={item}
              tone="warning"
              text={item}
              icon={<AlertTriangle className="mt-0.5 size-3.5 shrink-0 text-status-warning" />}
              onCopy={() => copyLine(item)}
            />
          ))}
        </section>
      )}

      {/* 崩溃现场：有快照则成段可展开，无则一行灰字（组件自带空态与标题）。 */}
      {crashDiagnostics && <div className="border-b last:border-b-0">{crashDiagnostics}</div>}

      {/* 近期事件：紧凑时间线，按时间倒序，展示 warn/error 计数。 */}
      <section aria-label={t('serverConsole.activityRecentEvents', '近期事件')}>
        <SectionHeading
          title={t('serverConsole.activityRecentEvents', '近期事件')}
          count={sortedLogs.length}
          hint={sortedLogs.length >= maxLogs
            ? t('serverConsole.activityEventsLatest', '最近 {{count}} 条', { count: sortedLogs.length })
            : undefined}
        />
        {sortedLogs.length === 0 ? (
          <p className="px-3 py-2 text-[11px] text-muted-foreground">{t('serverConsole.activityNoEvents', '暂无异常事件')}</p>
        ) : sortedLogs.map((log) => (
          <FeedRow
            key={log.id}
            tone={log.level === 'error' ? 'danger' : log.level === 'warn' ? 'warning' : 'info'}
            text={log.message}
            meta={formatTime(log.time)}
            onCopy={() => copyLine(`${new Date(log.time).toLocaleString()} [${log.level.toUpperCase()}] ${log.message}`)}
          />
        ))}
      </section>
    </div>
  )
}

function SectionHeading({ title, count, hint, tone }: { title: string; count?: number; hint?: string; tone?: 'warning' }) {
  return (
    <div className="flex items-center gap-1.5 px-3 pb-1 pt-2 text-[10px] font-medium uppercase tracking-wider text-muted-foreground/80">
      <span className={cn(tone === 'warning' && 'text-status-warning')}>{title}</span>
      {typeof count === 'number' && (
        <span className="rounded bg-muted px-1 font-mono text-[9px] normal-case tracking-normal text-muted-foreground">{count}</span>
      )}
      {hint && <span className="ml-auto normal-case tracking-normal text-[10px] font-normal text-muted-foreground/70">{hint}</span>}
    </div>
  )
}

function FeedRow({
  tone,
  text,
  meta,
  icon,
  onCopy,
}: {
  tone: 'success' | 'info' | 'warning' | 'danger'
  text: string
  meta?: string
  icon?: ReactNode
  onCopy?: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className="group flex items-start gap-2 border-t border-border/40 px-3 py-1 first:border-t-0 hover:bg-muted/50">
      {icon ?? (
        <span
          aria-hidden
          className={cn(
            'mt-1.5 size-1.5 shrink-0 rounded-full',
            tone === 'success' && 'bg-status-success',
            tone === 'info' && 'bg-status-info',
            tone === 'warning' && 'bg-status-warning',
            tone === 'danger' && 'bg-status-danger',
          )}
        />
      )}
      <p className="min-w-0 flex-1 whitespace-pre-wrap break-words text-[11px] leading-4 text-foreground/90">{text}</p>
      {meta && <span className="mt-0.5 shrink-0 whitespace-nowrap font-mono text-[10px] text-muted-foreground/80">{meta}</span>}
      {onCopy && (
        <Button
          type="button"
          variant="invisible"
          size="auto"
          onClick={onCopy}
          title={t('common.copy')}
          aria-label={t('common.copy')}
          className="mt-0.5 shrink-0 rounded-sm p-0.5 text-muted-foreground opacity-0 transition-opacity hover:bg-muted hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100"
        >
          <Copy className="size-3" />
        </Button>
      )}
    </div>
  )
}

function timestamp(time: string): number {
  const parsed = Date.parse(time)
  return Number.isFinite(parsed) ? parsed : 0
}

function formatTime(time: string): string {
  const ts = timestamp(time)
  return ts === 0 ? '—' : new Date(ts).toLocaleTimeString()
}

/** 持续时长人性化：Xd Yh / Xh Ym / Xm。 */
function formatDuration(sec: number): string {
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}
