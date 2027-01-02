import { RuntimeValues } from '@/components/views/notifications/RuntimeValues'
import { validRuntimeFacts } from '@/api/gitOpsJars'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useParams, useSearchParams } from 'react-router'
import { ArrowLeft, ChevronRight, GitBranch, PauseCircle, PlayCircle, RefreshCw, RotateCcw, ShieldCheck } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { Input } from '@jianmanager/ui/components/input'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { ReleaseNotice, ReleasePager, TargetProgress } from './gitops/ReleaseUI'
import { ImportTime } from './gitops/ImportDetails'
import { WorkspaceDialog } from './gitops/WorkspaceUI'
import { positiveId } from './gitops/importChecks'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import { hasJar, readJarReceipt } from '@/api/gitOpsJars'
import { JarRuntime } from './gitops/JarRelease'
import { useApproval } from '@/api/approvals'
import {
  deliveryStateLabelKey,
  stepStateLabelKey,
  targetStateLabelKey,
  useConfirmReclaim,
  useGitOpsDelivery,
  useGitOpsDeliveryEvents,
  useGitOpsDeliverySteps,
  useGitOpsDeliveryTargets,
  useGitOpsDeliveries,
  usePauseGitOpsDelivery,
  useReclaimPreview,
  useResumeGitOpsDelivery,
  type GitOpsDeliveryBatch,
  type GitOpsDeliveryEvent,
  type GitOpsDeliveryStep,
  type GitOpsDeliveryTarget,
  type GitOpsDeliveryTargetState,
} from '@/api/gitOpsDeliveries'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'

const states = ['', 'pending', 'awaiting_approval', 'approved', 'preparing', 'applying', 'paused', 'succeeded', 'failed', 'cancelled']
const targetStates: (GitOpsDeliveryTargetState | '')[] = ['', 'pending', 'prepared', 'applied', 'readback_ok', 'activated', 'failed', 'skipped']

function Time({ value }: { value?: string | null }) {
  return value ? <ImportTime value={value} /> : <>—</>
}

function stateLevel(state: string): 'success' | 'danger' | 'warning' | 'neutral' | 'info' {
  if (state === 'succeeded' || state === 'activated') return 'success'
  if (state === 'prepared' || state === 'applied' || state === 'readback_ok') return 'info'
  if (state === 'failed') return 'danger'
  if (state === 'paused' || state === 'awaiting_approval' || state === 'skipped') return 'warning'
  if (state === 'preparing' || state === 'applying' || state === 'running') return 'info'
  return 'neutral'
}

function stateLabel(t: (key: string) => string, kind: 'batch' | 'target' | 'step', state: string) {
  const map = kind === 'batch' ? deliveryStateLabelKey : kind === 'target' ? targetStateLabelKey : stepStateLabelKey
  if (kind === 'batch' && state === 'succeeded') return t('gitRelease.deliveryFinished')
  return t(`gitOpsDeliveries.${kind}States.${map[state] ?? 'unknown'}`)
}

function verified(batch: GitOpsDeliveryBatch) {
  const v = batch.verification
  if (batch.state !== 'succeeded' || !v || hasJar(batch) || !v.manifestDigest || v.manifestDigest !== batch.manifestDigest ||
      !Number.isFinite(Date.parse(v.checkedAt)) || !Number.isSafeInteger(v.targetCount) || v.targetCount < 1 ||
      !Number.isSafeInteger(v.fileCount) || v.fileCount < v.targetCount || !/^[a-f0-9]{64}$/.test(v.manifestDigest)) return
  if (v.kind === 'runtime_verified') {
    const started = Date.parse(v.processStartedAt ?? '')
    if (!validRuntimeFacts(v) || !/^[a-f0-9]{64}$/.test(v.generation ?? '') || v.targetCount !== 1 ||
        v.fileCount > (v.platform === 'paper' || v.platform === 'folia' ? 3 : 1) ||
        !(started > Date.parse(batch.updatedAt) && started < Date.parse(v.checkedAt))) return
    return v
  }
  if (v.kind !== 'historical_readback' && v.kind !== 'superseded') return
  if (v.evidenceBatches && !v.evidenceBatches.every(id => Number.isSafeInteger(id) && id > batch.id)) return
  if (v.kind === 'historical_readback' && !v.evidenceBatches?.length && !v.evidenceRestricted) return
  if (v.kind === 'superseded' && ((v.evidenceBatches?.length ?? 0) > 1 || !/^[a-f0-9]{64}$/.test(v.generation ?? '') || v.targetCount !== 1 || v.fileCount !== 1)) return
  return v
}

