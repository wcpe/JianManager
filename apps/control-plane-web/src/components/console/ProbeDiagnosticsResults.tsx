import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@jianmanager/ui/components/badge'
import { Button } from '@jianmanager/ui/components/button'
import type { ProbeDetails, ProbeReply } from '@/api/probeDiagnostics'
import {
  cpuSharePercent,
  formatCpuMillis,
  formatPercent,
  sortThreadsByCpu,
  splitHighlight,
  summarizeEvidence,
  summarizeThreads,
  type ProbePacket,
  type ProbeThread,
} from '@/lib/metrics/probe-diagnostics-view'

type ProbeSuccess = Extract<ProbeReply<ProbeDetails>, { available: true }>

interface ResultsProps {
  reply: ProbeSuccess
  inspect: (threadId: number) => void
  next: (offset: number) => void
  onBack?: () => void
  highlight?: string
}

/** 线程状态语义色：RUNNABLE 绿 / BLOCKED 危险红 / TIMED_WAITING 蓝 / 其余中性。 */
function threadStateClass(state: string): string {
  switch (state) {
    case 'RUNNABLE':
      return 'border-status-success/30 bg-status-success/10 text-status-success'
    case 'BLOCKED':
      return 'border-status-danger/30 bg-status-danger/10 text-status-danger'
    case 'TIMED_WAITING':
      return 'border-status-info/30 bg-status-info/10 text-status-info'
    default:
      return ''
  }
}

function clampPercent(value: number): number {
  if (!Number.isFinite(value)) return 0
  return Math.max(0, Math.min(100, value))
}

function ShareBar({ label, percent }: { label: string; percent: number | null }) {
  if (percent == null) return null
  const width = clampPercent(percent)
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(width)}
      className="h-1.5 min-w-0 overflow-hidden rounded-full bg-muted"
    >
      <div className="h-full rounded-full bg-primary" style={{ width: `${width}%` }} />
    </div>
  )
}

function StackFrames({ frames }: { frames: string[] }) {
  const { t } = useTranslation()
  if (frames.length === 0) return <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.emptyStack')}</p>
  return (
    <ol data-testid="probe-thread-stack" className="list-inside list-decimal space-y-1 rounded-md bg-muted/40 p-2.5 font-mono text-[11px] leading-5">
      {frames.map((frame, index) => (
        <li key={index} className="break-all whitespace-pre-wrap [overflow-wrap:anywhere]">{frame}</li>
      ))}
    </ol>
  )
}

function ThreadSummaryCard({ threads }: { threads: ProbeThread[] }) {
  const { t } = useTranslation()
  const summary = summarizeThreads(threads)
  const missing = t('chart.missingData')
  return (
    <section data-testid="probe-thread-summary" className="min-w-0 space-y-2 rounded-md border border-border/60 bg-muted/20 p-2.5">
      <h4 className="text-xs font-semibold text-muted-foreground">{t('metrics.diagnostics.threadSummary')}</h4>
      <dl className="grid min-w-0 grid-cols-2 gap-2">
        <div className="min-w-0 rounded-md bg-background/70 p-2">
          <dt className="text-[11px] text-muted-foreground">{t('metrics.diagnostics.threadCount')}</dt>
          <dd className="mt-0.5 text-sm font-semibold tabular-nums" data-testid="probe-thread-count">{summary.count}</dd>
        </div>
        <div className="min-w-0 rounded-md bg-background/70 p-2">
          <dt className="text-[11px] text-muted-foreground">{t('metrics.diagnostics.cpuTotal')}</dt>
          <dd className="mt-0.5 break-words text-sm font-semibold tabular-nums" data-testid="probe-thread-cpu-total">
            {summary.cpuKnown ? formatCpuMillis(summary.cpuTotalNanos) : missing}
          </dd>
        </div>
      </dl>
      {summary.states.length > 0 && (
        <div className="min-w-0 space-y-1">
          <p className="text-[11px] text-muted-foreground">{t('metrics.diagnostics.stateDistribution')}</p>
          <div className="flex min-w-0 flex-wrap gap-1.5">
            {summary.states.map(({ state, count }) => (
              <Badge key={state} variant="outline" className={`max-w-full gap-1 whitespace-normal break-words px-1.5 py-0 text-[10px] font-normal ${threadStateClass(state)}`}>
                <span>{state || missing}</span>
                <span className="font-semibold tabular-nums">{count}</span>
              </Badge>
            ))}
          </div>
        </div>
      )}
    </section>
  )
}

