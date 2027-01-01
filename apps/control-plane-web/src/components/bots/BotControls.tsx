import { useTestDraft } from '@/lib/bots/use-test-draft'
import { BotAutomation } from './BotAutomation'
import { BotGame } from './BotGame'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { ArrowRightLeft, CheckCircle2, Send, Users } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { cn } from '@jianmanager/ui'
import { useBot, useBotBatch, useDeleteBot, useBotEvents, useSendBotCommand, type BotInfo } from '@/api/bots'
import { useOnlinePlayers } from '@/api/players'
import { useTopology } from '@/api/topology'
import { usePermissionsStore } from '@/stores/permissions'
import { useBotRouteCheck } from '@/lib/bot-load/use-bot-entry'
import { presenceIndex } from '@/lib/bot-load/use-bot-presence'
import { batchReceipt, managed, normalizedTarget, requestError, validTarget } from '@/lib/bots/bot-control'
import { parseBotConfig } from '@/lib/bots/bot-list'
import { BotDetailDialog } from '@/components/views/bots/BotDetailDialog'
import { BehaviorFields } from '@/components/views/bots/BehaviorFields'
import { RouteResult } from '@/components/bot-load/BotEntry'
import { BotJourney } from '@/components/bot-load/session/BotJourney'
import DangerConfirm from '@/components/views/common/DangerConfirm'

type Action = 'start' | 'stop' | 'delete' | 'set-behavior' | 'send' | 'transfer'
type Receipt = { ok: boolean; message: string }
type Props = { bots: BotInfo[]; batch?: boolean; onClose: () => void }

function username(bot: BotInfo) {
  return parseBotConfig(bot.config).username || bot.name.replace(/[^a-z0-9_]/gi, '').slice(0, 16)
}