function DeliveryListRow({ row, query }: { row: GitOpsDeliveryBatch; query: string }) {
  const { t } = useTranslation()
  const proof = verified(row)
  return (
    <TableRow data-testid="gitops-delivery-row">
      <TableCell>
        <Link className="font-medium hover:underline" to={`/gitops/deliveries/${row.id}${query}`}>
          #{row.id} · {t('gitOpsDeliveries.manifest')} #{row.manifestId}
        </Link>
        {hasJar(row) && <p className="text-xs text-primary">{t('gitJar.scope')}</p>}
        <p className="max-w-52 truncate text-xs text-muted-foreground" title={row.uuid}>{row.uuid}</p>
      </TableCell>
      <TableCell><StatusBadge label={proof ? t(`inbox.states.${proof.kind}`) : stateLabel(t, 'batch', row.state)}
        level={proof ? proof.kind === 'runtime_verified' ? 'success' : 'info' : stateLevel(row.state)} /></TableCell>
      <TableCell>{row.mode === 'approval' || row.approvalId ? t('gitOpsDeliveries.mode.approval') : t('gitOpsDeliveries.mode.auto')}</TableCell>
      <TableCell className="tabular-nums">{row.approvalId ? `#${row.approvalId}` : '—'}</TableCell>
      <TableCell className="text-xs text-muted-foreground"><Time value={row.updatedAt} /></TableCell>
      <TableCell><Link className="text-muted-foreground hover:text-foreground" to={`/gitops/deliveries/${row.id}${query}`} aria-label={t('gitOpsDeliveries.open')}><ChevronRight aria-hidden className="size-4" /></Link></TableCell>
    </TableRow>
  )
}

function canPreviewReclaim(target: GitOpsDeliveryTarget, steps: GitOpsDeliveryStep[]) {
  if (target.state !== 'activated') return false
  const activation = steps.find(step => step.targetId === target.id && step.name === 'activate')
  // Older Workers do not report file counts. The server preview is authoritative.
  if (!activation) return true
  if (activation.state !== 'succeeded') return false
  const count = /^activated:(\d+)$/.exec(activation.receipt ?? '')
  return !count || count[1] === '1'
}

function StepReceipt({ step }: { step: GitOpsDeliveryStep }) {
  const { t } = useTranslation()
  const value = step.receipt ?? ''
  if (value === 'serving_confirmed') return <>{t('gitRelease.events.serving_confirmed')}</>
  if (value === 'approval_closed') return <>{t('inbox.states.not_started')}</>
  if (value === 'runtime_verified' || value === 'historical_readback' || value === 'superseded') {
    return <>{t(`inbox.states.${value}`)}</>
  }
  const counts = /^written:(\d+),unchanged:(\d+)$/.exec(value)
  if (step.name === 'apply' && counts) {
    return <>{t('gitRelease.writeCounts', { written: counts[1], unchanged: counts[2] })}</>
  }
  if (step.name === 'activate' && /^disk_written_pending_restart:\d+$/.test(value)) {
    return <span className="text-warning-ink">{t('gitRelease.states.disk_written_pending_restart')}</span>
  }
  if (step.name === 'activate' && /^activated:\d+$/.test(value) && step.state === 'succeeded') {
    return <span className="text-success-ink">{t('gitRelease.states.activated')}</span>
  }
  if (step.name === 'prepare' && value === 'stopped') return <>{t('gitJar.stopped')}</>
  if (step.name === 'prepare' && ['paths_checked', 'plugin_scope_checked'].includes(value)) {
    return <>{t('gitRelease.scopeChecked')}</>
  }
  if (step.name === 'readback' && /^[a-f0-9]{64}$/.test(value)) return <code>SHA-256 {value.slice(0, 12)}…</code>
  return <>—</>
}

const knownEvents = new Set(['created', 'approved', 'paused', 'resumed', 'file_readback',
  'historical_readback', 'superseded', 'runtime_verified', 'approval_reconciled', 'velocity_delta', 'backend_delta', 'activation_recorded', 'serving_confirmed', 'sample_pending', 'target_readback', 'target_activated', 'target_failed', 'finished'])

