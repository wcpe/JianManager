import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { ArrowDown, ArrowLeft, ArrowRight, ArrowUp, Crosshair, Hand, RefreshCw, Square } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import type { BotInfo } from '@/api/bots'
import { act, cancel, forSelection, readGame, report, start, type GameAction, type GameSnapshot, type GameWindow, type Point } from '@/api/botGame'
import { requestError } from '@/lib/bots/bot-control'
import { actionSummary, movementQueue, sensitive, walkInput } from '@/lib/bots/test-steps'
import DangerConfirm from '@/components/views/common/DangerConfirm'

type Send = (action: GameAction, focusOnly?: boolean) => void
type Target = { action: GameAction; targets: BotInfo[]; state: GameSnapshot; navigate?: boolean }

function GameMap({ state, onPoint }: { state: GameSnapshot; onPoint: (p: Point) => void }) {
  const { t } = useTranslation()
  const side = state.side || 17
  const radius = Math.floor(side / 2)
  const x0 = Math.floor(state.x) - radius
  const z0 = Math.floor(state.z) - radius
  const cx = state.x - x0
  const cz = state.z - z0
  return <div className="space-y-1">
    <svg role="img" aria-label={t('game.map')} viewBox={'0 0 ' + side + ' ' + side}
      className="mx-auto block aspect-square w-full max-w-60 rounded-lg border bg-muted/40">
      {Array.from({ length: side * side }, (_, i) => {
        const x = i % side
        const z = Math.floor(i / side)
        const y = state.ground[i]
        const known = y != null && y !== -2147483648
        const fill = !known ? 'var(--muted)' : y > state.y + 1 ? 'var(--status-warning)' : 'var(--primary)'
        return <rect key={i} x={x} y={z} width=".96" height=".96" fill={fill} className="cursor-crosshair hover:opacity-90"
          fillOpacity={known ? Math.max(.13, Math.min(.75, .33 + (y - state.y) * .08)) : .8}
          onClick={() => onPoint({ x: x0 + x + .5, y: known ? y : state.y, z: z0 + z + .5 })}>
          <title>{[x0 + x, known ? y : '?', z0 + z].join(', ')}</title>
        </rect>
      })}
      {state.entities.map(e => <circle key={e.id} cx={e.x - x0} cy={e.z - z0} r=".22" fill={e.player ? 'var(--foreground)' : 'var(--destructive)'}><title>{e.name || e.type}</title></circle>)}
      <g transform={'translate(' + cx + ' ' + cz + ') rotate(' + state.yaw + ')'} pointerEvents="none">
        <circle r=".55" fill="var(--background)" />
        <path d="M0 .82 L-.44 -.44 L0 -.2 L.44 -.44Z" fill="var(--primary)" stroke="var(--foreground)" strokeWidth=".06" />
      </g>
    </svg>
    <p className="text-xs text-muted-foreground">{t(state.ground.some(y => y !== -2147483648) ? 'game.mapHint' : 'game.noTerrain')}</p>
  </div>
}