function ThreadCard({ thread, totalNanos, inspect }: { thread: ProbeThread; totalNanos: number; inspect: (threadId: number) => void }) {
  const { t } = useTranslation()
  const missing = t('chart.missingData')
  const share = cpuSharePercent(thread.cpuTimeNanos, totalNanos)
  const cpu = thread.cpuTimeNanos == null ? missing : formatCpuMillis(thread.cpuTimeNanos)
  return (
    <article
      data-testid={`probe-thread-row-${thread.id}`}
      className="min-w-0 space-y-2 rounded-md border border-border/60 bg-background p-2.5"
    >
      <div className="flex min-w-0 flex-wrap items-start gap-2">
        <div className="min-w-0 flex-1 basis-36">
          <h5 className="break-words text-sm font-medium [overflow-wrap:anywhere]">{thread.name}</h5>
          <div className="mt-1 flex min-w-0 flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
            <Badge variant="outline" className={`max-w-full whitespace-normal break-words px-1.5 py-0 text-[10px] ${threadStateClass(thread.state)}`}>
              {thread.state || missing}
            </Badge>
            <span className="font-mono tabular-nums">{cpu}</span>
          </div>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="min-h-10 max-w-full shrink-0 whitespace-normal sm:min-h-0"
          data-testid="probe-thread-detail"
          aria-label={t('metrics.diagnostics.inspect', { name: thread.name })}
          onClick={() => inspect(thread.id)}
        >
          {t('metrics.diagnostics.detail')}
        </Button>
      </div>
      <div className="min-w-0 space-y-1">
        <div className="flex flex-wrap items-center justify-between gap-1 text-[11px] text-muted-foreground">
          <span>{t('metrics.diagnostics.cpuShare')}</span>
          <span className="font-mono tabular-nums">{share == null ? missing : formatPercent(share)}</span>
        </div>
        <ShareBar label={`${t('metrics.diagnostics.cpuShare')} ${thread.name}`} percent={share} />
      </div>
      {thread.stack.length > 0 && <StackFrames frames={thread.stack} />}
    </article>
  )
}

function ThreadDetails({ data, inspect, onBack }: {
  data: Extract<ProbeDetails, { category: 'threads' }>
  inspect: (threadId: number) => void
  onBack?: () => void
}) {
  const { t } = useTranslation()
  const missing = t('chart.missingData')
  const sorted = sortThreadsByCpu(data.threads)
  const summary = summarizeThreads(sorted)

  if (data.mode === 'dump') {
    const row = data.threads[0]
    return (
      <div data-testid="probe-thread-detail-view" className="min-w-0 space-y-3">
        {onBack && (
          <Button type="button" variant="outline" size="sm" className="min-h-10 whitespace-normal sm:min-h-0" data-testid="probe-thread-back" onClick={onBack}>
            {t('metrics.diagnostics.backToList')}
          </Button>
        )}
        {!row ? (
          <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.threadGone')}</p>
        ) : (
          <div className="min-w-0 space-y-3 rounded-md border border-border/60 bg-background p-3">
            <div className="min-w-0 space-y-1">
              <h4 className="break-words text-sm font-semibold [overflow-wrap:anywhere]">{row.name}</h4>
              <div className="flex min-w-0 flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
                <Badge variant="outline" className={`max-w-full whitespace-normal break-words px-1.5 py-0 text-[10px] ${threadStateClass(row.state)}`}>
                  {row.state || missing}
                </Badge>
                <span className="font-mono">{t('metrics.diagnostics.threadId')} #{row.id}</span>
                <span className="font-mono tabular-nums">{row.cpuTimeNanos == null ? missing : formatCpuMillis(row.cpuTimeNanos)}</span>
              </div>
            </div>
            <section className="min-w-0 space-y-1.5">
              <h5 className="text-xs font-semibold text-muted-foreground">
                {t('metrics.diagnostics.stackFrames')} · {row.stack.length}
              </h5>
              <StackFrames frames={row.stack} />
            </section>
          </div>
        )}
      </div>
    )
  }

  if (data.mode === 'deadlocks' && sorted.length === 0) {
    return (
      <div role="status" data-testid="probe-thread-no-deadlock" className="rounded-md border border-status-success/40 bg-status-success/10 p-3 text-sm font-medium text-status-success">
        {t('metrics.diagnostics.noDeadlock')}
      </div>
    )
  }

  if (data.mode === 'deadlocks') {
    return (
      <div className="min-w-0 space-y-3">
        <div role="alert" data-testid="probe-deadlock-alert" className="rounded-md border border-status-warning/40 bg-status-warning/10 p-3 text-status-warning">
          <p className="text-sm font-semibold">{t('metrics.diagnostics.deadlockFound')}</p>
          <p className="mt-1 text-xs">{t('metrics.diagnostics.deadlockThreads')}: <span className="font-semibold tabular-nums">{sorted.length}</span></p>
        </div>
        <ThreadSummaryCard threads={sorted} />
        <div data-testid="probe-deadlock-list" className="min-w-0 space-y-2">
          {sorted.map((thread) => (
            <ThreadCard key={thread.id} thread={thread} totalNanos={summary.cpuTotalNanos} inspect={inspect} />
          ))}
        </div>
      </div>
    )
  }

  return (
    <div className="min-w-0 space-y-3">
      <ThreadSummaryCard threads={sorted} />
      {sorted.length === 0 ? (
        <p className="py-2 text-sm text-muted-foreground">{t('metrics.diagnostics.empty')}</p>
      ) : (
        <div data-testid="probe-thread-list" className="min-w-0 space-y-2">
          {sorted.map((thread) => (
            <ThreadCard key={thread.id} thread={thread} totalNanos={summary.cpuTotalNanos} inspect={inspect} />
          ))}
        </div>
      )}
    </div>
  )
}