function StepsTable({ steps, targets }: { steps: GitOpsDeliveryStep[]; targets: GitOpsDeliveryTarget[] }) {
  const { t } = useTranslation()
  if (steps.length === 0) return <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.stepsEmpty')}</p>
  return (
    <Table>
      <TableHeader><TableRow><TableHead>{t('gitOpsDeliveries.target')}</TableHead><TableHead>{t('gitOpsDeliveries.step')}</TableHead><TableHead>{t('common.status')}</TableHead><TableHead>{t('gitOpsDeliveries.attempt')}</TableHead><TableHead>{t('gitOpsDeliveries.failureReason')}</TableHead><TableHead>{t('gitOpsDeliveries.receipt')}</TableHead></TableRow></TableHeader>
      <TableBody>{steps.map((step) => <TableRow key={step.id}>
        <TableCell>#{targets.find(target => target.id === step.targetId)?.targetId ?? '—'}</TableCell>
        <TableCell>{t([`gitOpsDeliveries.stepNames.${step.name}`, 'gitRelease.unknown'])}</TableCell>
        <TableCell><StatusBadge label={stateLabel(t, 'step', step.state)} level={stateLevel(step.state)} /></TableCell>
        <TableCell className="tabular-nums">{step.attempt}</TableCell>
        <TableCell className="max-w-64 whitespace-normal text-xs">
          {step.errorCode === 'WORKER_UNAVAILABLE' ? <span className="text-danger-ink">{t('gitRelease.nodeUnavailable')}</span>
            : step.state === 'failed' ? <span className="text-danger-ink">{t('gitRelease.failed')}</span> : '—'}
        </TableCell>
        <TableCell className="max-w-64 whitespace-normal text-xs text-muted-foreground"><StepReceipt step={step} /></TableCell>
      </TableRow>)}</TableBody>
    </Table>
  )
}

function EventList({ events, error }: { events: GitOpsDeliveryEvent[]; error: boolean }) {
  const { t } = useTranslation()
  if (error) return <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.eventsUnavailable')}</p>
  if (events.length === 0) return <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.eventsEmpty')}</p>
  return <ol className="space-y-2" data-testid="delivery-events">{events.map((event, index) => {
    const raw = (event.kind || event.type || event.action || '').replace(/^delivery\./, '')
    const code = raw === 'target_activated' ? 'activation_recorded' : raw
    return <li key={String(event.id ?? index)} className="rounded border border-border px-3 py-2 text-sm">
    <div className="flex flex-wrap justify-between gap-2"><strong>{knownEvents.has(code) ? t(`gitRelease.events.${code}`) : t('gitOpsDeliveries.auditEvent')}</strong><span className="text-xs text-muted-foreground"><Time value={event.createdAt || event.timestamp} /></span></div>
    </li>
  })}</ol>
}

function PauseDialog({ onClose, onSubmit, pending }: { onClose: () => void; onSubmit: (reason: string) => void; pending: boolean }) {
  const { t } = useTranslation()
  const [reason, setReason] = useState('')
  return <WorkspaceDialog title={t('gitOpsDeliveries.pauseTitle')} description={t('gitOpsDeliveries.pauseHint')}
    onClose={onClose} pending={pending}
    submit={{ label: t('gitOpsDeliveries.pause'), disabled: !reason.trim(), onClick: () => onSubmit(reason.trim()) }}>
    <Textarea aria-label={t('gitOpsDeliveries.pauseReason')} value={reason} onChange={event => setReason(event.target.value)}
      placeholder={t('gitOpsDeliveries.pauseReasonPlaceholder')} />
  </WorkspaceDialog>
}

function ReclaimDialog({ preview, onClose, onConfirm, pending }: { preview: { previewId: string; eligible: boolean; reason?: string; targetId: number }; onClose: () => void; onConfirm: () => void; pending: boolean }) {
  const { t } = useTranslation()
  if (!preview.eligible) return <WorkspaceDialog title={t('gitOpsDeliveries.reclaimTitle')}
    description={t('gitOpsDeliveries.reclaimIneligible')} onClose={onClose}>{null}</WorkspaceDialog>
  return <DangerConfirm open title={t('gitOpsDeliveries.reclaimTitle')}
    description={t('gitOpsDeliveries.reclaimEligible', { target: preview.targetId })}
    confirmLabel={t('gitOpsDeliveries.reclaimConfirm')} onCancel={onClose} onConfirm={onConfirm} pending={pending} />
}

