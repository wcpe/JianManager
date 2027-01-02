import { customEndpoint, targetGate } from '@/lib/bot-load/target-gate'
import { TargetNotice } from '@/components/bot-load/TargetNotice'
import { useBotEntry } from '@/lib/bot-load/use-bot-entry'
import { BotEntry } from './BotEntry'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { CheckCircle2, Server, Zap } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { useInstance } from '@/api/instances'
import { useNode } from '@/api/nodes'
import { useBotLoadNodes, useCreateBotLoadRun, usePreflightBotLoadRun, useStartBotLoadRun, type BotLoadPreflightResult, type CreateBotLoadRunRequest } from '@/api/botLoad'
import type { BotStressSession } from '@/api/bots'
import { validateHost } from '@/lib/shared/form-validation'
import { suggestBotServer } from '@/lib/bots/bot-list'
import { validateConnection, validateLoadProfile } from '@/lib/bot-load/bot-load-validation'
import { isPlanTokenFresh } from '@/lib/bot-load/bot-load-draft'
import { useFreshPlan } from '@/lib/bot-load/use-fresh-plan'
import { InstancePicker } from '@/components/instances/InstancePicker'

interface Props {
  instanceId?: number
  existing?: BotStressSession
  onClose: () => void
  onStarted: (id: number) => void
}

