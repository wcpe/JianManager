import { useEffect, useState } from 'react'
import { isAxiosError } from 'axios'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, ArrowRight, History, RefreshCw, RotateCcw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import { useReleaseAction, useReleaseQuery, type ReleaseList, type RollbackCandidate, type RollbackOrder, type RollbackTarget } from '@/api/gitOpsReleases'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { useGitOpsDelivery, useGitOpsDeliveryTargets } from '@/api/gitOpsDeliveries'
import { hasJar, readJarReceipt, validHistory } from '@/api/gitOpsJars'
import { verified, verifiedTargets } from '@/api/gitOpsVerification'
import { RuntimeValues } from '@/components/views/notifications/RuntimeValues'
import { HistoryScope, JarRuntime, RestartConsent } from './gitops/JarRelease'
import { newUUID } from '@/lib/shared/uuid'
import { Field, WorkspaceDialog } from './gitops/WorkspaceUI'
import { ImportHash, ImportTime } from './gitops/ImportDetails'
import { positiveId } from './gitops/importChecks'
import { ReleaseFilters, ReleaseNotice, ReleasePager, ReleaseStatus, TargetProgress } from './gitops/ReleaseUI'

function RollbackError({ error }: { error: unknown }) {
  const { t } = useTranslation()
  if (!error) return null
  const response = isAxiosError(error) ? error.response : undefined
  const code = response?.status === 403 ? 'FORBIDDEN' : response?.data?.error
  // Never render upstream text or construct translation keys from arbitrary input.
  const known = ['FORBIDDEN', 'INPUT_CHANGED', 'SOURCE_CHANGED', 'TARGET_DRIFTED', 'ARTIFACT_UNAVAILABLE',
    'TARGET_VERSION_UNAVAILABLE', 'APPROVAL_STALE', 'ROLLBACK_PATH_FORBIDDEN', 'ROLLBACK_CONFLICT']
  return <p role="alert" className="text-sm text-danger-ink">
    {known.includes(code) ? t(`gitRelease.reasons.${code}`) : t('gitRelease.error')}
  </p>
}

function CreateRollback({ row, close }: { row: RollbackCandidate; close: () => void }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const create = useReleaseAction<RollbackOrder>()
  const [selected, setSelected] = useState<number[]>([])
  const [key, setKey] = useState(newUUID)
  const [consent, setConsent] = useState(false)
  const combined = hasJar(row)
  return <WorkspaceDialog title={t('gitRelease.requestRollback')} description={t('gitRelease.rollbackHint')}
    pending={create.isPending} onClose={close} submit={{ label: t('gitRelease.submit'), disabled: !selected.length || !validHistory(row) || (combined && !consent), onClick: () => {
      const history = combined ? { historyDeliveryId: row.historyDeliveryId } : {}
      create.mutate({ path: 'rollbacks', body: { environment: row.environment, targetManifestId: row.manifestId, targetIds: selected, idempotencyKey: key, ...history } }, {
        onSuccess: order => navigate('/gitops/rollback/' + order.id + '?environment=' + encodeURIComponent(row.environment)),
      })
    } }}>
    <div className="space-y-2 text-sm"><strong>{row.environment} · {t('gitRelease.manifestId', { id: row.manifestId })}</strong>
      <ImportHash label={t('gitHubSource.commit')} value={row.sourceCommit} />
      <ImportHash label={t('gitRelease.digest')} value={row.digest} /></div>
    <HistoryScope row={row} />
    <fieldset className="space-y-2" disabled={create.isPending}>
      <legend className="text-sm font-medium">{t('gitRelease.chooseTargets')}</legend>
      {row.targetIds?.map(id => <label key={id} className="flex items-center gap-2 rounded-md border p-2 text-sm">
        <Checkbox checked={selected.includes(id)} onCheckedChange={value => {
          setSelected(value ? [...selected, id] : selected.filter(n => n !== id))
          setKey(newUUID())
          create.reset()
        }} />
        {t('gitOpsImport.instance')} #{id}
      </label>)}
    </fieldset>
    {combined && <RestartConsent checked={consent} change={setConsent} disabled={create.isPending} />}
    <RollbackError error={create.error} />
  </WorkspaceDialog>
}