/** 两种入口共用一套操作。批量只接收显式选择，不能降级为全量筛选。 */
function Controls({ bots, batch, onClose }: Props) {
  const { t } = useTranslation()
  const [behavior, setBehavior] = useState(batch ? 'idle' : bots[0]?.behavior === 'wander' ? 'roam' : bots[0]?.behavior || 'idle')
  const [target, setTarget] = useState(batch ? '' : bots[0]?.target ?? '')
  const draft = useTestDraft()
  const [mode, setMode] = useState('control')
  const [command, setCommand] = useState('')
  const [destination, setDestination] = useState<number | null>(null)
  const [sentTo, setSentTo] = useState<number>()
  const [pending, setPending] = useState(false)
  const [confirm, setConfirm] = useState<Action>()
  const [receipt, setReceipt] = useState<Receipt>()
  const [failures, setFailures] = useState<string[]>([])
  const mutate = useBotBatch()
  const remove = useDeleteBot()
  const send = useSendBotCommand()
  const client = useQueryClient()
  const canManage = usePermissionsStore(s => s.hasPerm('bot.manage'))
  const canReadRoster = usePermissionsStore(s => s.hasPerm('player.read') || s.hasPerm('instance.read'))
  const networks = usePermissionsStore(s => s.hasPerm('network.read') || s.hasPerm('network.manage'))
  const roster = useOnlinePlayers({ enabled: canReadRoster })
  const players = canReadRoster && !roster.isError ? roster.data : undefined
  const lookup = presenceIndex(players)
  const online = bots.length > 0 && bots.every(b => b.status === 'connected')
  const offline = bots.length > 0 && bots.every(b => ['pending', 'error', 'stopped', 'disconnected'].includes(b.status))
  const owned = bots.some(managed)
  const canWrite = canManage && !owned && bots.length > 0
  const proxyIds = bots.map(b => parseBotConfig(b.config).proxyId)
  const proxyId = proxyIds[0] && proxyIds.every(id => id === proxyIds[0]) ? proxyIds[0] : null
  const network = useTopology({ enabled: networks && !!proxyId })
  const proxy = networks ? network.data?.proxies.find(p => p.id === proxyId) : undefined
  const options = (proxy?.registrations ?? []).filter(r => r.enabled && !r.restricted)
  const reg = options.find(r => r.backendId === destination)
  const route = useBotRouteCheck(destination, proxyId, !!reg && canWrite)
  const checked = route.data
  const sameEndpoint = !!checked && checked.ready && checked.alias === reg?.alias && bots.every(bot => {
    const cfg = parseBotConfig(bot.config)
    return cfg.server === checked.server && cfg.port === checked.port
  })
  const canTransfer = online && sameEndpoint && !route.isFetching && !route.isError && !!reg
  const label = (action: Action) => t('botControl.' + action)
  const names = bots.map(b => b.name).join('、')
  const description = confirm === 'transfer' ? '/server ' + reg?.alias
    : confirm === 'send' ? command.trim()
    : confirm === 'set-behavior' ? t('bots.' + behavior) + ' ' + target : ''
  const run = async (action: Action) => {
    if (!canWrite || pending || new Set(bots.map(b => b.id)).size !== bots.length) return
    if (action === 'start' && !offline) return
    if (action === 'stop' && offline) return
    if (action === 'transfer' && !canTransfer) return
    if (action === 'send' && (!online || !command.trim())) return
    if (action === 'set-behavior' && (!online || !validTarget(behavior, target))) return
    setConfirm(undefined)
    setPending(true)
    setReceipt(undefined)
    setFailures([])
    try {
      if (action === 'send' || action === 'transfer') {
        if (action === 'transfer') {
          const { data, isError } = await route.refetch()
          if (isError || !data?.ready || !checked || data.server !== checked.server || data.port !== checked.port || data.alias !== reg?.alias) {
            setReceipt({ ok: false, message: t('botControl.routeChanged') })
            return
          }
        }
        const text = action === 'transfer' ? '/server ' + reg?.alias : command.trim()
        const errors: string[] = []
        // 控制消息不能复用服端终端。每次最多四个并发请求，只写选中的 Bot。
        for (let offset = 0; offset < bots.length; offset += 4) {
          await Promise.all(bots.slice(offset, offset + 4).map(async bot => {
            try {
              await send.mutateAsync({ id: bot.id, command: text })
            } catch (err) {
              errors.push(bot.name + ' · ' + requestError(err, t('bots.commandFailed')))
            }
          }))
        }
        setFailures(errors)
        if (!errors.length && action === 'send') setCommand('')
        if (action === 'transfer') setSentTo(destination ?? undefined)
        setReceipt({ ok: !errors.length, message: t('botControl.dispatch', { count: bots.length - errors.length, failed: errors.length }) })
        return
      }
      if (!batch && action === 'delete' && bots[0]) {
        await remove.mutateAsync(bots[0].id)
        onClose()
        return
      }
      const result = await mutate.mutateAsync({
        ids: bots.map(b => b.id), action,
        ...(action === 'set-behavior' && { behavior, target: normalizedTarget(behavior, target) }),
      })
      const outcome = batchReceipt(t, result, bots.length)
      setReceipt({ ...outcome, message: label(action) + ' · ' + outcome.message })
      if (outcome.ok && action === 'delete') onClose()
    } catch (err) {
      setReceipt({ ok: false, message: requestError(err, t('bots.batchFailed')) })
    } finally {
      setPending(false)
      void client.invalidateQueries({ queryKey: ['players', 'online'] })
    }
  }
  const request = (action: Action) => {
    if (batch || action === 'stop' || action === 'delete') setConfirm(action)
    else void run(action)
  }
  if (!bots.length) return <p>{t('bots.empty')}</p>
  return <div className="space-y-3 text-sm" data-testid="bot-control">
    <div className="max-h-40 divide-y overflow-y-auto rounded-lg border bg-muted/25 px-3">
      {bots.map(bot => {
        const cfg = parseBotConfig(bot.config)
        const current = lookup({ ...bot, username: username(bot), instanceId: sentTo ?? bot.instanceId })
        return <div key={bot.id} className="flex flex-wrap items-center gap-x-2 gap-y-1 py-2 text-xs">
          {batch && <strong className="break-all">{bot.name}</strong>}
          <span className="text-muted-foreground">{cfg.proxyId ? (proxy?.name || '#' + cfg.proxyId) : cfg.server}:{cfg.port}</span>
          <span>→ {bot.instanceName || proxy?.registrations.find(item => item.backendId === bot.instanceId)?.backend?.name || '#' + bot.instanceId}</span>
          {cfg.version && <span className="text-muted-foreground">MC {cfg.version}</span>}
          <span className={cn('ml-auto font-medium', current?.state === 'arrived' ? 'text-status-success' : 'text-muted-foreground')}>
            {current ? t('botPath.' + current.state, { name: current.name }) : t('bots.status_' + bot.status, bot.status)}
          </span>
          {bot.lastError && <p className="w-full break-all text-destructive">{bot.lastError}</p>}
        </div>
      })}
    </div>
    {owned && <p className="flex flex-wrap gap-2 rounded-lg bg-muted p-3">
      {t('botControl.managed')}
      {bots[0]?.stressSessionId && <Link className="text-primary underline" to={'/bots/sessions/' + bots[0].stressSessionId + '?tab=bots'}>{t('botControl.session')}</Link>}
    </p>}
    {canWrite && <div className="flex flex-wrap gap-1 rounded-lg bg-muted/60 p-1">
      {['control', 'game', 'automation'].map(tab => (
        <Button key={tab} size="sm" variant={tab === mode ? 'outline' : 'ghost'} className="grow px-2"
          disabled={pending} aria-pressed={tab === mode} onClick={() => setMode(tab)}>{t('game.' + tab)}</Button>
      ))}
    </div>}
    {canWrite && mode === 'automation' && <BotAutomation draft={draft} bots={bots} destinations={options} />}
    {canWrite && mode === 'game' && <BotGame bots={bots} />}
    {canWrite && mode === 'control' && <>
      <div className="flex flex-wrap items-center gap-2">
        {offline && <Button disabled={pending} size="sm" onClick={() => request('start')}>{label('start')}</Button>}
        {!offline && <Button disabled={pending} size="sm" variant="outline" onClick={() => request('stop')}>{label('stop')}</Button>}
        <Button className="ml-auto text-destructive" disabled={pending} size="sm" variant="ghost" onClick={() => request('delete')}>{label('delete')}</Button>
      </div>
      {online && <>
        <div className="grid min-w-0 items-start gap-2 sm:grid-cols-[minmax(0,1fr)_auto]">
          <BehaviorFields behavior={behavior} target={target} onTarget={setTarget} onChange={setBehavior}
            players={[...new Set(players?.players.map(p => p.name))]} />
          <Button variant="outline" disabled={pending || !validTarget(behavior, target)} onClick={() => request('set-behavior')}>{label('set-behavior')}</Button>
        </div>
        {proxy && <div className="space-y-2">
          <div className="grid min-w-0 items-center gap-2 sm:grid-cols-[minmax(0,1fr)_auto]">
            <Select value={destination ? String(destination) : ''} onValueChange={v => setDestination(Number(v))} disabled={pending}>
              <SelectTrigger className="w-full" aria-label={t('botPath.target')}><SelectValue placeholder={t('botControl.chooseDestination')} /></SelectTrigger>
              <SelectContent>{options.map(r => <SelectItem key={r.id} value={String(r.backendId)}>
                {r.alias}{r.backend?.name !== r.alias && ' · ' + (r.backend?.name || '#' + r.backendId)}
              </SelectItem>)}</SelectContent>
            </Select>
            <Button variant="outline" disabled={!canTransfer || pending} onClick={() => request('transfer')}><ArrowRightLeft className="size-4" />{label('transfer')}</Button>
          </div>
          {reg && <RouteResult check={route} />}
          {reg && checked?.ready && !sameEndpoint && <p className="text-xs text-destructive">{t('botControl.routeChanged')}</p>}
        </div>}
        {!proxyId && <p className="text-xs text-muted-foreground">{t('botControl.noProxy')}</p>}
        <form className="flex gap-2" onSubmit={e => { e.preventDefault(); request('send') }}>
          <Input value={command} onChange={e => setCommand(e.target.value)} disabled={pending} maxLength={256}
            placeholder={t('bots.commandPlaceholder')} aria-label={t('bots.commandPlaceholder')} />
          <Button type="submit" disabled={pending || !command.trim()}><Send className="size-4" />{t('bots.sendCommand')}</Button>
        </form>
        <p className="text-xs text-muted-foreground">{t('botControl.deliveryHint')}</p>
      </>}
      {!online && !offline && <p className="text-xs text-muted-foreground">{t('botControl.mixed')}</p>}
      {receipt && <div role="status" className={cn('space-y-1 rounded-lg border p-2 text-xs', receipt.ok ? 'text-status-success' : 'text-destructive')}>
        <span className="flex items-center gap-1">{receipt.ok && <CheckCircle2 className="size-4" />}{receipt.message}</span>
        {failures.map((line, i) => <p key={i} className="break-all">{line}</p>)}
      </div>}
      <DangerConfirm open={!!confirm} disabled={confirm === 'start' ? !offline : confirm === 'stop' ? offline : confirm === 'delete' ? false : !online || (confirm === 'transfer' && !canTransfer)} onCancel={() => setConfirm(undefined)} pending={pending}
        title={t('botControl.confirm', { action: confirm && label(confirm), count: bots.length })}
        description={[names, description].filter(Boolean).join(' · ')}
        confirmLabel={confirm ? label(confirm) : undefined} onConfirm={() => { if (confirm) void run(confirm) }} />
    </>}
  </div>
}