function StatCard({ label, value, meter }: { label: string; value: ReactNode; meter?: { value: number; max: number } }) {
  const width = meter ? clampPercent((meter.value / meter.max) * 100) : null
  return (
    <div className="min-w-0 rounded-md border border-border/60 bg-background p-2.5">
      <dt className="text-[11px] text-muted-foreground">{label}</dt>
      <dd className="mt-0.5 break-words text-sm font-semibold tabular-nums">{value}</dd>
      {meter && width != null && (
        <div
          role="progressbar"
          aria-label={label}
          aria-valuemin={0}
          aria-valuemax={meter.max}
          aria-valuenow={Math.max(0, Math.min(meter.max, meter.value))}
          className="mt-2 h-1.5 min-w-0 overflow-hidden rounded-full bg-muted"
        >
          <div className="h-full rounded-full bg-primary" style={{ width: `${width}%` }} />
        </div>
      )}
    </div>
  )
}

function PlayerDetails({ data }: { data: Extract<ProbeDetails, { category: 'player' }> }) {
  const { t } = useTranslation()
  const missing = t('chart.missingData')
  if (!data.online) {
    return (
      <div data-testid="probe-player-summary" className="min-w-0 space-y-2">
        <h4 className="text-xs font-semibold text-muted-foreground">{t('metrics.diagnostics.playerSummary')}</h4>
        <p className="rounded-md border border-dashed border-border/70 bg-muted/15 p-3 text-sm text-muted-foreground">{t('metrics.diagnostics.offline')}</p>
      </div>
    )
  }
  const mode = ['SURVIVAL', 'CREATIVE', 'ADVENTURE', 'SPECTATOR'].find((item) => item === data.gameMode.toUpperCase())
  return (
    <div data-testid="probe-player-summary" className="min-w-0 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="text-xs font-semibold text-muted-foreground">{t('metrics.diagnostics.playerSummary')}</h4>
        <Badge variant="secondary" className="px-2 py-0 text-[11px]">{t('metrics.diagnostics.online')}</Badge>
      </div>
      <dl className="grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-3">
        <StatCard label={t('metrics.diagnostics.ping')} value={data.ping == null ? missing : `${data.ping} ms`} />
        <StatCard
          label={t('metrics.diagnostics.health')}
          value={data.health == null ? missing : `${data.health} / 20`}
          meter={data.health == null ? undefined : { value: data.health, max: 20 }}
        />
        <StatCard
          label={t('metrics.diagnostics.food')}
          value={data.foodLevel == null ? missing : `${data.foodLevel} / 20`}
          meter={data.foodLevel == null ? undefined : { value: data.foodLevel, max: 20 }}
        />
        <StatCard label={t('metrics.diagnostics.xp')} value={data.xpLevel == null ? missing : String(data.xpLevel)} />
        <StatCard label={t('metrics.diagnostics.gameMode')} value={mode ? t(`metrics.diagnostics.${mode}`) : missing} />
        <StatCard label={t('metrics.diagnostics.inventory')} value={data.inventoryCount == null ? missing : String(data.inventoryCount)} />
      </dl>
    </div>
  )
}