function Candidates({ env }: { env: string }) {
  const { t } = useTranslation()
  const [params, setParams] = useSearchParams()
  const [selected, setSelected] = useState<RollbackCandidate>()
  const canWrite = usePermissionsStore(s => s.hasPerm('workspace.write') && s.hasPerm('release.write')
    && s.hasPerm('instance.read') && s.hasPerm('release.read'))
  const instanceId = positiveId(params.get('instanceId') ?? '')
  const page = positiveId(params.get('candidates') ?? '') ?? 1
  const query = useReleaseQuery<ReleaseList<RollbackCandidate>>('rollback-candidates', {
    environment: env, instanceId: instanceId ?? undefined, page, pageSize: 10,
  }, !!env && (!params.has('instanceId') || !!instanceId))
  return <Panel icon={<History className="size-4" />} title={t('gitRelease.candidates')} bodyClassName="space-y-3">
    <form key={env + ':' + instanceId} className="flex flex-wrap items-end gap-2" onSubmit={event => {
      event.preventDefault()
      const data = new FormData(event.currentTarget)
      const environment = String(data.get('env')).trim()
      const instance = String(data.get('instance')).trim()
      if (environment && (!instance || positiveId(instance))) setParams({ environment, ...(instance ? { instanceId: instance } : {}) })
    }}>
      <label className="grid min-w-32 flex-1 gap-1 text-sm">{t('gitOpsImport.environment')}
        <Input name="env" required maxLength={128} defaultValue={env} placeholder={t('gitRelease.environmentHint')} />
      </label>
      <label className="grid min-w-32 flex-1 gap-1 text-sm">{t('gitOpsImport.instance')}
        <Input name="instance" inputMode="numeric" pattern="[1-9][0-9]{0,9}" defaultValue={params.get('instanceId') ?? ''} placeholder={t('common.all')} />
      </label>
      <Button type="submit" variant="outline">{t('gitRelease.searchCandidates')}</Button>
    </form>
    {!env ? <p className="text-sm text-muted-foreground">{t('gitRelease.candidateHint')}</p> : <>
      <ReleaseNotice loading={query.isFetching} error={query.isError || (params.has('instanceId') && !instanceId)}
        empty={query.isSuccess && !query.data.items?.length} />
      {query.isSuccess && <ul className="divide-y">{query.data.items?.map(row => <li key={row.manifestId} data-manifest-id={row.manifestId} data-history-id={row.historyDeliveryId} className="flex flex-wrap items-center gap-3 py-3">
        <div className="min-w-0 flex-1 space-y-1 text-sm">
          <strong className="break-all">{row.environment} · {t('gitRelease.manifestId', { id: row.manifestId })}</strong>
          {hasJar(row) && <p className="text-sm text-primary">{t('gitJar.history', { id: row.historyDeliveryId })}</p>}
          <ImportHash label={t('gitHubSource.commit')} value={row.sourceCommit} />
          <span className="text-xs text-muted-foreground"><ImportTime value={row.createdAt} /></span>
        </div>
        {!row.available || !row.targetIds?.length || row.environment !== env || !validHistory(row)
          ? <div className="min-w-0 space-y-1 text-sm text-muted-foreground">
            <p>{t('gitRelease.unavailable')}</p>
            {row.unavailableReason && <span className="break-all text-xs">{t([`gitRelease.reasons.${row.unavailableReason}`, 'gitRelease.candidateUnavailable'])}</span>}
          </div>
          : canWrite && <Button size="sm" variant="outline" disabled={query.isFetching} onClick={() => setSelected(row)}>
            <RotateCcw aria-hidden />{t('gitRelease.requestRollback')}</Button>}
      </li>)}</ul>}
      <ReleasePager name="candidates" size={10} total={query.data?.total ?? 0} />
    </>}
    {selected && canWrite && <CreateRollback row={selected} close={() => setSelected(undefined)} />}
  </Panel>
}

const states = ['awaiting_approval', 'approved', 'running', 'paused', 'succeeded', 'failed', 'cancelled']

function RollbackList() {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const environment = params.get('environment') ?? ''
  const page = positiveId(params.get('page') ?? '') ?? 1
  const query = useReleaseQuery<ReleaseList<RollbackOrder>>('rollbacks', {
    environment: environment || undefined, state: params.get('state') || undefined, page, pageSize: 20,
  })
  return <PageShell>
    <PageHeader title={t('nav.gitRollback')} description={t('gitRelease.rollbackHint')} actions={
      <Button size="sm" variant="outline" disabled={query.isFetching} onClick={() => void query.refetch()}><RefreshCw aria-hidden />{t('common.refresh')}</Button>
    } />
    <Candidates key={params.toString()} env={environment} />
    <Panel title={t('gitRelease.orders')} bodyClassName="space-y-3">
      <ReleaseFilters states={states} />
      <ReleaseNotice loading={query.isPending} error={query.isError} empty={!query.data?.items?.length} />
      {query.isSuccess && <ul className="divide-y">{query.data.items?.map(row => <li key={row.id}>
        <Link to={`/gitops/rollback/${row.id}?${params}`} className="flex flex-wrap items-center gap-3 rounded-md px-2 py-3 text-sm hover:bg-muted/60">
          <div className="min-w-32 flex-1"><strong className="break-all">#{row.id} · {row.environment}</strong>
            <p className="text-xs text-muted-foreground">{t('gitRelease.manifestId', { id: row.targetManifestId })} · <ImportTime value={row.createdAt} /></p></div>
          {hasJar(row) && <span className="text-xs text-primary">{t('gitJar.scope')}</span>}
          <ReleaseStatus state={row.state} /><ArrowRight aria-hidden className="size-4" />
        </Link>
      </li>)}</ul>}
      <ReleasePager total={query.data?.total ?? 0} />
    </Panel>
  </PageShell>
}