function DeliveryDetail({ id, canWrite, canReclaim }: { id: number; canWrite: boolean; canReclaim: boolean }) {
  const { t } = useTranslation()
  const orderQ = useGitOpsDelivery(id)
  const order = orderQ.data
  const viewer = useAuthStore(s => s.claimsUserId)
  const canInspect = usePermissionsStore(s => s.hasPerm('instance.read'))
  const canReview = usePermissionsStore(s => s.hasPerm('approval.read') || s.hasPerm('approval.decide'))
  const targetQ = useGitOpsDeliveryTargets(id, { page: 1, pageSize: 500 })
  const stepsQ = useGitOpsDeliverySteps(id)
  const eventsQ = useGitOpsDeliveryEvents(id)
  const approvalQ = useApproval(canReview ? order?.approvalId ?? null : null)
  const pause = usePauseGitOpsDelivery()
  const resume = useResumeGitOpsDelivery()
  const reclaimPreview = useReclaimPreview()
  const reclaimConfirm = useConfirmReclaim()
  const [pauseOpen, setPauseOpen] = useState(false)
  const [resumeMode, setResumeMode] = useState<'retry_failed' | 'skip_failed'>('retry_failed')
  const [reclaim, setReclaim] = useState<{ previewId: string; eligible: boolean; reason?: string; targetId: number } | null>(null)
  const [params, setParams] = useSearchParams()
  const targetFilter = params.get('targetState') ?? ''
  const targetId = params.get('instanceId') ?? ''
  const filter = (name: string, value: string) => {
    const next = new URLSearchParams(params)
    if (value) next.set(name, value)
    else next.delete(name)
    setParams(next, { replace: true })
  }
  const refetchTargets = targetQ.refetch
  const refetchSteps = stepsQ.refetch
  const refetchEvents = eventsQ.refetch
  const refetchApproval = approvalQ.refetch
  const state = order?.state
  const candidate = order && verified(order)
  const proof = candidate && targetQ.isSuccess && !targetQ.isPlaceholderData &&
    targetQ.data.total === candidate.targetCount && targetQ.data.items.length === candidate.targetCount &&
    targetQ.data.items.every(item => item.batchId === id && !item.currentStep && !item.lastError &&
      /^[a-f0-9]{64}$/.test(item.expectedDigest ?? '') && /^[a-f0-9]{64}$/.test(item.appliedDigest ?? '') &&
      (candidate.kind === 'historical_readback' ? item.state === 'activated' :
        item.state === 'readback_ok' && item.expectedDigest === item.appliedDigest)) ? candidate : undefined
  const updatedAt = candidate?.checkedAt ?? order?.updatedAt
  const reviewId = canReview ? order?.approvalId : null
  useEffect(() => {
    if (!state) return
    void refetchTargets({ cancelRefetch: false })
    void refetchSteps({ cancelRefetch: false })
    void refetchEvents({ cancelRefetch: false })
    if (reviewId) void refetchApproval({ cancelRefetch: false })
  }, [state, updatedAt, reviewId, refetchTargets, refetchSteps, refetchEvents, refetchApproval])
  const combined = !!order && hasJar(order)
  const jar = order && combined && targetQ.isSuccess && targetQ.data.total === 1 && !targetQ.isPlaceholderData
    ? readJarReceipt(order, targetQ.data.items) : undefined
  const unverified = (combined && !jar) || (!!order?.verification && !proof)
  const targetRows = useMemo(() => (targetQ.data?.items ?? []).map(row => {
    if (proof) return { ...row, state: proof.kind }
    if (row.state !== 'activated' && row.state !== 'readback_ok') return row
    const legacy = !combined && row.state === 'activated' && !row.servingConfirmed
    if (unverified || legacy || (!/^[a-f0-9]{64}$/.test(row.expectedDigest ?? '') || row.expectedDigest !== row.appliedDigest)) {
      return { ...row, state: 'unverified' }
    }
    return row
  }), [targetQ.data?.items, unverified, proof, combined])
  const targets = useMemo(() => targetRows.filter(target =>
    (!targetFilter || target.state === targetFilter || !!proof && targetStates.includes(targetFilter as GitOpsDeliveryTargetState)) && (!targetId || String(target.targetId) === targetId)),
  [targetRows, targetFilter, targetId, proof])
  const filteredSteps = (stepsQ.data ?? []).filter(step => targets.some(target => target.id === step.targetId))
    .map(step => targets.some(row => row.id === step.targetId && row.state === 'unverified') && step.name === 'activate' && step.state === 'succeeded' ? { ...step, state: 'unverified', receipt: undefined } : step)
    .map(step => step.name === 'activate' && targets.some(row => row.id === step.targetId && row.state === 'activated' && row.servingConfirmed)
      ? { ...step, state: 'succeeded', receipt: 'serving_confirmed' } : step)
    .map(step => proof && step.name === 'activate' ? {
      ...step, state: proof.kind === 'runtime_verified' ? 'succeeded' : 'skipped', receipt: proof.kind,
    } : step)
  const pendingRestart = !order?.verification && targetQ.isSuccess && targetRows.some(target => target.state === 'readback_ok' && !target.currentStep)
  const canViewManifest = canInspect && viewer != null && viewer === order?.createdBy

  if (orderQ.isPending || orderQ.isError || !order || order.id !== id) return !orderQ.isPending ? <p role="alert" className="text-sm text-destructive">{t('gitOpsDeliveries.loadFailed')}</p> : <PageSkeleton aria-label={t('common.loading')} />
  const failed = (targetQ.data?.items ?? []).filter(target => target.state === 'failed').length
  const canPause = !combined && canWrite && ['pending', 'approved', 'preparing', 'applying'].includes(order.state)
  const canResume = !combined && canWrite && order.state === 'paused'
  const doPause = async (reason: string) => { try { await pause.mutateAsync({ id, reason }); toast.success(t('gitOpsDeliveries.pauseSuccess')); setPauseOpen(false) } catch { toast.error(t('common.error')) } }
  const doResume = async () => { try { await resume.mutateAsync({ id, mode: resumeMode }); toast.success(t('gitOpsDeliveries.resumeSuccess')); } catch { toast.error(t('common.error')) } }
  const previewTarget = async (target: GitOpsDeliveryTarget) => {
    try {
      const data = await reclaimPreview.mutateAsync({ manifestId: order.manifestId, targetId: target.targetId })
      if (data.manifestId !== order.manifestId || data.targetId !== target.targetId || !data.previewId || typeof data.eligible !== 'boolean') {
        toast.error(t('gitOpsDeliveries.reclaimFailed'))
        return
      }
      setReclaim({ previewId: data.previewId, targetId: data.targetId, eligible: data.eligible })
    } catch { toast.error(t('gitOpsDeliveries.reclaimFailed')) }
  }
  const confirmReclaim = async () => { if (!reclaim) return; try { await reclaimConfirm.mutateAsync({ previewId: reclaim.previewId }); toast.success(t('gitOpsDeliveries.reclaimAccepted')); setReclaim(null) } catch { toast.error(t('gitOpsDeliveries.reclaimFailed')) } }

  return <div className="space-y-4" data-testid="gitops-delivery-detail">
    <Panel bodyClassName="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3"><div className="min-w-0"><div className="flex flex-wrap items-center gap-2"><GitBranch aria-hidden className="size-4 text-primary" /><h2 className="text-base font-semibold">{t('gitRelease.deliveryId', { id: order.id })}</h2><StatusBadge label={stateLabel(t, 'batch', order.state)} level={stateLevel(order.state)} /></div><p className="mt-1 break-all text-xs text-muted-foreground">{order.uuid}</p></div><div className="flex flex-wrap gap-2"><Button variant="outline" size="sm" onClick={() => { void orderQ.refetch(); void targetQ.refetch(); void stepsQ.refetch(); void eventsQ.refetch(); if (canReview && order.approvalId) void approvalQ.refetch() }} disabled={orderQ.isFetching}><RefreshCw aria-hidden className={orderQ.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}</Button>{canPause ? <Button size="sm" variant="outline" data-testid="delivery-pause" onClick={() => setPauseOpen(true)}><PauseCircle aria-hidden />{t('gitOpsDeliveries.pause')}</Button> : null}{canResume ? <Button size="sm" onClick={() => void doResume()} disabled={resume.isPending}><PlayCircle aria-hidden />{t('gitOpsDeliveries.resume')}</Button> : null}</div></div>
      <div className="grid gap-3 text-sm sm:grid-cols-2 lg:grid-cols-4"><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.manifest')}</p><code className="break-all">{canViewManifest && positiveId(order.manifestId)
        ? <Link className="text-primary hover:underline" to={'/gitops/manifests/' + order.manifestId}>{order.manifestId}</Link>
        : order.manifestId}</code></div><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.mode.label')}</p><p>{order.mode === 'approval' || order.approvalId ? t('gitOpsDeliveries.mode.approval') : t('gitOpsDeliveries.mode.auto')}</p></div><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.createdAt')}</p><p><Time value={order.createdAt} /></p></div><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.updatedAt')}</p><p><Time value={order.updatedAt} /></p></div></div>
      {order.pauseReason ? <div className="rounded border border-[color:var(--warning-line)] bg-[color:var(--warning-weak)] px-3 py-2 text-sm" data-testid="delivery-pause-reason"><strong>{t('gitOpsDeliveries.pauseReason')}：</strong>{order.pauseReason}</div> : null}
      {canResume ? <div className="flex flex-wrap items-center gap-2 rounded border border-border px-3 py-2"><span className="text-sm">{t('gitOpsDeliveries.resumeMode')}</span><NativeSelect aria-label={t('gitOpsDeliveries.resumeMode')} value={resumeMode} onChange={(event) => setResumeMode(event.target.value as typeof resumeMode)}><option value="retry_failed">{t('gitOpsDeliveries.retryFailed')}</option><option value="skip_failed">{t('gitOpsDeliveries.skipFailed')}</option></NativeSelect><span className="text-xs text-muted-foreground">{t('gitOpsDeliveries.failedCount', { count: failed })}</span></div> : null}
      {!!order.approvalId && <div className="flex flex-wrap items-center gap-2 rounded border border-border px-3 py-2 text-sm" data-testid="delivery-approval">
        <ShieldCheck aria-hidden className="size-4 text-primary" />
        <span>{t('gitOpsDeliveries.approval')}</span><strong>#{order.approvalId}</strong>
        {approvalQ.data && !approvalQ.isError && <StatusBadge label={t(`approvals.status${approvalQ.data.status[0]?.toUpperCase() ?? ''}${approvalQ.data.status.slice(1)}`, { defaultValue: t('gitRelease.unknown') })} level={stateLevel(approvalQ.data.status)} />}
        {approvalQ.isError && <span className="text-muted-foreground">{t('gitRelease.approvalUnavailable')}</span>}
        {(canReview || viewer === order.createdBy) && <Link className="text-primary hover:underline" to={`/approvals?view=${viewer === order.createdBy ? 'mine' : 'all'}&ticket=${order.approvalId}`}>{t('gitOpsDeliveries.openApproval')}</Link>}
      </div>}
      {combined && order.state === 'failed' && <p role="alert" className="text-sm text-danger-ink">{t('gitJar.failed')}</p>}
      {combined && !['cancelled', 'pending', 'awaiting_approval'].includes(order.state) && <JarRuntime batch={order} receipt={jar} />}
      {!proof && targetQ.isSuccess && <TargetProgress states={targetRows.map(target => target.state)} total={targetQ.data.total} />}
      {order.verification && !proof && targetQ.isSuccess && <p role="alert">{t('inbox.states.unconfirmed')}</p>}
      {proof && <section data-testid="delivery-verification" className="space-y-1 rounded-md border bg-muted/20 p-3 text-sm">
        <strong>{t(`inbox.states.${proof.kind}`)}</strong>
        {proof.kind === 'runtime_verified' ? <>
          <p><RuntimeValues {...proof} /></p>
          <p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.processStart')} <Time value={proof.processStartedAt!} />
            {' · '}{t('gitOpsDeliveries.proofTime')} <Time value={proof.checkedAt} /></p>
        </> : <p>{t(proof.kind === 'historical_readback' ? proof.evidenceRestricted ? 'gitOpsDeliveries.proofPrivate' : 'gitOpsDeliveries.proofHistory' : proof.evidenceBatches?.length ? 'gitOpsDeliveries.proofReplaced' : 'gitOpsDeliveries.replacedOther', {
          targets: proof.targetCount, files: proof.fileCount, batches: proof.evidenceBatches?.map(n => `#${n}`).join(', '),
        })}</p>}
      </section>}
      {pendingRestart && <p className="rounded-md bg-warning-weak px-3 py-2 text-sm text-warning-ink" role="status">{t('gitRelease.pendingRestart')}</p>}
    </Panel>

    <Panel title={t('gitOpsDeliveries.targetsTitle')} bodyClassName="space-y-3"><div className="flex flex-wrap items-center gap-2">
      <Input className="w-40" inputMode="numeric" value={targetId} aria-label={t('gitOpsImport.instance')} placeholder={t('gitOpsImport.instance')}
        onChange={event => filter('instanceId', event.target.value)} />
      <NativeSelect aria-label={t('gitOpsDeliveries.targetFilter')} value={proof && targetFilter !== proof.kind ? '' : targetFilter} onChange={event => filter('targetState', event.target.value)}>
        {(proof ? ['', proof.kind] : targetStates).map(state => <option key={state || 'all'} value={state}>{state ? proof ? t(`inbox.states.${proof.kind}`) : stateLabel(t, 'target', state) : t('common.all')}</option>)}
      </NativeSelect>
      <span className="text-xs text-muted-foreground">{t('gitOpsDeliveries.targetTotal', { count: targetQ.data?.total ?? 0 })}</span>
    </div>
    {targetQ.isPending ? <ReleaseNotice loading /> : targetQ.isError
      ? <p role="alert" className="text-sm text-destructive">{t('gitOpsDeliveries.targetsFailed')}</p>
      : !targets.length ? <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.targetsEmpty')}</p>
        : <Table>
          <TableHeader><TableRow>
            <TableHead>{t('gitOpsDeliveries.target')}</TableHead>
            <TableHead>{t('common.status')}</TableHead>
            <TableHead>{t('gitOpsDeliveries.currentStep')}</TableHead>
            <TableHead>{t('gitOpsDeliveries.retryCount')}</TableHead>
            <TableHead>{t('gitOpsDeliveries.failureReason')}</TableHead>
            <TableHead>{t('gitOpsDeliveries.actions')}</TableHead>
          </TableRow></TableHeader>
          <TableBody>{targets.map(target => <TableRow key={target.id}>
            <TableCell className="tabular-nums">#{target.targetId}</TableCell>
            <TableCell><StatusBadge label={proof ? t(`inbox.states.${proof.kind}`) : target.state === 'unverified' ? t('gitJar.unconfirmed') : stateLabel(t, 'target', target.state)} level={proof ? proof.kind === 'runtime_verified' ? 'success' : 'info' : stateLevel(target.state)} /></TableCell>
            <TableCell>{target.currentStep ? t([`gitOpsDeliveries.stepNames.${target.currentStep}`, 'gitRelease.unknown']) : '—'}</TableCell>
            <TableCell className="tabular-nums">{target.retryCount}</TableCell>
            <TableCell className="max-w-64 whitespace-normal text-xs">
              {target.lastError ? <span className="text-danger-ink">{/^[A-Z_]{1,64}$/.test(target.lastError) ? target.lastError : t('gitRelease.failed')}</span> : '—'}
            </TableCell>
            <TableCell>{!combined && !order.verification && canReclaim && stepsQ.isSuccess && canPreviewReclaim(target, stepsQ.data)
              ? <Button size="sm" variant="outline" onClick={() => void previewTarget(target)} disabled={reclaimPreview.isPending}>
                <RotateCcw aria-hidden />{t('gitOpsDeliveries.reclaim')}</Button> : '—'}</TableCell>
          </TableRow>)}</TableBody>
        </Table>}
    </Panel>

    <Panel title={t('gitOpsDeliveries.stepsTitle')} bodyClassName="overflow-x-auto">
      {stepsQ.isSuccess && targetQ.isSuccess ? <StepsTable steps={filteredSteps} targets={targets} />
        : <ReleaseNotice error={stepsQ.isError || targetQ.isError} loading={stepsQ.isPending || targetQ.isPending} />}
    </Panel>
    <Panel title={t('gitOpsDeliveries.eventsTitle')} bodyClassName="space-y-2">{eventsQ.isPending ? <ReleaseNotice loading /> : <EventList events={eventsQ.data?.items ?? []} error={eventsQ.isError} />}</Panel>
    {pauseOpen ? <PauseDialog onClose={() => setPauseOpen(false)} onSubmit={(reason) => void doPause(reason)} pending={pause.isPending} /> : null}
    {reclaim && canReclaim ? <ReclaimDialog preview={reclaim} onClose={() => setReclaim(null)} onConfirm={() => void confirmReclaim()} pending={reclaimConfirm.isPending} /> : null}
  </div>
}

