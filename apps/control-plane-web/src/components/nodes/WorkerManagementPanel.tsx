import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { Button } from '@jianmanager/ui/components/button'
import { usePingNode, type WorkerManagement } from '@/api/diagnostics'

/** 保持心跳、主动探活和服务归属独立，未核实的单元不参与在线判定。 */
export function WorkerManagementPanel({ nodeId }: { nodeId: number }) {
  const { t } = useTranslation()
  const ping = usePingNode(nodeId, true)
  const result = ping.data
  return (
    <section className="max-h-[38dvh] shrink-0 space-y-2 overflow-y-auto rounded-md border p-2 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="outline" size="sm" onClick={() => ping.mutate()} disabled={ping.isPending}>
          {t(ping.isPending ? 'diagnostics.probingManagement' : 'diagnostics.checkManagement')}
        </Button>
        {ping.isError && <span role="alert">{t('diagnostics.testFailed')}</span>}
        {result && (
          <div role="status" className="flex flex-wrap gap-2">
            <strong>{t(result.alive ? 'diagnostics.mgmtReachable' : 'diagnostics.mgmtUnreachable')}</strong>
            <span>{t('diagnostics.mgmtLastHeartbeat')} {result.lastHeartbeat ? new Date(result.lastHeartbeat).toLocaleString() : '—'}</span>
          </div>
        )}
      </div>
      {result?.alive && (result.management
        ? <ManagementDetails data={result.management} />
        : <p>{t('diagnostics.mgmtLegacy')}</p>)}
      {result && (
        <p className="text-muted-foreground">
          {t('diagnostics.mgmtDrift')}{' '}
          <Link to={`/instances?nodeId=${nodeId}`} className="text-primary underline">{t('diagnostics.mgmtInstances')}</Link>
        </p>
      )}
    </section>
  )
}

function ManagementDetails({ data }: { data: WorkerManagement }) {
  const { t } = useTranslation()
  const expected = {
    manual: t('diagnostics.mgmtManual'),
    systemd: t('diagnostics.mgmtSystem'),
    'systemd-user': t('diagnostics.mgmtUser'),
    unconfigured: t('diagnostics.mgmtUnconfigured'),
    invalid: t('diagnostics.mgmtUnknown'),
  }
  const source = {
    session: t('diagnostics.mgmtSession'),
    service: t('diagnostics.mgmtService'),
    unknown: t('diagnostics.mgmtUnknown'),
  }
  const checks = {
    manual: '',
    unconfigured: t('diagnostics.mgmtUnset'),
    invalid: t('diagnostics.mgmtInvalid'),
    unavailable: t('diagnostics.mgmtUnavailable'),
    unverified: t('diagnostics.mgmtUnverified'),
    matched: t('diagnostics.mgmtMatched'),
    mismatch: t('diagnostics.mgmtMismatch'),
  }
  const mismatch = data.check === 'mismatch'
  const fields = [
    [t('diagnostics.mgmtSource'), source[data.source]],
    [t('diagnostics.mgmtExpected'), [expected[data.expected], data.unit].filter(Boolean).join(' · ')],
    ...(data.unit ? [
      [t('diagnostics.mgmtUnit'), [...new Set([data.active, data.sub])].filter(Boolean).join(' · ')],
      [t('diagnostics.mgmtAutostart'), data.autostart],
      [t('diagnostics.mgmtRestart'), data.restart],
    ] : []),
  ]
  return (
    <>
      <dl className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
        {fields.map(([label, value]) => (
          <div key={label}>
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="break-all font-medium">{value || t('diagnostics.mgmtUnknown')}</dd>
          </div>
        ))}
      </dl>
      {checks[data.check] && (
        <p role={mismatch ? 'alert' : undefined} className={mismatch ? 'text-status-warning' : undefined}>
          {checks[data.check]}
        </p>
      )}
      {mismatch && <p>{t('diagnostics.mgmtTakeover')}</p>}
    </>
  )
}
