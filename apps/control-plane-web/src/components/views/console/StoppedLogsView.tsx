import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { usePhoneScreen } from '@/lib/hooks/use-narrow-workspace'
import { Copy, History } from 'lucide-react'
import { copyToClipboard } from '@/lib/shared/clipboard'
import type { LogEntry } from '@/lib/console/console-log-types'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'

export interface StoppedLogsViewProps {
  instanceId: number
  status: string
  /** 日志条目（应用侧取数；后端按时间倒序返回，这里自行正序展示）。 */
  entries?: LogEntry[]
  isLoading?: boolean
  /**
   * 加载失败时的错误文案 key；null/undefined 表示未失败。
   *
   * 为何由容器算：失败要区分 403 无权限 / 超时 / 一般加载失败，而状态码只有取数层看得到。
   * 本视图不触达 api，所以只接一个已算好的 key。
   */
  errorKey?: string | null
  /** 结果不完整或联邦未就绪时的可见说明；不等同于请求失败，仍可展示已取到的行。 */
  noticeKey?: string | null
  /** 重试回调（失败态展示重试按钮）；缺省时不渲染按钮。 */
  onRetry?: () => void
  /** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
  onNotify?: (kind: 'success' | 'error', message: string) => void
  /** 渲染「完整历史」链接（应用侧接路由；缺省时不渲染该入口）。 */
  renderLink?: (args: { to: string; className?: string; children: ReactNode }) => ReactNode
}

/** 
 * 停机/未运行实例的历史日志回放：从 DB 拉该实例最近日志只读展示，替代空白「实例未运行」占位。
 * 令关服过程/崩溃现场在停机态仍可见（DB 持久，重连/切页签/刷新不丢），并链到完整历史（搜索/时间筛选/导出）。
 *
 *补复制按钮：这里正是「服务器起不来，把关服/崩溃日志发给别人看」的现场，
 * 而原先只能鼠标拖选——300 行日志靠拖选是最难受的场景之一。
 *
 * 取数与路由由 props 注入：本视图不触达 api / 路由。
 */