function DeliveryList() {
  const { t } = useTranslation()
  const [params, setParams] = useSearchParams()
  const state = params.get('state') ?? ''
  const page = positiveId(params.get('page') ?? '') ?? 1
  const manifest = params.get('manifestId') ?? ''
  const list = useGitOpsDeliveries({ state: state || undefined, manifestId: manifest || undefined, page, pageSize: 20 })
  const rows = list.data?.items ?? []
  const total = list.data?.total ?? 0
  const update = (key: string, value: string) => {
    const next = new URLSearchParams(params)
    next.delete('page')
    if (value) next.set(key, value)
    else next.delete(key)
    setParams(next)
  }
  return <PageShell>
    <PageHeader title={t('nav.gitOpsDeliveries')} count={total} description={t('gitRelease.batchHint')} actions={
      <Button variant="outline" size="sm" disabled={list.isFetching} onClick={() => void list.refetch()}>
        <RefreshCw aria-hidden className={list.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}
      </Button>
    } />
    <Panel bodyClassName="space-y-4">
      <div className="flex flex-wrap items-end gap-3">
        <form key={manifest} className="flex min-w-40 flex-1 items-end gap-2" onSubmit={event => {
          event.preventDefault()
          update('manifestId', String(new FormData(event.currentTarget).get('manifest')).trim())
        }}>
          <label className="grid min-w-0 flex-1 gap-1 text-xs text-muted-foreground">
            {t('gitRelease.manifestFilter')}
            <Input className="text-foreground" defaultValue={manifest} name="manifest" placeholder={t('common.all')} />
          </label>
          <Button type="submit" variant="outline">{t('gitOpsImport.filter')}</Button>
        </form>
        <NativeSelect aria-label={t('gitOpsDeliveries.stateFilter')} value={state} onChange={event => update('state', event.target.value)}>
          {states.map(value => <option key={value || 'all'} value={value}>{value ? stateLabel(t, 'batch', value) : t('gitOpsDeliveries.stateFilter')}</option>)}
        </NativeSelect>
        {params.size > 0 && <Button variant="ghost" onClick={() => setParams({})}>{t('gitRelease.clear')}</Button>}
      </div>
      {list.isError || list.isPending ? <ReleaseNotice error={list.isError} loading={list.isPending} />
        : !rows.length ? <p className="py-8 text-center text-sm text-muted-foreground" data-testid="gitops-deliveries-empty">{t('gitOpsDeliveries.empty')}</p>
          : <div className="min-w-0 overflow-x-auto" aria-busy={list.isFetching}>
            <Table><TableHeader><TableRow>
              <TableHead>{t('gitOpsDeliveries.batch')}</TableHead>
              <TableHead>{t('common.status')}</TableHead>
              <TableHead>{t('gitOpsDeliveries.mode.label')}</TableHead>
              <TableHead>{t('gitOpsDeliveries.approval')}</TableHead>
              <TableHead>{t('gitOpsDeliveries.updatedAt')}</TableHead>
              <TableHead />
            </TableRow></TableHeader>
            <TableBody>{rows.map(row => <DeliveryListRow key={row.id} row={row} query={params.size ? '?' + params : ''} />)}</TableBody></Table>
          </div>}
      <ReleasePager total={total} />
    </Panel>
  </PageShell>
}