type Operation = 'approve' | 'cancel' | 'execute'

function RollbackAction({ action, row, close }: { action: Operation; row: RollbackOrder; close: () => void }) {
  const { t } = useTranslation()
  const [reason, setReason] = useState('')
  const mutation = useReleaseAction<RollbackOrder>()
  const revision = row.targetRevision
  const canSubmit = action === 'execute' || (!!reason.trim() && (action === 'cancel' ||
    (!!revision && Number.isSafeInteger(revision) && revision > 0)))
  return <WorkspaceDialog title={t(`gitRelease.${action}`)} description={t('gitRelease.actionHint', { id: row.id, targets: row.targetIds.join(', ') })}
    pending={mutation.isPending} onClose={close} submit={{ label: action === 'approve' ? t('gitRelease.decision') : t(`gitRelease.${action}`), disabled: !canSubmit, onClick: () => {
      const body = action === 'execute' ? undefined : action === 'approve'
        ? { revision, comment: reason.trim() } : { reason: reason.trim() }
      mutation.mutate({ path: `rollbacks/${row.id}/${action}`, body }, { onSuccess: close })
    } }}>
    <p className="break-all font-medium">{t('gitRelease.scope', { env: row.environment, id: row.targetManifestId })}</p>
    {action === 'approve' && row.canSelfReview && <p className="text-sm text-warning-ink">{t('approvals.selfReview')}</p>}
    {revision && <p className="text-sm">{t('gitRelease.revision', { n: revision })}</p>}
    {action !== 'cancel' && <HistoryScope row={row} />}
    <p className="text-sm text-muted-foreground">{t('gitRelease.reviewDetails')}</p>
    {action !== 'execute' && <Field label={t('gitRelease.reason')} value={reason} onChange={setReason} disabled={mutation.isPending} />}
    <RollbackError error={mutation.error} />
  </WorkspaceDialog>
}