function Movement({ state, bot, refresh }: { state: GameSnapshot; bot: BotInfo; refresh: () => void }) {
  const { t } = useTranslation()
  const [error, setError] = useState('')
  const [held, setHeld] = useState('')
  const latest = useRef(state)
  const timer = useRef<number | undefined>(undefined)
  const [movement] = useState(movementQueue)
  const active = useRef('')
  useEffect(() => { latest.current = state }, [state])
  useEffect(() => {
    const release = () => {
      if (!active.current) return
      active.current = ''
      setHeld('')
      window.clearInterval(timer.current)
      void movement.send(() => act(bot.id, latest.current, { action: 'stop' })).catch(() => {})
      refresh()
    }
    const hidden = () => { if (document.hidden) release() }
    window.addEventListener('blur', release)
    document.addEventListener('visibilitychange', hidden)
    return () => {
      window.removeEventListener('blur', release)
      document.removeEventListener('visibilitychange', hidden)
      release()
    }
  }, [bot.id, refresh, movement])
  function halt() {
    active.current = ''
    window.clearInterval(timer.current)
    setHeld('')
    void movement.send(() => act(bot.id, latest.current, { action: 'stop' })).catch(err => setError(requestError(err, t('game.rejected'))))
    refresh()
  }
  async function pulse(code: string) {
    if (movement.busy() || active.current !== code) return
    try {
      const current = latest.current
      const params = code.startsWith('Arrow') ? {
        action: 'look' as const,
        yaw: current.yaw + (code === 'ArrowRight' ? 12 : code === 'ArrowLeft' ? -12 : 0),
        pitch: Math.min(90, Math.max(-90, current.pitch + (code === 'ArrowDown' ? 8 : code === 'ArrowUp' ? -8 : 0))),
      } : walkInput(current, code)
      await movement.send(() => act(bot.id, current, params))
      if (params.action === 'look') {
        latest.current = { ...current, yaw: params.yaw ?? current.yaw, pitch: params.pitch ?? current.pitch }
      }
    } catch (err) {
      setError(requestError(err, t('game.rejected')))
      window.clearInterval(timer.current)
      active.current = ''
      setHeld('')
    }
  }
  function hold(code: string) {
    if (code === active.current) return
    window.clearInterval(timer.current)
    setError('')
    setHeld(code)
    active.current = code
    void pulse(code)
    timer.current = window.setInterval(() => void pulse(code), 150)
  }
  const keys = ['KeyW', 'KeyA', 'KeyS', 'KeyD', 'ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown']
  const jump = () => void movement.send(() => act(bot.id, latest.current, { action: 'jump' })).catch(err => setError(requestError(err, t('game.rejected'))))
  return <div className="min-w-0 space-y-2">
    <div role="group" tabIndex={0} aria-label={t('game.keyboard')} data-testid="game-keyboard"
      className="space-y-3 rounded-xl border bg-muted/20 p-2 outline-offset-2 focus-within:ring-2 focus-within:ring-primary/60"
      onBlur={e => { if (!e.currentTarget.contains(e.relatedTarget as Node | null) && active.current) halt() }}
      onKeyDown={e => {
        if (keys.includes(e.code) || e.code === 'Space') {
          e.preventDefault()
          if (!e.repeat) { if (e.code === 'Space') jump(); else hold(e.code) }
        }
      }}
      onKeyUp={e => { if (active.current === e.code) halt() }}>
      <p className="text-xs text-muted-foreground">{t('game.keyboardHint', { name: bot.name })}</p>
      <div className="grid grid-cols-4 gap-1.5">
        {keys.map((key, i) => {
          const Icon = [ArrowLeft, ArrowRight, ArrowUp, ArrowDown][i - 4]
          return <Button key={key} variant={held === key ? 'default' : 'outline'} className="h-11 touch-none select-none px-1"
            aria-label={key} onPointerCancel={halt} onLostPointerCapture={() => { if (active.current === key) halt() }}
            onPointerDown={e => { e.currentTarget.setPointerCapture(e.pointerId); hold(key) }}
            onPointerUp={halt}>{Icon ? <Icon /> : key.slice(-1)}</Button>
        })}
      </div>
      <div className="flex flex-wrap gap-2">
        <Button className="flex-1" variant="secondary" disabled={!state.physics} onClick={jump}>{t('game.jump')}</Button>
        <Button className="flex-1" variant="outline" onClick={halt}><Square />{t('game.stop')}</Button>
      </div>
    </div>
    {error && <p className="text-xs text-destructive">{error}</p>}
  </div>
}