export function StoppedLogsView({
  instanceId,
  status,
  entries: rawEntries,
  isLoading,
  errorKey,
  noticeKey,
  onRetry,
  onNotify,
  renderLink,
}: StoppedLogsViewProps) {
  const { t } = useTranslation()
  const notify = (kind: 'success' | 'error', message: string) => onNotify?.(kind, message)
  // 后端按 time DESC 返回（最新在前）；正序展示（旧→新）贴近终端，最新在底部。
  const entries = rawEntries ? rawEntries.slice().reverse() : []
  const bodyRef = useRef<HTMLDivElement>(null)
  const follow = useRef(true)
  const phone = usePhoneScreen()
  useLayoutEffect(() => {
    follow.current = true
  }, [instanceId])
  useLayoutEffect(() => {
    const body = bodyRef.current
    if (!body) return
    // 展开指标、改变窗口高度或横竖屏切换后，只有本来就在看末行的用户才跟随。
    const revealLatest = () => {
      if (follow.current && body.clientHeight > 0) body.scrollTop = body.scrollHeight
    }
    revealLatest()
    const observer = new ResizeObserver(revealLatest)
    observer.observe(body)
    return () => observer.disconnect()
  }, [instanceId, entries.length])

  // 复制走统一入口（含 HTTP 非安全上下文的 execCommand 兜底），成功/失败都给回执。
  const copyAll = async () => {
    if (entries.length === 0) {
      notify('error', t('instanceDetail.consoleCopyNothing'))
      return
    }
    const ok = await copyToClipboard(entries.map((entry) => entry.message).join('\n'))
    notify(ok ? 'success' : 'error', ok ? t('common.copied') : t('common.copyFailed'))
  }

  return (
    // h-full：起本视图与命令栏同处一个 flex 列中，不撑满就会在自己下方留一大片空白。
    <div
      data-testid="stopped-logs-view"
      className="flex h-full min-h-0 flex-col rounded-lg bg-[var(--terminal-bg)] text-[var(--terminal-fg)]"
    >
      <div className="flex items-center justify-between gap-2 border-b border-[var(--terminal-border)] px-3 py-1.5 text-xs">
        <span className="truncate text-[var(--terminal-fg)]" title={t('instanceDetail.stoppedShowingHistory', { status })}>
          {phone ? t('instanceOps.history') : t('instanceDetail.stoppedShowingHistory', { status })}
        </span>
        <div className="flex shrink-0 items-center gap-3">
          <Button
            type="button"
            variant="invisible"
            size="auto"
            onClick={() => void copyAll()}
            className="flex items-center gap-1 text-xs font-normal text-[var(--terminal-muted)] hover:text-[var(--terminal-fg-strong)]"
          >
            <Copy className="size-3" />
            {t('instanceDetail.consoleCopyLogs')}
          </Button>
          {renderLink?.({
            to: `/logs?instanceId=${instanceId}`,
            className: 'text-[var(--terminal-accent)] hover:underline',
            children: t('instanceDetail.viewFullHistory'),
          })}
        </div>
      </div>
      {/* 失败横幅：既包括「无行可展示」也包括「有旧行但本次未刷新」。
          后者不能直接报错（旧行还有用），也不能拿旧行充新——必须明确说“本次未刷新”。 */}
      {errorKey && (
        <div role="alert" className="flex items-center justify-between gap-2 border-b border-[var(--terminal-border)] px-3 py-2 text-xs text-[var(--terminal-warning)]">
          <span>
            {t(errorKey)}
            {entries.length > 0 && ` · ${t('instanceDetail.historyStale')}`}
          </span>
          {onRetry && (
            <button type="button" className="shrink-0 underline" onClick={onRetry}>
              {t('logsFederation.action.retry')}
            </button>
          )}
        </div>
      )}
      {!errorKey && noticeKey && (
        <div role="status" className="border-b border-[var(--terminal-border)] px-3 py-2 text-xs text-[var(--terminal-warning)]">
          {t(noticeKey)}
        </div>
      )}
      <div ref={bodyRef} data-testid="stopped-logs-body"
        className="min-h-0 flex-1 overflow-auto overscroll-contain p-2 font-mono text-xs leading-relaxed text-[var(--terminal-fg)]"
        onScroll={({ currentTarget: body }) => {
          if (body.clientHeight > 0) follow.current = body.scrollHeight - body.scrollTop - body.clientHeight <= 2
        }}
      >
        {isLoading ? (
          <p className="text-[var(--terminal-subtle)]">{t('common.loading')}</p>
        ) : errorKey && entries.length === 0 ? (
          <p className="text-[var(--terminal-subtle)]">{t('instanceDetail.historyNotLoaded')}</p>
        ) : entries.length === 0 ? (
          // 空态居中卡片：原先一行灰字吊在左上角， pane 大半空白显得像坏了。
          <div className="flex h-full flex-col items-center justify-center gap-2 text-center">
            <div className="grid size-10 place-items-center rounded-full bg-[var(--terminal-hover)] text-[var(--terminal-subtle)]">
              <History className="size-4.5" />
            </div>
            <p className="max-w-72 text-xs leading-relaxed text-[var(--terminal-subtle)]">{t('instanceDetail.noHistoryLogs')}</p>
          </div>
        ) : (
          entries.map((e, index) => (
            <div
              // 联邦旧版本可能只返回 event_id/event_time_utc，接线层会原样保留未知字段。
              // 仍要给每一行稳定的兜底 key，避免停机日志回放在兼容响应上触发 React key 警告。
              key={e.id ?? `${e.time ?? 'unknown'}:${e.message}:${index}`}
              className={cn(
                'whitespace-pre-wrap break-all',
                e.level === 'error' && 'text-[var(--terminal-error)]',
                e.level === 'warn' && 'text-[var(--terminal-warning)]',
              )}
            >
              {e.message}
            </div>
          ))
        )}
      </div>
    </div>
  )
}