export function BotConsole({ id, onClose }: { id: number; onClose: () => void }) {
  const { t } = useTranslation()
  const { data: bot, isError } = useBot(id)
  const realtime = useBotEvents(bot && !['stopped', 'disconnected'].includes(bot.status) ? id : null)
  const [showJourney, setShowJourney] = useState(false)
  const canRead = usePermissionsStore(s => s.hasPerm('log.read'))
  return <BotDetailDialog botId={id} bot={bot} onOpenChange={open => { if (!open) onClose() }} realtime={realtime}>
    {isError ? <p role="alert">{t('botControl.loadError')}</p> : !bot ? t('common.loading') : <>
      <Controls bots={[bot]} onClose={onClose} />
      {canRead && !managed(bot) && <Button size="sm" variant="outline" onClick={() => setShowJourney(true)}>{t('botPath.journey')}</Button>}
      {showJourney && canRead && <BotJourney name={username(bot)} window={{ startedAt: bot.createdAt,
        stoppedAt: bot.status === 'stopped' ? bot.updatedAt : undefined }} onClose={() => setShowJourney(false)} />}
    </>}
  </BotDetailDialog>
}

export function SelectionControls({ bots, onClose }: Props) {
  const { t } = useTranslation()
  return <Dialog open onOpenChange={open => { if (!open) onClose() }}>
    <DialogContent className={cn(scrollableDialogContentClass, 'sm:max-w-xl')}>
      <DialogHeader>
        <DialogTitle className="flex gap-2"><Users className="size-5" />{t('botControl.batch')}</DialogTitle>
        <DialogDescription>{t('botControl.scope', { count: bots.length })}</DialogDescription>
      </DialogHeader>
      <ScrollableDialogBody className="py-1"><Controls bots={bots} batch onClose={onClose} /></ScrollableDialogBody>
    </DialogContent>
  </Dialog>
}
