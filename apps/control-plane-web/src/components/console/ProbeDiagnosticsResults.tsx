import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import type { ProbeDetails, ProbeReply } from '@/api/probeDiagnostics'

/** 大屏按列比对，窄屏按行分组显示列名；长线程名与行摘要均允许折行。 */
interface ReadingsProps {
  title: string
  headers: string[]
  rows: ReactNode[][]
  empty: string
}
function Readings({ title, headers, rows, empty }: ReadingsProps) {
  if (!rows.length) return <p className="py-3 text-sm text-muted-foreground">{empty}</p>
  return (
    <Table aria-label={title} className="block text-xs tabular-nums sm:table">
      <TableHeader className="hidden sm:table-header-group">
        <TableRow>{headers.map((name) => <TableHead key={name} scope="col" className="whitespace-normal">{name}</TableHead>)}</TableRow>
      </TableHeader>
      <TableBody className="block sm:table-row-group">
        {rows.map((cells, i) => (
          <TableRow key={i} className="grid grid-cols-2 border-b sm:table-row">
            {cells.map((value, j) => (
              <TableCell key={headers[j]} className="min-w-0 whitespace-normal [overflow-wrap:anywhere] odd:last:col-span-2 sm:max-w-64">
                <span className="block text-muted-foreground sm:hidden">{headers[j]}</span>
                {value}
              </TableCell>
            ))}
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

/** 单次读取的只读投影。下钻和翻页必须由用户触发，不用已显示的行号猜测游标。 */
interface ResultsProps {
  reply: Extract<ProbeReply<ProbeDetails>, { available: true }>
  inspect: (threadId: number) => void
  next: (offset: number) => void
}
function Details({ reply: { data }, inspect, next }: ResultsProps) {
  const { t, i18n } = useTranslation()
  const missing = t('chart.missingData')
  const empty = t('metrics.diagnostics.empty')
  switch (data.category) {
    case 'threads': {
      if (data.mode === 'dump') {
        const row = data.threads[0]
        if (!row) return <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.threadGone')}</p>
        return (
          <div className="space-y-2">
            <h4 className="break-all text-sm font-medium">{row.name} · {row.state}</h4>
            {row.stack.length > 0 ? (
              <ol className="list-inside list-decimal rounded-md bg-muted/40 p-3 font-mono text-xs leading-6">
                {row.stack.map((frame, i) => <li key={i} className="break-all">{frame}</li>)}
              </ol>
            ) : <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.emptyStack')}</p>}
          </div>
        )
      }
      return <Readings title={t(`metrics.diagnostics.${data.mode}`)}
        headers={[t('metrics.diagnostics.name'), t('metrics.diagnostics.state'), t('metrics.diagnostics.cpuTime'), t('metrics.diagnostics.stack')]}
        empty={data.mode === 'deadlocks' ? t('metrics.diagnostics.noDeadlock') : empty}
        rows={data.threads.map((thread) => [
          <span className="font-medium">{thread.name}</span>, thread.state || missing,
          thread.cpuTimeNanos == null ? missing : `${(thread.cpuTimeNanos / 1e6).toFixed(2)} ms`,
          <Button variant="outline" size="sm" className="min-h-11 sm:min-h-0" data-testid="probe-thread-detail"
            aria-label={t('metrics.diagnostics.inspect', { name: thread.name })} onClick={() => inspect(thread.id)}>
            {t('metrics.diagnostics.detail')}
          </Button>,
        ])} />
    }
    case 'player': {
      if (!data.online) return <p className="text-sm text-muted-foreground">{t('metrics.diagnostics.offline')}</p>
      const mode = ['SURVIVAL', 'CREATIVE', 'ADVENTURE', 'SPECTATOR'].find((item) => item === data.gameMode.toUpperCase())
      const readings = [
        [t('metrics.diagnostics.ping'), data.ping == null ? missing : `${data.ping} ms`],
        [t('metrics.diagnostics.health'), data.health], [t('metrics.diagnostics.food'), data.foodLevel],
        [t('metrics.diagnostics.xp'), data.xpLevel], [t('metrics.diagnostics.gameMode'), mode ? t(`metrics.diagnostics.${mode}`) : missing],
        [t('metrics.diagnostics.inventory'), data.inventoryCount],
      ] as const
      return (
        <div className="space-y-2">
          <p className="text-sm font-medium text-primary">{t('metrics.diagnostics.online')}</p>
          <dl className="grid grid-cols-2 gap-3 rounded-md border p-3 sm:grid-cols-3">
            {readings.map(([name, value]) => (
              <div key={name} className="min-w-0">
                <dt className="text-xs text-muted-foreground">{name}</dt>
                <dd className="break-words text-sm font-medium tabular-nums">{value ?? missing}</dd>
              </div>
            ))}
          </dl>
        </div>
      )
    }
    case 'logs': {
      const { nextOffset } = data
      return (
        <div className="space-y-2">
          <Readings title={t('metrics.diagnostics.logs')} empty={empty}
            headers={[t('metrics.diagnostics.line'), t('metrics.diagnostics.offset'), t('metrics.diagnostics.summary')]}
            rows={data.lines.map((line) => [
              line.lineNumber == null ? missing : `${data.lineNumbersExact ? '' : '≈ '}${line.lineNumber}`,
              line.offset ?? missing,
              <span className="font-mono">{line.text === '[REDACTED]' ? t('metrics.diagnostics.redacted') : line.text}</span>,
            ])} />
          {nextOffset != null && (
            <Button variant="outline" size="sm" className="min-h-11 sm:min-h-0" data-testid="probe-log-next" onClick={() => next(nextOffset)}>
              {t('metrics.diagnostics.next')}
            </Button>
          )}
        </div>
      )
    }
    case 'evidence':
      return <Readings title={t('metrics.diagnostics.evidence')} empty={empty}
        headers={[t('metrics.diagnostics.time'), t('metrics.diagnostics.direction'), t('metrics.diagnostics.packet'), t('metrics.diagnostics.size')]}
        rows={data.records.map((record) => [new Date(record.capturedAtMs).toLocaleString(i18n.language),
          t(`metrics.diagnostics.${record.direction}`), record.packetType, `${record.length} B`])} />
  }
}

export default function ProbeDiagnosticsResults(props: ResultsProps) {
  const { t, i18n } = useTranslation()
  const { collectedAt, truncated } = props.reply
  return (
    <section data-testid="probe-diagnostics-result" className="min-w-0 space-y-2 border-t pt-3">
      <div role="status" className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <span>{t('metrics.diagnostics.collected')} · {new Date(collectedAt).toLocaleString(i18n.language)}</span>
        {truncated && <span className="font-medium text-foreground">{t('metrics.diagnostics.truncated')}</span>}
      </div>
      <Details {...props} />
    </section>
  )
}