function Slots({ window, state, send }: { window: GameWindow; state: GameSnapshot; send: Send }) {
  const { t } = useTranslation()
  const [right, setRight] = useState(false)
  const items = new Map(window.slots.map(item => [item.slot, item]))
  const group = (name: string, slots: number[]) => <div key={name} className="space-y-1.5">
    <p className="text-xs font-medium">{t('game.' + name)}</p>
    <div className="grid grid-cols-5 gap-1 sm:grid-cols-9">
      {slots.filter(n => n < window.size).map(n => {
        const item = items.get(n)
        return <button type="button" key={n} title={t('game.slot') + ' ' + n} aria-label={t('game.slot') + ' ' + n}
          className={cn('relative flex min-h-12 flex-col items-center justify-center rounded-md border text-[11px] tabular-nums hover:bg-accent', item && 'bg-primary/5', !window.id && state.selectedSlot === n - 36 && n >= 36 && 'border-primary')}
          onClick={() => send({ action: 'click_slot', slot: n, button: right ? 1 : 0, windowId: window.id, stateId: window.stateId }, true)}>
          <span className="text-muted-foreground">{n}</span>
          {item && <span>#{item.itemId} ×{item.count}</span>}
        </button>
      })}
    </div>
  </div>
  const range = (n: number, offset = 0) => Array.from({ length: n }, (_, i) => offset + i)
  return <div className="space-y-3">
    <div className="flex flex-wrap items-center gap-2 text-xs">
      <span>{t('game.window')} #{window.id} · {window.stateId}</span>
      {window.cursor && <strong>{t('game.cursor')} #{window.cursor.itemId} ×{window.cursor.count}</strong>}
      <Button size="xs" className="ml-auto" variant={right ? 'secondary' : 'outline'} onClick={() => setRight(!right)}>{t(right ? 'game.right' : 'game.left')}</Button>
      {window.id > 0 && <Button size="xs" variant="outline" onClick={() => send({ action: 'close_window', windowId: window.id }, true)}>{t('game.close_window')}</Button>}
    </div>
    {window.id === 0 ? <>
      {group('equipment', [5, 6, 7, 8, 45])}
      {group('crafting', range(5))}
      {group('inventory', range(27, 9))}
      {group('hotbar', range(9, 36))}
    </> : group('window', range(Math.min(window.size, 512)))}
  </div>
}

const round = (n: number) => Math.round(n * 10) / 10

function Surface({ bots, bot, state, refresh }: { bots: BotInfo[]; bot: BotInfo; state: GameSnapshot; refresh: () => void }) {
  const { t } = useTranslation()
  const [tab, setTab] = useState('map')
  const [point, setPoint] = useState<Point>(() => ({ x: round(state.x), y: round(state.y), z: round(state.z) }))
  const [face, setFace] = useState(1)
  const [slot, setSlot] = useState(0)
  const [hand, setHand] = useState(0)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  const [errors, setErrors] = useState<string[]>([])
  const [confirm, setConfirm] = useState<Target>()
  const [moves, setMoves] = useState<Array<{ bot: BotInfo; id: string }>>([])
  const progress = useQuery({
    queryKey: ['bot-navigation', moves.map(m => m.id)],
    enabled: moves.length > 0, retry: false,
    queryFn: async ({ signal }) => Promise.all(moves.map(async m => {
      const result = await report(m.bot.id, signal)
      return { ...m, state: result.id === m.id ? result.state : 'skipped', detail: result.id === m.id ? result.steps[0]?.detail : '' }
    })),
    refetchInterval: q => q.state.data?.some(r => r.state === 'running') ? 800 : false,
  })
  const moving = progress.data?.filter(r => r.state === 'running') ?? []
  const ready = state.behavior === 'idle'
  async function dispatch(target: Target) {
    if (busy) return
    setBusy(true)
    setConfirm(undefined)
    setNotice('')
    setErrors([])
    try {
      const navigation: typeof moves = []
      const failures = await forSelection(target.targets, async b => {
        if (target.navigate) {
          const receipt = await start(b.id, [{ kind: 'move_to', timeoutMs: 30000, params: target.action }], false)
          navigation.push({ bot: b, id: receipt.id! })
          return
        }
        const snap = b.id === bot.id ? target.state : await readGame(b.id)
        await act(b.id, snap, target.action)
      }, t('game.rejected'))
      if (target.navigate) setMoves(navigation)
      setErrors(failures)
      if (failures.length !== target.targets.length) setNotice(t(target.navigate ? 'game.navigateStarted' : 'game.received', { count: target.targets.length - failures.length }))
      refresh()
    } finally { setBusy(false) }
  }
  function send(action: GameAction, focusOnly = false, navigate = false) {
    const target = { action, targets: focusOnly ? [bot] : bots, state, navigate }
    if (sensitive(action.action) || target.targets.length > 1) setConfirm(target)
    else void dispatch(target)
  }
  return <div className="space-y-3 text-sm" data-testid="game-surface">
    <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
      <span>{bot.name} · {state.dimension || '—'}</span>
      <strong className="font-mono text-foreground">{round(state.x)}, {round(state.y)}, {round(state.z)}</strong>
      <span>{t('game.yaw')} {round(state.yaw)}° · {t('game.pitch')} {round(state.pitch)}°</span>
      <Button size="xs" className="ml-auto" variant="ghost" onClick={refresh}><RefreshCw />{t('common.refresh')}</Button>
    </div>
    <div className="flex flex-wrap gap-1">
      {['map', 'inventory', 'entities', 'blocks', 'messages'].map(k => <Button key={k} size="sm" variant={tab === k ? 'secondary' : 'ghost'} aria-pressed={tab === k} onClick={() => setTab(k)}>{t('game.' + k)}</Button>)}
    </div>
    {!ready && <p className="text-status-warning">{t('game.needIdle')}</p>}
    {tab === 'map' && moves.length > 0 && <div className="flex flex-wrap items-center gap-2 text-xs">
      {progress.data?.map(m => <span key={m.id}>{m.bot.name} · {t('game.' + m.state)} {m.detail}</span>)}
      {moving.length > 0 && <Button size="xs" variant="outline" onClick={async () => {
        const failures = await forSelection(moving.map(m => m.bot), b => cancel(b.id, moving.find(m => m.bot.id === b.id)!.id), t('game.rejected'))
        setErrors(failures)
        await progress.refetch()
      }}>{t('game.cancelMove')}</Button>}
    </div>}
    {notice && <p role="status" className="text-xs text-status-success">{notice}</p>}
    {errors.map(error => <p key={error} role="alert" className="break-all text-destructive">{error}</p>)}
    <fieldset disabled={!ready || busy} className="min-w-0 space-y-3">
      {tab === 'map' && <div className="grid gap-4 sm:grid-cols-2">
        <GameMap state={state} onPoint={setPoint} />
        {ready && state.ready && <Movement state={state} bot={bot} refresh={refresh} />}
      </div>}
      {(tab === 'map' || tab === 'blocks') && <div className="grid grid-cols-3 items-end gap-2">
        {(['x', 'y', 'z'] as const).map(axis => <label key={axis} className="text-xs">{axis.toUpperCase()}<Input type="number" value={Number.isFinite(point[axis]) ? point[axis] : ''} onChange={e => setPoint({ ...point, [axis]: e.target.valueAsNumber })} /></label>)}
        {tab === 'map' ? <>
          <Button className="col-span-2" disabled={moving.length > 0 || bots.length > 32 || !Object.values(point).every(Number.isFinite)} onClick={() => send({ action: 'move_to', ...point, radius: .8 }, false, true)}><Crosshair />{t('game.move_to')}</Button>
          <Button variant="outline" disabled={!state.healthKnown || state.health > 0} onClick={() => send({ action: 'respawn' })}>{t('game.respawn')}</Button>
        </> : <>
          <select className="col-span-3 h-9 rounded-md border bg-background" aria-label={t('game.face')} value={face} onChange={e => setFace(+e.target.value)}>
            {['down', 'up', 'north', 'south', 'west', 'east'].map((key, i) => <option value={i} key={key}>{t('game.face')} · {t('game.' + key)}</option>)}
          </select>
          {(['interact', 'dig', 'place'] as const).map(action => <Button variant="outline" key={action} disabled={!Object.values(point).every(Number.isFinite)} onClick={() => send({
            action, x: Math.floor(point.x), y: Math.floor(point.y), z: Math.floor(point.z), face, durationMs: action === 'dig' ? 500 : 0,
          })}>{t('game.' + action)}</Button>)}
        </>}
      </div>}
      {tab === 'inventory' && <>
        <div className="flex flex-wrap gap-2">
          <select aria-label={t('game.hotbar')} className="h-9 rounded-md border bg-background" value={slot} onChange={e => setSlot(+e.target.value)}>
            {Array.from({ length: 9 }, (_, n) => <option key={n} value={n}>{t('game.hotbar')} {n + 1}</option>)}
          </select>
          <Button size="sm" onClick={() => send({ action: 'switch_item', slot })}>{t('game.switch_item')}</Button>
          <Button size="sm" variant="outline" onClick={() => setHand(1 - hand)}>{t(hand ? 'game.offhand' : 'game.mainhand')}</Button>
          <Button size="sm" variant="outline" onClick={() => send({ action: 'use_item', hand })}><Hand />{t('game.use_item')}</Button>
        </div>
        {state.window || state.inventory ? <Slots state={state} window={(state.window ?? state.inventory)!} send={send} /> : <p>{t('game.noWindow')}</p>}
      </>}
      {tab === 'entities' && <div className="max-h-72 divide-y overflow-y-auto">
        {!state.entities.length && <p>{t('game.noEntities')}</p>}
        {state.entities.map(entity => <div key={entity.id} className="flex flex-wrap items-center gap-2 py-2">
          <div className="mr-auto"><strong>{entity.name || entity.type || '#' + entity.id}</strong>
            <p className="text-xs text-muted-foreground">#{entity.id} · {round(entity.distance)} m · {round(entity.x)}, {round(entity.y)}, {round(entity.z)}</p>
          </div>
          <Button size="sm" variant="outline" disabled={entity.distance > 4} onClick={() => send({ action: 'interact_entity', entityId: entity.id }, true)}>{t('game.interact_entity')}</Button>
          {!entity.player && <Button size="sm" variant="outline" disabled={entity.distance > 4} onClick={() => send({ action: 'attack', entityId: entity.id }, true)}>{t('game.attack')}</Button>}
        </div>)}
      </div>}
      {tab === 'messages' && <div className="max-h-72 divide-y overflow-auto rounded-lg border px-3">
        {!state.messages.length && <p className="py-4">{t('bots.noEvents')}</p>}
        {[...state.messages].reverse().map(m => <p className="break-words py-1.5" key={m.cursor}>{m.text}</p>)}
      </div>}
    </fieldset>
    <DangerConfirm open={!!confirm} onCancel={() => setConfirm(undefined)} onConfirm={() => { if (confirm) void dispatch(confirm) }}
      title={confirm ? t('game.confirmAction', { count: confirm.targets.length, action: t('game.' + confirm.action.action) }) : ''}
      description={confirm ? [confirm.targets.map(b => b.name).join('、'), actionSummary(confirm.action, k => t('game.' + k))].filter(Boolean).join(' · ') : ''}
      confirmLabel={t('game.execute')} pending={busy} />
  </div>
}

export function BotGame({ bots }: { bots: BotInfo[] }) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState(bots[0]?.id)
  const bot = bots.find(b => b.id === selected) ?? bots[0]
  const snapshot = useQuery({
    queryKey: ['bot-game', bot?.id], queryFn: ({ signal }) => readGame(bot!.id, signal),
    enabled: bot?.status === 'connected', retry: false, staleTime: 0,
    refetchInterval: query => query.state.status === 'error' ? false : 1000,
  })
  if (!bot) return null
  return <div className="space-y-2">
    {bots.length > 1 && <>
      <select aria-label={t('game.focus')} className="h-9 w-full rounded-md border bg-background" value={bot.id} onChange={e => setSelected(+e.target.value)}>
        {bots.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
      </select>
      <p className="text-xs text-muted-foreground">{t('game.focusHint')}</p>
    </>}
    {bot.status !== 'connected' ? <p>{t('game.offline')}</p> : snapshot.isError ? <div role="alert" className="space-y-2 rounded-lg border p-3">
      <p>{requestError(snapshot.error, t('game.unsupported'))}</p>
      <Button variant="outline" size="sm" onClick={() => void snapshot.refetch()}>{t('common.refresh')}</Button>
    </div> : snapshot.data ? <Surface key={bot.id + '/' + snapshot.data.connection + '/' + snapshot.data.spawnRound}
      state={snapshot.data} bot={bot} bots={bots} refresh={snapshot.refetch} /> : <p>{t('common.loading')}</p>}
  </div>
}
