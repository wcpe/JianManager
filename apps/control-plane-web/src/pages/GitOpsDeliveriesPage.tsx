import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, useParams, useSearchParams } from 'react-router'
import { CheckCircle2, ChevronRight, GitBranch, PauseCircle, PlayCircle, RefreshCw, RotateCcw, ShieldCheck } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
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
import { usePermissionsStore } from '@/stores/permissions'

const states = ['', 'pending', 'awaiting_approval', 'approved', 'preparing', 'applying', 'paused', 'succeeded', 'failed', 'cancelled']
const targetStates: (GitOpsDeliveryTargetState | '')[] = ['', 'pending', 'prepared', 'applied', 'readback_ok', 'activated', 'failed', 'skipped']

function formatTime(value?: string | null) {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

function stateLevel(state: string): 'success' | 'danger' | 'warning' | 'neutral' | 'info' {
  if (state === 'succeeded' || state === 'activated' || state === 'prepared' || state === 'applied' || state === 'readback_ok') return 'success'
  if (state === 'failed' || state === 'cancelled') return 'danger'
  if (state === 'paused' || state === 'awaiting_approval' || state === 'skipped') return 'warning'
  if (state === 'preparing' || state === 'applying' || state === 'running') return 'info'
  return 'neutral'
}

function stateLabel(t: (key: string) => string, kind: 'batch' | 'target' | 'step', state: string) {
  const map = kind === 'batch' ? deliveryStateLabelKey : kind === 'target' ? targetStateLabelKey : stepStateLabelKey
  return t(`gitOpsDeliveries.${kind}States.${map[state] ?? 'unknown'}`)
}

function DeliveryListRow({ row }: { row: GitOpsDeliveryBatch }) {
  const { t } = useTranslation()
  return (
    <TableRow data-testid="gitops-delivery-row">
      <TableCell>
        <Link className="font-medium hover:underline" to={`/gitops/deliveries/${row.id}`}>
          #{row.id} · {row.manifestId}
        </Link>
        <p className="text-xs text-muted-foreground">{row.uuid}</p>
      </TableCell>
      <TableCell><StatusBadge label={stateLabel(t, 'batch', row.state)} level={stateLevel(row.state)} /></TableCell>
      <TableCell>{row.mode === 'approval' ? t('gitOpsDeliveries.mode.approval') : t('gitOpsDeliveries.mode.auto')}</TableCell>
      <TableCell className="tabular-nums">{row.approvalId ? `#${row.approvalId}` : '—'}</TableCell>
      <TableCell className="text-xs text-muted-foreground">{formatTime(row.updatedAt)}</TableCell>
      <TableCell><Link className="text-muted-foreground hover:text-foreground" to={`/gitops/deliveries/${row.id}`} aria-label={t('gitOpsDeliveries.open')}><ChevronRight aria-hidden className="size-4" /></Link></TableCell>
    </TableRow>
  )
}

function ProgressSummary({ targets }: { targets: GitOpsDeliveryTarget[] }) {
  const { t } = useTranslation()
  const count = targets.length
  const succeeded = targets.filter((item) => item.state === 'activated' || item.state === 'readback_ok').length
  const failed = targets.filter((item) => item.state === 'failed').length
  const skipped = targets.filter((item) => item.state === 'skipped').length
  const percent = count ? Math.round((succeeded / count) * 100) : 0
  return (
    <div className="space-y-2" data-testid="delivery-progress">
      <div className="flex flex-wrap justify-between gap-2 text-xs text-muted-foreground">
        <span>{t('gitOpsDeliveries.progress', { succeeded, total: count })}</span>
        <span>{failed ? t('gitOpsDeliveries.failedCount', { count: failed }) : ''}{skipped ? ` · ${t('gitOpsDeliveries.skippedCount', { count: skipped })}` : ''}</span>
      </div>
      <div className="h-2 overflow-hidden rounded-full bg-muted"><div className="h-full rounded-full bg-primary transition-all" style={{ width: `${percent}%` }} /></div>
    </div>
  )
}

function StepsTable({ steps }: { steps: GitOpsDeliveryStep[] }) {
  const { t } = useTranslation()
  if (steps.length === 0) return <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.stepsEmpty')}</p>
  return (
    <Table>
      <TableHeader><TableRow><TableHead>{t('gitOpsDeliveries.step')}</TableHead><TableHead>{t('common.status')}</TableHead><TableHead>{t('gitOpsDeliveries.attempt')}</TableHead><TableHead>{t('gitOpsDeliveries.failureReason')}</TableHead><TableHead>{t('gitOpsDeliveries.receipt')}</TableHead></TableRow></TableHeader>
      <TableBody>{steps.map((step) => <TableRow key={step.id}>
        <TableCell>{t(`gitOpsDeliveries.stepNames.${step.name}`, { defaultValue: step.name })}</TableCell>
        <TableCell><StatusBadge label={stateLabel(t, 'step', step.state)} level={stateLevel(step.state)} /></TableCell>
        <TableCell className="tabular-nums">{step.attempt}</TableCell>
        <TableCell className="max-w-64 whitespace-normal text-xs text-destructive">{step.error || step.errorCode || '—'}</TableCell>
        <TableCell className="max-w-64 whitespace-normal text-xs text-muted-foreground">{step.receipt || '—'}</TableCell>
      </TableRow>)}</TableBody>
    </Table>
  )
}

function EventList({ events, error }: { events: GitOpsDeliveryEvent[]; error: boolean }) {
  const { t } = useTranslation()
  if (error) return <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.eventsUnavailable')}</p>
  if (events.length === 0) return <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.eventsEmpty')}</p>
  return <ol className="space-y-2" data-testid="delivery-events">{events.map((event, index) => <li key={String(event.id ?? index)} className="rounded border border-border px-3 py-2 text-sm">
    <div className="flex flex-wrap justify-between gap-2"><strong>{event.type || event.action || t('gitOpsDeliveries.auditEvent')}</strong><span className="text-xs text-muted-foreground">{formatTime(event.createdAt || event.timestamp)}</span></div>
    {event.message ? <p className="mt-1 text-muted-foreground">{event.message}</p> : null}
  </li>)}</ol>
}

function PauseDialog({ onClose, onSubmit, pending }: { onClose: () => void; onSubmit: (reason: string) => void; pending: boolean }) {
  const { t } = useTranslation()
  const [reason, setReason] = useState('')
  return <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" role="dialog" aria-modal="true" aria-label={t('gitOpsDeliveries.pauseTitle')}>
    <div className="w-full max-w-md space-y-4 rounded-lg bg-background p-5 shadow-lg"><h2 className="text-base font-semibold">{t('gitOpsDeliveries.pauseTitle')}</h2><p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.pauseHint')}</p><Textarea aria-label={t('gitOpsDeliveries.pauseReason')} value={reason} onChange={(event) => setReason(event.target.value)} placeholder={t('gitOpsDeliveries.pauseReasonPlaceholder')} /><div className="flex justify-end gap-2"><Button variant="outline" onClick={onClose}>{t('common.cancel')}</Button><Button disabled={pending || !reason.trim()} onClick={() => onSubmit(reason.trim())}>{pending ? t('common.saving') : t('gitOpsDeliveries.pause')}</Button></div></div>
  </div>
}

function ReclaimDialog({ preview, onClose, onConfirm, pending }: { preview: { previewId: string; eligible: boolean; reason?: string; targetId: number }; onClose: () => void; onConfirm: () => void; pending: boolean }) {
  const { t } = useTranslation()
  return <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" role="dialog" aria-modal="true" aria-label={t('gitOpsDeliveries.reclaimTitle')}>
    <div className="w-full max-w-md space-y-4 rounded-lg bg-background p-5 shadow-lg"><h2 className="text-base font-semibold">{t('gitOpsDeliveries.reclaimTitle')}</h2><p className="text-sm text-muted-foreground">{preview.eligible ? t('gitOpsDeliveries.reclaimEligible', { target: preview.targetId }) : preview.reason || t('gitOpsDeliveries.reclaimIneligible')}</p><div className="flex justify-end gap-2"><Button variant="outline" onClick={onClose}>{t('common.cancel')}</Button><Button variant="destructive" disabled={!preview.eligible || pending} onClick={onConfirm}>{pending ? t('common.saving') : t('gitOpsDeliveries.reclaimConfirm')}</Button></div></div>
  </div>
}

function DeliveryDetail({ id, canWrite, canReclaim }: { id: number; canWrite: boolean; canReclaim: boolean }) {
  const { t } = useTranslation()
  const orderQ = useGitOpsDelivery(id)
  const order = orderQ.data
  const targetQ = useGitOpsDeliveryTargets(id, { page: 1, pageSize: 100 })
  const stepsQ = useGitOpsDeliverySteps(id)
  const eventsQ = useGitOpsDeliveryEvents(id)
  const approvalQ = useApproval(order?.approvalId ?? null)
  const pause = usePauseGitOpsDelivery()
  const resume = useResumeGitOpsDelivery()
  const reclaimPreview = useReclaimPreview()
  const reclaimConfirm = useConfirmReclaim()
  const [pauseOpen, setPauseOpen] = useState(false)
  const [resumeMode, setResumeMode] = useState<'retry_failed' | 'skip_failed'>('retry_failed')
  const [reclaim, setReclaim] = useState<{ previewId: string; eligible: boolean; reason?: string; targetId: number } | null>(null)
  const [targetFilter, setTargetFilter] = useState<GitOpsDeliveryTargetState | ''>('')
  const targets = useMemo(() => (targetQ.data?.items ?? []).filter((target) => !targetFilter || target.state === targetFilter), [targetQ.data?.items, targetFilter])

  if (orderQ.isPending || !order) return orderQ.isError ? <p role="alert" className="text-sm text-destructive">{t('gitOpsDeliveries.loadFailed')}</p> : <PageSkeleton aria-label={t('common.loading')} />
  const failed = targets.filter((target) => target.state === 'failed').length
  const canPause = canWrite && ['pending', 'approved', 'preparing', 'applying'].includes(order.state)
  const canResume = canWrite && order.state === 'paused'
  const doPause = async (reason: string) => { try { await pause.mutateAsync({ id, reason }); toast.success(t('gitOpsDeliveries.pauseSuccess')); setPauseOpen(false) } catch { toast.error(t('common.error')) } }
  const doResume = async () => { try { await resume.mutateAsync({ id, mode: resumeMode }); toast.success(t('gitOpsDeliveries.resumeSuccess')); } catch { toast.error(t('common.error')) } }
  const previewTarget = async (target: GitOpsDeliveryTarget) => { try { const data = await reclaimPreview.mutateAsync({ manifestId: order.manifestId, targetId: target.targetId }); setReclaim({ ...data, targetId: target.targetId }) } catch { toast.error(t('gitOpsDeliveries.reclaimFailed')) } }
  const confirmReclaim = async () => { if (!reclaim) return; try { await reclaimConfirm.mutateAsync({ previewId: reclaim.previewId }); toast.success(t('gitOpsDeliveries.reclaimAccepted')); setReclaim(null) } catch { toast.error(t('gitOpsDeliveries.reclaimFailed')) } }

  return <div className="space-y-4" data-testid="gitops-delivery-detail">
    <Panel bodyClassName="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3"><div className="min-w-0"><div className="flex flex-wrap items-center gap-2"><GitBranch aria-hidden className="size-4 text-primary" /><h2 className="text-base font-semibold">#{order.id} · {order.manifestId}</h2><StatusBadge label={stateLabel(t, 'batch', order.state)} level={stateLevel(order.state)} /></div><p className="mt-1 break-all text-xs text-muted-foreground">{order.uuid}</p></div><div className="flex flex-wrap gap-2"><Button variant="outline" size="sm" onClick={() => { void orderQ.refetch(); void targetQ.refetch() }} disabled={orderQ.isFetching}><RefreshCw aria-hidden className={orderQ.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}</Button>{canPause ? <Button size="sm" variant="outline" data-testid="delivery-pause" onClick={() => setPauseOpen(true)}><PauseCircle aria-hidden />{t('gitOpsDeliveries.pause')}</Button> : null}{canResume ? <Button size="sm" onClick={() => void doResume()} disabled={resume.isPending}><PlayCircle aria-hidden />{t('gitOpsDeliveries.resume')}</Button> : null}</div></div>
      <div className="grid gap-3 text-sm sm:grid-cols-2 lg:grid-cols-4"><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.manifest')}</p><code className="break-all">{order.manifestId}</code></div><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.mode.label')}</p><p>{order.mode === 'approval' ? t('gitOpsDeliveries.mode.approval') : t('gitOpsDeliveries.mode.auto')}</p></div><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.createdAt')}</p><p>{formatTime(order.createdAt)}</p></div><div><p className="text-xs text-muted-foreground">{t('gitOpsDeliveries.updatedAt')}</p><p>{formatTime(order.updatedAt)}</p></div></div>
      {order.pauseReason ? <div className="rounded border border-[color:var(--warning-line)] bg-[color:var(--warning-weak)] px-3 py-2 text-sm" data-testid="delivery-pause-reason"><strong>{t('gitOpsDeliveries.pauseReason')}：</strong>{order.pauseReason}</div> : null}
      {order.state === 'paused' && canWrite ? <div className="flex flex-wrap items-center gap-2 rounded border border-border px-3 py-2"><span className="text-sm">{t('gitOpsDeliveries.resumeMode')}</span><NativeSelect aria-label={t('gitOpsDeliveries.resumeMode')} value={resumeMode} onChange={(event) => setResumeMode(event.target.value as typeof resumeMode)}><option value="retry_failed">{t('gitOpsDeliveries.retryFailed')}</option><option value="skip_failed">{t('gitOpsDeliveries.skipFailed')}</option></NativeSelect><span className="text-xs text-muted-foreground">{t('gitOpsDeliveries.failedCount', { count: failed })}</span></div> : null}
      {approvalQ.data ? <div className="flex flex-wrap items-center gap-2 rounded border border-border px-3 py-2 text-sm" data-testid="delivery-approval"><ShieldCheck aria-hidden className="size-4 text-primary" /><span>{t('gitOpsDeliveries.approval')}</span><strong>#{approvalQ.data.id}</strong><StatusBadge label={t(`approvals.status${approvalQ.data.status[0]?.toUpperCase() ?? ''}${approvalQ.data.status.slice(1)}`, { defaultValue: approvalQ.data.status })} level={stateLevel(approvalQ.data.status)} /><Link className="text-primary hover:underline" to="/approvals">{t('gitOpsDeliveries.openApproval')}</Link></div> : order.approvalId ? <div className="text-sm text-muted-foreground">{t('gitOpsDeliveries.approvalLoading', { id: order.approvalId })}</div> : null}
      <ProgressSummary targets={targetQ.data?.items ?? []} />
    </Panel>

    <Panel title={t('gitOpsDeliveries.targetsTitle')} bodyClassName="space-y-3"><div className="flex flex-wrap justify-between gap-2"><NativeSelect aria-label={t('gitOpsDeliveries.targetFilter')} value={targetFilter} onChange={(event) => setTargetFilter(event.target.value as GitOpsDeliveryTargetState | '')}>{targetStates.map((state) => <option key={state || 'all'} value={state}>{state ? stateLabel(t, 'target', state) : t('common.all')}</option>)}</NativeSelect><span className="text-xs text-muted-foreground">{t('gitOpsDeliveries.targetTotal', { count: targetQ.data?.total ?? 0 })}</span></div>{targetQ.isError ? <p role="alert" className="text-sm text-destructive">{t('gitOpsDeliveries.targetsFailed')}</p> : targets.length === 0 ? <p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.targetsEmpty')}</p> : <Table><TableHeader><TableRow><TableHead>{t('gitOpsDeliveries.target')}</TableHead><TableHead>{t('common.status')}</TableHead><TableHead>{t('gitOpsDeliveries.currentStep')}</TableHead><TableHead>{t('gitOpsDeliveries.retryCount')}</TableHead><TableHead>{t('gitOpsDeliveries.failureReason')}</TableHead><TableHead>{t('gitOpsDeliveries.actions')}</TableHead></TableRow></TableHeader><TableBody>{targets.map((target) => <TableRow key={target.id}><TableCell className="tabular-nums">#{target.targetId}</TableCell><TableCell><StatusBadge label={stateLabel(t, 'target', target.state)} level={stateLevel(target.state)} /></TableCell><TableCell>{target.currentStep || '—'}</TableCell><TableCell className="tabular-nums">{target.retryCount}</TableCell><TableCell className="max-w-64 whitespace-normal text-xs text-destructive">{target.lastError || '—'}</TableCell><TableCell>{canReclaim && (target.state === 'activated' || target.state === 'readback_ok') ? <Button size="sm" variant="outline" onClick={() => void previewTarget(target)} disabled={reclaimPreview.isPending}><RotateCcw aria-hidden />{t('gitOpsDeliveries.reclaim')}</Button> : '—'}</TableCell></TableRow>)}</TableBody></Table>}</Panel>

    <Panel title={t('gitOpsDeliveries.stepsTitle')} bodyClassName="overflow-x-auto"><StepsTable steps={stepsQ.data ?? []} /></Panel>
    <Panel title={t('gitOpsDeliveries.eventsTitle')} bodyClassName="space-y-2"><EventList events={eventsQ.data?.items ?? []} error={eventsQ.isError} /></Panel>
    {pauseOpen ? <PauseDialog onClose={() => setPauseOpen(false)} onSubmit={(reason) => void doPause(reason)} pending={pause.isPending} /> : null}
    {reclaim ? <ReclaimDialog preview={reclaim} onClose={() => setReclaim(null)} onConfirm={() => void confirmReclaim()} pending={reclaimConfirm.isPending} /> : null}
  </div>
}

export default function GitOpsDeliveriesPage() {
  const { t } = useTranslation()
  const params = useParams()
  const [searchParams, setSearchParams] = useSearchParams()
  const routeId = params.id ? Number(params.id) : null
  const selectedId = routeId && Number.isSafeInteger(routeId) ? routeId : Number(searchParams.get('deliveryId')) || null
  const [state, setState] = useState('')
  const [page, setPage] = useState(1)
  const loaded = usePermissionsStore((store) => store.loaded)
  const canRead = usePermissionsStore((store) => store.hasPerm('release.read'))
  const canWrite = usePermissionsStore((store) => store.hasPerm('release.write'))
  const canReclaim = usePermissionsStore((store) => store.hasPerm('release.reclaim'))
  const listQ = useGitOpsDeliveries({ state: state || undefined, page, pageSize: 20 })
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!canRead) return <p role="alert" className="p-4 text-sm text-danger-ink">{t('gitOpsDeliveries.denied')}</p>
  const rows = listQ.data?.items ?? []
  const total = listQ.data?.total ?? 0
  const hasSelected = selectedId != null
  return <PageShell>
    <PageHeader title={t('nav.gitOpsDeliveries')} count={total} description={t('gitOpsDeliveries.description')} actions={<Button variant="outline" size="sm" disabled={listQ.isFetching} onClick={() => { void listQ.refetch() }}><RefreshCw aria-hidden className={listQ.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}</Button>} />
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.35fr)]">
      <Panel title={t('gitOpsDeliveries.listTitle')} bodyClassName="space-y-3"><NativeSelect aria-label={t('gitOpsDeliveries.stateFilter')} value={state} onChange={(event) => { setState(event.target.value); setPage(1) }}>{states.map((value) => <option key={value || 'all'} value={value}>{value ? stateLabel(t, 'batch', value) : t('common.all')}</option>)}</NativeSelect>{listQ.isError ? <p role="alert" className="text-sm text-destructive">{t('gitOpsDeliveries.loadFailed')}</p> : listQ.isPending ? <p className="text-sm text-muted-foreground">{t('common.loading')}</p> : rows.length === 0 ? <p className="text-sm text-muted-foreground" data-testid="gitops-deliveries-empty">{t('gitOpsDeliveries.empty')}</p> : <Table><TableHeader><TableRow><TableHead>{t('gitOpsDeliveries.batch')}</TableHead><TableHead>{t('common.status')}</TableHead><TableHead>{t('gitOpsDeliveries.mode.label')}</TableHead><TableHead>{t('gitOpsDeliveries.approval')}</TableHead><TableHead>{t('gitOpsDeliveries.updatedAt')}</TableHead><TableHead /></TableRow></TableHeader><TableBody>{rows.map((row) => <DeliveryListRow key={row.id} row={row} />)}</TableBody></Table>}{total > rows.length ? <div className="flex justify-between gap-2 text-xs"><Button size="sm" variant="outline" disabled={page <= 1} onClick={() => setPage((value) => value - 1)}>{t('common.prevPage')}</Button><span className="self-center">{page}</span><Button size="sm" variant="outline" disabled={rows.length < 20} onClick={() => setPage((value) => value + 1)}>{t('common.nextPage')}</Button></div> : null}</Panel>
      <div>{hasSelected ? <DeliveryDetail id={selectedId!} canWrite={canWrite} canReclaim={canReclaim} /> : <Panel bodyClassName="flex min-h-64 flex-col items-center justify-center gap-2 text-center"><CheckCircle2 aria-hidden className="size-8 text-muted-foreground" /><p className="text-sm text-muted-foreground">{t('gitOpsDeliveries.chooseHint')}</p></Panel>}</div>
    </div>
    {selectedId && !routeId ? <button className="sr-only" onClick={() => { searchParams.delete('deliveryId'); setSearchParams(searchParams) }}>{t('gitOpsDeliveries.close')}</button> : null}
  </PageShell>
}