function RollbackDetail({ id }: { id: number }) {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const [action, setAction] = useState<Operation>()
  const viewer = useAuthStore(s => s.claimsUserId)
  const canRead = usePermissionsStore(s => s.hasPerm('release.read'))
  const canWrite = usePermissionsStore(s => s.hasPerm('release.write'))
  const canEdit = usePermissionsStore(s => s.hasPerm('workspace.write'))
  const canInspect = usePermissionsStore(s => s.hasPerm('instance.read'))
  const page = positiveId(params.get('targets') ?? '') ?? 1
  const scope = params.get('environment')
  const detail = useReleaseQuery<RollbackOrder>(`rollbacks/${id}`)
  const targets = useReleaseQuery<ReleaseList<RollbackTarget>>(`rollbacks/${id}/targets`, { page, pageSize: 20 })
  const row = detail.data
  const combined = !!row && hasJar(row)
  const batchId = row && (combined || row.targetIds.length === 1) && canRead && row.state === 'succeeded' && row.deliveryId && row.id === id &&
    (!scope || scope === row.environment) && validHistory(row) ? row.deliveryId : null
  const delivery = useGitOpsDelivery(batchId)
  const delivered = useGitOpsDeliveryTargets(batchId)
  const batch = row && batchId && delivery.isSuccess && delivery.data.id === batchId && delivery.data.jarLockId === row?.jarLockId &&
    delivery.data.jarLockDigest === row.jarLockDigest && delivery.data.manifestId === String(row.replayManifestId)
    ? delivery.data : undefined
  const activation = batch && delivered.isSuccess && delivered.data.total === 1 && !delivered.isPlaceholderData
    ? readJarReceipt(batch, delivered.data.items) : undefined
  const reload = () => {
    void detail.refetch()
    void targets.refetch()
    if (batchId) { void delivery.refetch(); void delivered.refetch() }
  }
  const refetchOrder = detail.refetch
  const refetchTargets = targets.refetch
  const observing = !action && !detail.isError && !!row && (!scope || scope === row.environment)
    && (['running', 'awaiting_approval', 'approved'].includes(row.state) || row.failureCode === 'DELIVERY_APPROVAL_REQUIRED')
  useEffect(() => {
    if (!observing) return
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return
      void refetchOrder({ cancelRefetch: false })
      void refetchTargets({ cancelRefetch: false })
    }, 5000)
    return () => window.clearInterval(timer)
  }, [observing, refetchOrder, refetchTargets])
  const operations: Operation[] = []
  const own = viewer != null && viewer === row?.createdBy
  const reviewer = !!row?.createdBy && viewer != null && (!own || row.canSelfReview === true) && canRead && canWrite && canInspect
  const canViewManifest = own && canRead && canInspect
  const receipts = targets.isSuccess ? targets.data.items ?? [] : []
  const runtime = activation && receipts.length === 1 && receipts[0]?.instanceId === activation.targetId &&
    receipts[0].reason === 'activated' && receipts[0].state === 'succeeded' ? activation : undefined
  const config = batch && !combined && batch.createdBy === row?.createdBy ? verified(batch) : undefined
  const confirmed = config?.kind === 'runtime_verified' && batchId && delivered.isSuccess && !delivered.isPlaceholderData &&
    delivered.data.total === 1 && verifiedTargets(batchId, config, delivered.data.items) &&
    targets.isSuccess && !targets.isPlaceholderData && targets.data.total === 1 && receipts.length === 1 &&
    receipts[0]?.state === 'succeeded' && receipts[0].reason === 'disk_written_pending_restart' && !receipts[0].failureCode &&
    receipts[0].instanceId === row?.targetIds[0] && delivered.data.items[0]?.targetId === receipts[0].instanceId
    ? config : undefined
  const targetState = (r: RollbackTarget) => {
    if (confirmed) return 'activated'
    if (combined && !runtime && (r.reason === 'activated' || r.state === 'activated')) return 'unverified'
    return r.reason === 'activated' || r.reason === 'disk_written_pending_restart' ? r.reason : r.state
  }
  const pendingActivation = !confirmed && receipts.some(r => r.reason === 'disk_written_pending_restart')
  if (row?.state === 'awaiting_approval' && validHistory(row) && reviewer && row.targetRevision) operations.push('approve')
  const canResume = row?.state === 'paused' && (row.deliveryId
    ? row.failureCode === 'DELIVERY_NOT_STARTED'
    : row.failureCode === 'DISPATCH_UNCONFIRMED')
  if (row && validHistory(row) && canRead && canInspect && canWrite && ((own && canEdit) || viewer === row.approvedBy) && row.approvalState === 'approved'
    && ((row.state === 'approved' && !row.deliveryId) || canResume)) operations.push('execute')
  if (row && own && !row.deliveryId && ['awaiting_approval', 'approved', 'paused'].includes(row.state)) operations.push('cancel')
  return <PageShell>
    <PageHeader title={t('gitRelease.orderId', { id })} description={t('gitRelease.rollbackHint')}
      actions={<div className="flex flex-wrap gap-2"><Button asChild variant="outline" size="sm">
        <Link to={`/gitops/rollback?${params}`}><ArrowLeft aria-hidden />{t('gitRelease.orders')}</Link>
      </Button><Button variant="outline" size="sm" onClick={reload} disabled={detail.isFetching}><RefreshCw aria-hidden />{t('common.refresh')}</Button></div>} />
    {detail.isError || !row || row.id !== id || (scope && scope !== row.environment) ? <ReleaseNotice loading={detail.isPending} error={!detail.isPending} retry={reload} /> :
      <>
        <Panel bodyClassName="space-y-3">
          <div className="flex flex-wrap items-center gap-3"><strong>{row.environment}</strong>
            <ReleaseStatus state={row.state} />
            <span className="text-sm text-muted-foreground">{t('gitRelease.approvalState')}</span><ReleaseStatus state={row.approvalState} />
            <div className="ml-auto flex flex-wrap items-center gap-2">
              {operations.map(op => <Button key={op} disabled={detail.isFetching} size="sm" variant={op === 'cancel' ? 'outline' : 'default'} onClick={() => setAction(op)}>{t(`gitRelease.${op}`)}</Button>)}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-4 text-sm">
            {canViewManifest
              ? <Link className="text-primary hover:underline" to={'/gitops/manifests/' + row.targetManifestId}>{t('gitRelease.targetManifest')} #{row.targetManifestId}</Link>
              : <span>{t('gitRelease.targetManifest')} #{row.targetManifestId}</span>}
            {!!row.targetRevision && <span>{t('gitRelease.revision', { n: row.targetRevision })}</span>}
            {!!row.createdBy && <span>{t('gitRelease.requester')} #{row.createdBy}</span>}
            {!!row.approvedBy && <span>{t('gitRelease.approver')} #{row.approvedBy}</span>}
            {!!row.replayManifestId && (canViewManifest
              ? <Link className="text-primary hover:underline" to={'/gitops/manifests/' + row.replayManifestId}>{t('gitRelease.replay')} #{row.replayManifestId}</Link>
              : <span>{t('gitRelease.replay')} #{row.replayManifestId}</span>)}
            {canRead && !!row.deliveryId && <Link className="text-primary hover:underline" to={'/gitops/deliveries/' + row.deliveryId}>{t('nav.gitOpsDeliveries')} #{row.deliveryId}</Link>}
          </div>
          {hasJar(row) && <div className="space-y-2">
            <HistoryScope row={row} showImpact={row.state !== 'succeeded'} />
            {canRead && !!row.historyDeliveryId && <Link className="text-sm text-primary hover:underline"
              to={`/gitops/deliveries/${row.historyDeliveryId}`}>{t('gitJar.historyLink')}</Link>}
          </div>}
          {combined && batch && <JarRuntime batch={batch} receipt={runtime} />}
          {confirmed && <section data-testid="rollback-verification" className="space-y-1 rounded-md border bg-muted/20 p-3 text-sm">
            <strong>{t('inbox.states.runtime_verified')}</strong>
            <p><RuntimeValues {...confirmed} /></p>
            <p>{t('gitOpsDeliveries.processStart')} <ImportTime value={confirmed.processStartedAt!} /> · {t('gitOpsDeliveries.proofTime')} <ImportTime value={confirmed.checkedAt} /></p>
          </section>}
          <TargetProgress total={targets.data?.total ?? row.targetIds.length} states={receipts.map(targetState)} />
          {pendingActivation && <p role="status" className="rounded-md bg-warning-weak px-3 py-2 text-sm text-warning-ink">{t('gitRelease.pendingRestart')}</p>}
          {row.state === 'awaiting_approval' && own && !reviewer && <p className="text-sm text-muted-foreground">{t('gitRelease.awaitOther')}</p>}
          {row.state === 'awaiting_approval' && reviewer && !row.targetRevision && <p role="alert" className="text-sm text-danger-ink">{t('gitRelease.missingRevision')}</p>}
          {row.failureCode && <p role="status" className={row.state === 'paused' ? 'text-sm text-warning-ink' : 'text-sm text-danger-ink'}>
            {t([`gitRelease.reasons.${row.failureCode}`, 'gitRelease.error'])}
          </p>}
        </Panel>
        <Panel title={t('gitRelease.targets')} bodyClassName="space-y-2">
          <ReleaseNotice error={targets.isError} loading={targets.isPending} empty={!targets.data?.items?.length} retry={reload} />
          {targets.isSuccess && <ul className="divide-y">{targets.data.items?.map(target => <li key={target.id} className="flex flex-wrap items-center gap-3 py-3 text-sm">
            <strong>{t('gitOpsImport.instance')} #{target.instanceId}</strong>
            <ReleaseStatus state={targetState(target)} />
            {canRead && !!row.deliveryId && <Link className="ml-auto text-primary hover:underline"
              to={`/gitops/deliveries/${row.deliveryId}?instanceId=${target.instanceId}`}>{t('gitRelease.details')}</Link>}
            {target.failureCode && <span className={target.state === 'paused' ? 'text-warning-ink' : 'text-danger-ink'}>
              {t([`gitRelease.reasons.${target.failureCode}`, 'gitRelease.error'])}
            </span>}
          </li>)}</ul>}
          <ReleasePager name="targets" total={targets.data?.total ?? 0} />
        </Panel>
        {action && operations.includes(action) && <RollbackAction action={action} row={row} close={() => setAction(undefined)} />}
      </>}
  </PageShell>
}

export default function GitOpsRollbackPage() {
  const { t } = useTranslation()
  const { id } = useParams()
  const loaded = usePermissionsStore(s => s.loaded)
  const allowed = usePermissionsStore(s => s.hasPerm('release.rollback'))
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!allowed) return <p role="alert">{t('gitOpsDeliveries.denied')}</p>
  if (!id) return <RollbackList />
  const selected = positiveId(id)
  return selected ? <RollbackDetail key={selected} id={selected} /> : <ReleaseNotice error />
}