function HighlightedText({ text, query }: { text: string; query: string }) {
  const { t } = useTranslation()
  if (text === '[REDACTED]') return <span>{t('metrics.diagnostics.redacted')}</span>
  if (!query.trim()) return <span>{text}</span>
  return (
    <>
      {splitHighlight(text, query).map((segment, index) => segment.match ? (
        <mark key={index} data-testid="probe-log-highlight" className="rounded-sm bg-primary/20 px-0.5 text-foreground">
          {segment.text}
        </mark>
      ) : (
        <span key={index}>{segment.text}</span>
      ))}
    </>
  )
}

function LogDetails({ data, next, highlight }: {
  data: Extract<ProbeDetails, { category: 'logs' }>
  next: (offset: number) => void
  highlight: string
}) {
  const { t } = useTranslation()
  const missing = t('chart.missingData')
  const { nextOffset, lineNumbersExact } = data
  return (
    <div className="min-w-0 space-y-2.5">
      <section data-testid="probe-log-summary" className="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2 rounded-md border border-border/60 bg-muted/20 p-2.5">
        <h4 className="text-xs font-semibold text-muted-foreground">{t('metrics.diagnostics.logSummary')}</h4>
        <div className="min-w-0 text-xs">
          <span className="text-muted-foreground">{t('metrics.diagnostics.lineCount')} </span>
          <span className="font-semibold tabular-nums" data-testid="probe-log-line-count">{data.lines.length}</span>
        </div>
        <Badge variant={lineNumbersExact ? 'secondary' : 'outline'} className="px-1.5 py-0 text-[10px]">
          {lineNumbersExact ? t('metrics.diagnostics.exactLines') : t('metrics.diagnostics.approxLines')}
        </Badge>
      </section>
      {data.lines.length === 0 ? (
        <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.empty')}</p>
      ) : (
        <div data-testid="probe-log-lines" className="min-w-0 space-y-1.5">
          {data.lines.map((line, index) => (
            <article key={index} data-testid="probe-log-line" className="min-w-0 space-y-1 rounded-md border border-border/60 bg-background p-2.5">
              <div className="flex min-w-0 flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                {line.lineNumber != null ? (
                  <>
                    <span>{t('metrics.diagnostics.line')}</span>
                    <span className="font-mono tabular-nums">{lineNumbersExact ? `${line.lineNumber}` : `≈ ${line.lineNumber}`}</span>
                  </>
                ) : line.offset != null ? (
                  <>
                    <span>{t('metrics.diagnostics.offset')}</span>
                    <span className="font-mono tabular-nums">{line.offset}</span>
                  </>
                ) : <span>{missing}</span>}
              </div>
              <div className="min-w-0 whitespace-pre-wrap break-words font-mono text-xs leading-5 [overflow-wrap:anywhere]">
                <HighlightedText text={line.text} query={highlight} />
              </div>
            </article>
          ))}
        </div>
      )}
      {nextOffset != null && (
        <Button type="button" variant="outline" size="sm" className="min-h-10 whitespace-normal sm:min-h-0" data-testid="probe-log-next" onClick={() => next(nextOffset)}>
          {t('metrics.diagnostics.next')}
        </Button>
      )}
    </div>
  )
}

function PacketRow({ record, language }: { record: ProbePacket; language: string }) {
  const { t } = useTranslation()
  return (
    <article data-testid="probe-evidence-record" className="grid min-w-0 grid-cols-2 gap-2 rounded-md border border-border/60 bg-background p-2.5 text-xs sm:grid-cols-4">
      <div className="min-w-0">
        <span className="block text-[10px] text-muted-foreground sm:hidden">{t('metrics.diagnostics.time')}</span>
        <span className="break-words [overflow-wrap:anywhere]">{new Date(record.capturedAtMs).toLocaleString(language)}</span>
      </div>
      <div className="min-w-0">
        <span className="block text-[10px] text-muted-foreground sm:hidden">{t('metrics.diagnostics.direction')}</span>
        <Badge variant={record.direction === 'INGRESS' ? 'secondary' : 'outline'} className="max-w-full whitespace-normal px-1.5 py-0 text-[10px]">
          {t(`metrics.diagnostics.${record.direction}`)}
        </Badge>
      </div>
      <div className="min-w-0">
        <span className="block text-[10px] text-muted-foreground sm:hidden">{t('metrics.diagnostics.packet')}</span>
        <span className="break-words font-mono [overflow-wrap:anywhere]">{record.packetType}</span>
      </div>
      <div className="min-w-0">
        <span className="block text-[10px] text-muted-foreground sm:hidden">{t('metrics.diagnostics.size')}</span>
        <span className="font-mono tabular-nums">{record.length} B</span>
      </div>
    </article>
  )
}

