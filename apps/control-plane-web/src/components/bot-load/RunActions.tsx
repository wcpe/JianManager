import { RunTrace } from './RunTrace'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Activity, ChevronRight } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { useBotStressSessions, useStartBotStressSession, useStopBotStressSession, type BotStressSession } from '@/api/bots'
import { usePermissionsStore } from '@/stores/permissions'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { RunProgress, RunState } from '@/components/views/bot-load/RunSummary'
import { QuickLoadDialog } from './QuickLoadDialog'

export function RunActions({ run }: { run: BotStressSession }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const canManage = usePermissionsStore(s => s.hasPerm('bot.manage'))
  const [confirm, setConfirm] = useState(false)
  const [resume, setResume] = useState(false)
  const stop = useStopBotStressSession()
  const start = useStartBotStressSession()
  const state = run.runState || run.status
  const canStart = canManage && ['pending', 'ready'].includes(state)
  const canStop = canManage && ['running', 'starting', 'degraded'].includes(state)
  const onError = (error: unknown) => toast.error(
    (error as { response?: { data?: { message?: string } } })?.response?.data?.message || t('bots.stressActionFailed'))
  return <div className="flex flex-wrap items-center justify-end gap-1.5">
    <Button variant="outline" size="sm" asChild>
      <Link to={'/bots/sessions/' + run.id + '?tab=overview'}>{t('bots.detail')}</Link>
    </Button>
    {canStart && (run.schemaVersion === 2 ? <>
      <Button size="sm" onClick={() => setResume(true)}>{t('botOps.resume')}</Button>
      {resume && <QuickLoadDialog existing={run} onClose={() => setResume(false)} onStarted={id => navigate('/bots/sessions/' + id + '?tab=overview')} />}
    </> : <Button size="sm" disabled={start.isPending} onClick={() => start.mutate(run.id, { onError })}>{t('bots.startSession')}</Button>)}
    {canStop && <>
      <Button variant="outline" size="sm" onClick={() => setConfirm(true)}>{t('bots.stopSession')}</Button>
      <DangerConfirm open={confirm} onCancel={() => setConfirm(false)} title={t('botOps.stopTitle', { id: run.id })}
        description={t('botOps.stopHint', { name: run.name || run.namePrefix, target: run.instanceName || '#' + run.instanceId, count: run.count })}
        pending={stop.isPending} confirmLabel={t('botOps.stopConfirm')}
        onConfirm={() => stop.mutate(run.id, { onError, onSuccess: () => { setConfirm(false); toast.success(t('botOps.stopSent')) } })} />
    </>}
  </div>
}

/** 只订阅当前视图所需的最近会话。实例面板保持原有终端与分栏。 */
export function ActiveRuns({ instanceId }: { instanceId?: number }) {
  const { t } = useTranslation()
  const { data, isError, refetch } = useBotStressSessions({ instanceId, runState: 'active', pageSize: instanceId ? 1 : 2 })
  const href = '/bots?tab=sessions' + (instanceId ? '&instanceId=' + instanceId : '')
  if (isError) return <Button variant="outline" size="sm" onClick={() => void refetch()}>{t('botsLoad.sessionsLoadFailed')} · {t('common.refresh')}</Button>
  // 旧面板会忽略新增筛选参数。不要把历史会话或其他服的操作按钮放在本服运行区。
  const active = (data?.items ?? []).filter(run =>
    (!instanceId || run.instanceId === instanceId) && ['starting', 'running', 'degraded', 'stopping', 'cancelling'].includes(run.runState || run.status))
  if (!data || !active.length) return instanceId ? <Link className="text-xs text-primary" to={href}>{t('botOps.history')} →</Link> : null
  return <section data-testid="active-runs" className="@container/runs rounded-xl border bg-card px-3 py-2.5">
    <div className="flex items-center justify-between gap-2 text-xs">
      <h3 className="flex items-center gap-2 font-medium"><Activity className="size-4 text-primary" />{t('botOps.live', { count: active.length === data.items.length ? data.total : active.length })}</h3>
      <Link className="inline-flex items-center gap-1 text-primary hover:underline" to={href}>{t('botOps.history')}<ChevronRight className="size-3.5" /></Link>
    </div>
    {active.map(run => <div key={run.id} className="mt-2 grid grid-cols-[minmax(0,1fr)_auto] items-center gap-2 border-t pt-2 @min-[640px]/runs:grid-cols-[minmax(0,1fr)_auto_1fr_auto]">
      <div className="min-w-0">
        <p className="truncate text-sm font-medium" title={run.name}>{run.name || run.namePrefix}</p>
        <p className="truncate text-xs text-muted-foreground">#{run.id} · {run.instanceName || '#' + run.instanceId}</p>
      </div>
      <div className="justify-self-end"><RunState run={run} /></div>
      <RunProgress run={run} compact />
      <RunActions run={run} />
      <RunTrace run={run} expanded={!!instanceId} />
    </div>)}
  </section>
}