export default function GitOpsDeliveriesPage() {
  const { t } = useTranslation()
  const params = useParams()
  const [query] = useSearchParams()
  const selected = params.id ?? query.get('deliveryId')
  const loaded = usePermissionsStore(store => store.loaded)
  const canRead = usePermissionsStore(store => store.hasPerm('release.read'))
  const canWrite = usePermissionsStore(store => store.hasPerm('release.write'))
  const canReclaim = usePermissionsStore(store => store.hasPerm('release.reclaim'))
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!canRead) return <p role="alert" className="p-4 text-sm text-danger-ink">{t('gitOpsDeliveries.denied')}</p>
  if (selected == null) return <DeliveryList />
  const id = positiveId(selected)
  const back = new URLSearchParams(query)
  for (const key of ['deliveryId', 'targetState', 'instanceId']) back.delete(key)
  return <PageShell>
    <PageHeader title={t('nav.gitOpsDeliveries')} actions={
      <Button asChild variant="outline" size="sm"><Link to={'/gitops/deliveries' + (back.size ? '?' + back : '')}>
        <ArrowLeft aria-hidden />{t('gitRelease.back')}
      </Link></Button>
    } />
    {id ? <DeliveryDetail key={id} id={id} canWrite={canWrite} canReclaim={canReclaim} /> : <ReleaseNotice error />}
  </PageShell>
}