function EvidenceDetails({ data, truncated }: { data: Extract<ProbeDetails, { category: 'evidence' }>; truncated: boolean }) {
  const { t, i18n } = useTranslation()
  const summary = summarizeEvidence(data.records)
  return (
    <div className="min-w-0 space-y-3">
      <section data-testid="probe-evidence-summary" className="min-w-0 space-y-2 rounded-md border border-border/60 bg-muted/20 p-2.5">
        <h4 className="text-xs font-semibold text-muted-foreground">{t('metrics.diagnostics.evidenceSummary')}</h4>
        <dl className="grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-4">
          {[
            [t('metrics.diagnostics.recordCount'), summary.recordCount, 'probe-evidence-record-count'],
            [t('metrics.diagnostics.ingressCount'), summary.ingressCount, 'probe-evidence-ingress'],
            [t('metrics.diagnostics.egressCount'), summary.egressCount, 'probe-evidence-egress'],
            [t('metrics.diagnostics.totalBytes'), `${summary.totalBytes} B`, 'probe-evidence-total-bytes'],
          ].map(([label, value, testId]) => (
            <div key={String(label)} className="min-w-0 rounded-md bg-background/70 p-2">
              <dt className="text-[11px] text-muted-foreground">{label}</dt>
              <dd className="mt-0.5 break-words text-sm font-semibold tabular-nums" data-testid={String(testId)}>{value}</dd>
            </div>
          ))}
        </dl>
      </section>

      <section data-testid="probe-packet-breakdown" className="min-w-0 space-y-2">
        <h5 className="text-xs font-semibold text-muted-foreground">{t('metrics.diagnostics.packetBreakdown')}</h5>
        {summary.packets.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.noSummary')}</p>
        ) : (
          <ul className="min-w-0 space-y-1.5">
            {summary.packets.map((packet) => (
              <li key={packet.packetType} data-testid={`probe-packet-${packet.packetType}`} className="min-w-0 space-y-1.5 rounded-md border border-border/60 bg-background p-2.5">
                <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-1">
                  <span className="min-w-0 break-words font-mono text-xs font-medium [overflow-wrap:anywhere]">{packet.packetType}</span>
                  <span className="text-[11px] text-muted-foreground">
                    {t('metrics.diagnostics.count')} {packet.count} · {t('metrics.diagnostics.bytes')} {packet.bytes} B · {formatPercent(packet.share)}
                  </span>
                </div>
                <ShareBar label={`${t('metrics.diagnostics.share')} ${packet.packetType}`} percent={packet.share} />
              </li>
            ))}
          </ul>
        )}
      </section>

      {truncated && (
        <p data-testid="probe-evidence-more" className="rounded-md border border-status-warning/40 bg-status-warning/10 px-2.5 py-2 text-xs text-status-warning">
          {t('metrics.diagnostics.moreResults')}
        </p>
      )}

      <div data-testid="probe-evidence-records" className="min-w-0 space-y-1.5">
        {data.records.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.empty')}</p>
        ) : data.records.map((record, index) => (
          <PacketRow key={`${record.capturedAtMs}:${record.direction}:${record.packetType}:${index}`} record={record} language={i18n.language} />
        ))}
      </div>
    </div>
  )
}

function Details({ reply, inspect, next, onBack, highlight }: ResultsProps) {
  const { data } = reply
  switch (data.category) {
    case 'threads':
      return <ThreadDetails data={data} inspect={inspect} onBack={onBack} />
    case 'player':
      return <PlayerDetails data={data} />
    case 'logs':
      return <LogDetails data={data} next={next} highlight={highlight ?? ''} />
    case 'evidence':
      return <EvidenceDetails data={data} truncated={reply.truncated} />
  }
}

export default function ProbeDiagnosticsResults(props: ResultsProps) {
  const { t, i18n } = useTranslation()
  const { collectedAt, truncated } = props.reply
  return (
    <section data-testid="probe-diagnostics-result" className="min-w-0 space-y-3 border-t pt-3">
      <div role="status" className="flex min-w-0 flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <span className="min-w-0 break-words">{t('metrics.diagnostics.collected')} · {new Date(collectedAt).toLocaleString(i18n.language)}</span>
        {truncated && <span className="font-medium text-foreground">{t('metrics.diagnostics.truncated')}</span>}
      </div>
      <Details {...props} />
    </section>
  )
}