export function QuickLoadButton({ instanceId, onStarted, group }: { instanceId?: number; onStarted?: (id: number) => void; group?: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return <>
    <Button variant={group ? 'outline' : 'default'} size={group ? 'xs' : instanceId ? 'sm' : 'default'} onClick={() => setOpen(true)}>
      <Zap className="size-4" />{t(group ? 'botOps.groupQuick' : 'botOps.quick')}
    </Button>
    {open && <QuickLoadDialog instanceId={instanceId} onClose={() => setOpen(false)} onStarted={(id) => onStarted?.(id)} />}
  </>
}

export function QuickLoadDialog({ instanceId, existing, onClose, onStarted }: Props) {
  const { t } = useTranslation()
  const [target, setTarget] = useState(existing?.instanceId ?? instanceId ?? null)
  const { data, isError } = useInstance(target ?? 0)
  // useInstance 在换目标时保留上一条结果，不能把旧端口带到新目标。
  const instance = data?.id === target ? data : undefined
  const node = useNode(instance?.nodeId ?? 0)
  const [server, setServer] = useState<string>()
  const [port, setPort] = useState<string>()
  const [prefix, setPrefix] = useState(() => 'jm' + Date.now().toString(36).slice(-2))
  const [count, setCount] = useState('1')
  const [duration, setDuration] = useState('60')
  const [version, setVersion] = useState('')
  // 保存的是不可变快照。重试预检复用会话，返回编辑时废弃旧计划。
  const [saved, setSaved] = useState<{ id: number; payload: CreateBotLoadRunRequest }>()
  const [plan, setPlan] = useState<BotLoadPreflightResult>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const create = useCreateBotLoadRun()
  const check = usePreflightBotLoadRun()
  const start = useStartBotLoadRun()
  const runId = existing?.id ?? saved?.id
  const entry = useBotEntry(target, !runId)
  const [transfer, setTransfer] = useState(false)
  const route = entry.route
  const transferCommand = transfer && route ? '/server ' + route.alias : undefined
  const capacity = useBotLoadNodes(target, !runId)
  const available = route?.localNodeId
    ? capacity.data?.items.find(item => item.nodeId === route.localNodeId)?.availableBots
    : capacity.data?.availableCapacity
  const suggested = suggestBotServer(node.data, instance?.serverPort)
  const config = entry.proxyId
    ? { server: route?.server ?? '', port: route ? String(route.port) : '' }
    : { server: server ?? node.data?.host ?? '', port: port ?? String(suggested.port) }
  const connection = { server: config.server.trim(), port: Number(config.port), auth: 'offline' as const,
    ...(version.trim() && { version: version.trim() }),
    ...(route && { proxyId: route.proxyId, proxyAlias: route.alias }),
  }
  const profile = { type: 'stable' as const, targetBots: Number(count), rampUpSeconds: 0, durationSeconds: Number(duration) }
  const invalid = validateLoadProfile(profile).length > 0 || profile.targetBots > 5000 || (!route && !!validateHost(connection.server))
    || validateConnection({ ...connection, namePrefix: prefix }).length > 0 || !/^[A-Za-z0-9_]{1,4}$/.test(prefix)
  const snapshot = existing ?? saved?.payload
  const endpoint = snapshot?.config ?? connection
  const custom = !endpoint.proxyId && !!node.data && customEndpoint(
    endpoint.server ?? '', endpoint.port ?? 0, node.data.host, suggested.port,
  )
  const gate = targetGate(isError ? undefined : instance?.status, custom)
  const blocked = gate === 'blocked' || gate === 'unknown'
  const name = existing?.instanceName || instance?.name || '#' + target
  const fresh = useFreshPlan(plan?.expiresAt)
  const scheduled = snapshot?.commandSchedule?.commands?.find(c => c.command.startsWith('/server '))?.command
  const approved = !!plan?.ready && !!plan.planToken && !plan.blockers?.length && fresh
  const submit = async () => {
    if (busy || !target || blocked) return
    setBusy(true)
    setError('')
    let failure = approved ? 'botsLoad.startFailed' : runId ? 'botsLoad.preflightFailed' : 'botsLoad.saveRunFailed'
    try {
      if (approved && runId && plan?.planToken) {
        if (!isPlanTokenFresh(plan.expiresAt ?? null)) {
          setError(t('botsLoad.needFreshPreflight'))
          return
        }
        await start.mutateAsync({ id: runId, planToken: plan.planToken })
        toast.success(t('botsLoad.startOk'))
        onClose()
        onStarted(runId)
        return
      }
      setPlan(undefined)
      let id = runId
      if (!id) {
        if (invalid || !instance || entry.blocked) return
        const payload: CreateBotLoadRunRequest = {
          instanceId: target, name: t('botOps.runName', { prefix }), namePrefix: prefix,
          count: profile.targetBots, config: connection, loadProfile: profile,
          ...(transferCommand ? {
            commandSchedule: { durationMs: 5000, commands: [{ id: 'join_backend', atMs: 3000, command: transferCommand }] },
          } : { behavior: 'idle' as const }),
        }
        id = (await create.mutateAsync(payload)).id
        setSaved({ id, payload })
      }
      failure = 'botsLoad.preflightFailed'
      const result = await check.mutateAsync({ id })
      if (result.runId !== id) throw new Error()
      setPlan(result)
    } catch (e) {
      setPlan(undefined)
      const message = (e as { response?: { data?: { message?: string } } })?.response?.data?.message
      setError(message || t(failure))
    } finally {
      setBusy(false)
    }
  }

  const edit = () => {
    setSaved(undefined)
    setPlan(undefined)
    setError('')
  }

  return <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose() }}>
    <DialogContent className={cn(scrollableDialogContentClass, 'sm:max-w-lg')} data-testid="quick-load">
      <DialogHeader>
        <DialogTitle>{t(existing ? 'botOps.resume' : 'botOps.quick')}</DialogTitle>
        <DialogDescription>{t(existing ? 'botOps.resumeHint' : 'botPath.hint')}</DialogDescription>
      </DialogHeader>
      <ScrollableDialogBody className="space-y-4 py-1 text-sm">
        {target != null && <TargetNotice gate={gate} />}
        {snapshot ? (
          <div className="space-y-2 rounded-xl border bg-muted/30 p-3">
            <div className="flex items-center gap-2 font-medium"><Server className="size-4" />{name} · #{runId}</div>
            <p className="break-all">{snapshot.name || snapshot.namePrefix} · {snapshot.count} Bot</p>
            {snapshot.config?.proxyId && <p>{t('botPath.entry')} #{snapshot.config.proxyId} → {snapshot.config.proxyAlias}</p>}
            {scheduled && <p className="font-mono text-primary">{scheduled}</p>}
            {scheduled && <p className="text-xs text-status-warning">{t('botPath.delay')}</p>}
            {snapshot.config?.server && <p className="break-all font-mono text-xs">{snapshot.config.server}:{snapshot.config.port}</p>}
            {snapshot.config?.version && <p>MC {snapshot.config.version}</p>}
            {snapshot.loadProfile?.type === 'stable' && <p>{t('botOps.timing', { duration: snapshot.loadProfile.durationSeconds })}</p>}
          </div>
        ) : (
          <fieldset disabled={busy} className="min-w-0 space-y-4">
            {instanceId ? <div className="flex items-center gap-2 font-medium"><Server className="size-4 text-primary" />{name}</div>
              : <InstancePicker value={target} valueLabel={instance?.name} disabled={busy} placeholder={t('bots.selectInstance')}
                  onChange={(id) => {
                    entry.select(null)
                    setTransfer(false)
                    setVersion('')
                    setTarget(id)
                    setPort(undefined)
                    setServer(undefined)
                    setError('')
                  }} />}
            {target && !instance && <p>{t(isError ? 'botOps.targetError' : 'common.loading')}</p>}
            {instance && <>
              <BotEntry entry={entry} disabled={busy} onChange={() => { setTransfer(false); setError('') }} />
              {route?.ready && <label className="flex items-center gap-2 text-sm">
                <Checkbox checked={transfer} disabled={busy} onCheckedChange={v => setTransfer(v === true)} />
                {t('botPath.switch', { alias: route.alias })}
              </label>}
              <div className="grid grid-cols-[minmax(0,1fr)_6rem] gap-3">
                <label className="space-y-1">{t('bots.serverAddr')}<Input readOnly={!!entry.proxyId} value={config.server} onChange={e => setServer(e.target.value)} /></label>
                <label className="space-y-1">{t('bots.port')}<Input readOnly={!!entry.proxyId} type="number" min={1} max={65535} value={config.port} onChange={e => setPort(e.target.value)} /></label>
              </div>
              <div className="space-y-2 rounded-xl border bg-muted/25 p-3">
                <div className="flex flex-wrap justify-between gap-1">
                  <label htmlFor="quick-count" className="font-medium">{t('botsLoad.targetBots')}</label>
                  <span className="text-xs text-muted-foreground">{t('opsDetail.engineCapacity')} {available ?? '—'}</span>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {[1, 5, 10, 24].map(n => <Button key={n} size="sm" variant={count === String(n) ? 'default' : 'outline'} aria-pressed={count === String(n)} onClick={() => setCount(String(n))}>{n}</Button>)}
                  <Input id="quick-count" type="number" min={1} max={5000} className="h-8 w-20 flex-1 bg-background" value={count} onChange={e => setCount(e.target.value)} />
                </div>
                {capacity.isError && <p className="text-xs text-destructive">{t('botOps.capacityError')}</p>}
                {available !== undefined && profile.targetBots > available && <p className="text-xs text-status-warning">{t('botOps.lowCapacity')}</p>}
              </div>
              <div className="grid grid-cols-2 gap-3">
                <label className="space-y-1">{t('botsLoad.durationSeconds')}<Input type="number" min={10} max={86400} value={duration} onChange={e => setDuration(e.target.value)} /></label>
                <label className="space-y-1">{t('bots.namePrefix')}<Input maxLength={4} value={prefix} onChange={e => setPrefix(e.target.value)} /></label>
              </div>
              <label className="block space-y-1">{t('botsLoad.mcVersion')}
                <Input data-testid="quick-version" value={version} maxLength={32} onChange={e => setVersion(e.target.value)} />
              </label>
              {invalid && !entry.blocked && !node.isLoading && <p className="text-xs text-destructive" role="alert">{t('botOps.invalid')}</p>}
            </>}
          </fieldset>
        )}
        {plan && <div className="space-y-2" role="status">
          <p className={cn('flex items-center gap-2 font-medium', approved ? 'text-status-success' : 'text-destructive')}>
            {approved && <CheckCircle2 className="size-4" />}
            {t(approved ? 'botsLoad.preflightOk' : plan.ready ? 'botsLoad.needFreshPreflight' : 'botsLoad.preflightBlocked')}
          </p>
          {plan.blockers?.map((issue, i) => <p key={i} className="text-destructive">{issue.message}</p>)}
          {plan.warnings?.map((issue, i) => <p key={i} className="text-status-warning">{issue.message}</p>)}
          {plan.allocations?.map(a => <div key={a.batchId} className="flex justify-between border-b py-1">
            <span>{a.executorNodeName || '#' + a.executorNodeId}</span><strong>{a.plannedCount} Bot</strong>
          </div>)}
          {approved && plan.expiresAt && <p className="text-xs text-muted-foreground">{t('botsLoad.planExpiresAt', { at: new Date(plan.expiresAt).toLocaleTimeString() })}</p>}
        </div>}
        {error && <p role="alert" className="text-destructive">{error}</p>}
        {saved && <p className="text-xs text-muted-foreground">{t('botOps.savedHint')}</p>}
      </ScrollableDialogBody>
      <DialogFooter className="flex-row flex-wrap justify-end gap-1 max-sm:[&>button]:px-2">
        <Button variant="ghost" disabled={busy} onClick={onClose}>{t('common.cancel')}</Button>
        {saved && <Button variant="outline" disabled={busy} onClick={edit}>{t('botOps.edit')}</Button>}
        <Button data-testid="quick-submit" disabled={busy || blocked || (!runId && (!instance || invalid || entry.blocked))} onClick={submit}>
          {t(busy ? 'common.loading' : approved ? 'botOps.start' : runId ? 'botsLoad.runPreflight' : 'botOps.saveCheck')}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
}
