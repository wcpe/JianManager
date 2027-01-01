import type { useTestDraft } from '@/lib/bots/use-test-draft'
import { useEffect, useRef, useState } from 'react'
import { useQueries, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { ArrowDown, ArrowUp, Download, Play, Plus, Square, Trash2, Upload } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { cn } from '@jianmanager/ui'
import type { BotInfo } from '@/api/bots'
import { cancel, forSelection, report, start, type GameStep, type StepKind } from '@/api/botGame'
import { actionSummary, defaultStep, isBlock, kinds, needsPoint, validStep } from '@/lib/bots/test-steps'
import { requestError } from '@/lib/bots/bot-control'
import DangerConfirm from '@/components/views/common/DangerConfirm'

interface Backend { backendId: number; alias: string }

function download(name: string, data: unknown) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' }))
  const a = document.createElement('a')
  a.href = url
  a.download = name + '.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function StepFields({ step, change, destinations }: { step: GameStep; change: (step: GameStep) => void; destinations: Backend[] }) {
  const { t } = useTranslation()
  const { kind, params } = step
  const numeric = (key: string, value: number | undefined, min: number, max: number, nested = true) => (
    <label className="min-w-0 text-xs text-muted-foreground">{t('game.' + key)}
      <Input type="number" step="any" min={min} max={max} className="mt-1 h-8" value={Number.isFinite(value) ? value : ''}
        onChange={e => {
          const n = e.target.valueAsNumber
          if (nested && params) change({ ...step, params: { ...params, [key]: n } })
          else change({ ...step, [key]: n })
        }} />
    </label>
  )
  return <div className="mt-2 grid grid-cols-2 items-end gap-2 sm:grid-cols-4">
    {(kind === 'chat' || kind === 'command' || kind === 'wait_message' || kind === 'log') &&
      <Input className="col-span-2 h-8 sm:col-span-3" placeholder={t('game.' + kind)} aria-label={t('game.' + kind)}
        value={params?.text ?? step.text ?? ''} maxLength={256} onChange={e => change(params
          ? { ...step, params: { ...params, text: e.target.value } } : { ...step, text: e.target.value })} />}
    {(kind === 'switch_server' || kind === 'wait_server') &&
      <select aria-label={t('botPath.target')} className="col-span-2 h-8 rounded-md border bg-background px-2 text-sm" value={step.serverId ?? ''}
        onChange={e => change({ ...step, serverId: Number(e.target.value) })}>
        <option value="">{t('game.chooseServer')}</option>
        {destinations.map(r => <option key={r.backendId} value={r.backendId}>{r.alias} · #{r.backendId}</option>)}
      </select>}
    {kind === 'wait' && numeric('durationMs', step.durationMs, 1, 60000, false)}
    {kind === 'assert_health' && numeric('minimum', step.minimum, 0, 2048, false)}
    {kind === 'assert_item' && <>{numeric('itemId', step.itemId, 0, 1000000, false)}{numeric('count', step.count, 1, 1000000, false)}</>}
    {needsPoint(kind) && <>{numeric('x', params?.x, -3e7, 3e7)}{numeric('y', params?.y, -2e7, 2e7)}{numeric('z', params?.z, -3e7, 3e7)}
      {isBlock(kind) ? numeric('face', params?.face, 0, 5) : numeric('radius', params?.radius, 0.1, 8)}</>}
    {kind === 'dig' && numeric('durationMs', params?.durationMs, 0, 2500)}
    {kind === 'look' && <>{numeric('yaw', params?.yaw, -360, 360)}{numeric('pitch', params?.pitch, -90, 90)}</>}
    {(kind === 'click_slot' || kind === 'switch_item') && numeric('slot', params?.slot, 0, kind === 'click_slot' ? 511 : 8)}
    {kind === 'click_slot' && <>
      {numeric('button', params?.button, 0, 1)}
      <label className="col-span-2 flex items-center gap-2 text-xs">
        <Checkbox checked={step.container} onCheckedChange={v => change({ ...step, container: v === true })} />{t('game.useContainer')}
      </label>
    </>}
    {(kind === 'attack' || kind === 'interact_entity') && numeric('entityId', params?.entityId, 1, 2147483647)}
    {kind === 'use_item' && numeric('hand', params?.hand, 0, 1)}
    {numeric('timeoutMs', step.timeoutMs, 1, 120000, false)}
  </div>
}

export function BotAutomation({ bots, destinations, draft }: { bots: BotInfo[]; destinations: Backend[]; draft: ReturnType<typeof useTestDraft> }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { steps, setSteps, cleanup, setCleanup } = draft
  const [errors, setErrors] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const file = useRef<HTMLInputElement>(null)
  const reports = useQueries({ queries: bots.slice(0, 32).map(bot => ({
    queryKey: ['automation', bot.id], queryFn: ({ signal }: { signal: AbortSignal }) => report(bot.id, signal),
    staleTime: 0, retry: false, refetchInterval: (query: { state: { data?: { state: string } } }) => query.state.data?.state === 'running' ? 1200 : false as const,
  })) })
  // 转服已从目标名册得到确认时，立即刷新操作台顶部的跨服名册。
  // 否则报告已经通过，顶部仍可能在下一次轮询前显示原来的大厅。
  const observations = reports.flatMap(({ data }) => {
    if (!data?.id) return []
    const count = data.steps.filter(s => s.state === 'passed'
      && ['connect', 'switch_server', 'wait_server', 'disconnect'].includes(s.kind)).length
    return count || data.cleanup ? [data.id + '/' + count + '/' + (data.cleanup ?? '')] : []
  }).join(',')
  useEffect(() => {
    if (!observations) return
    void client.invalidateQueries({ queryKey: ['players', 'online'] })
    void client.invalidateQueries({ queryKey: ['bots'], exact: false, predicate: q => q.queryKey[1] !== 'stress-sessions' })
  }, [client, observations])
  const running = reports.some(q => q.data?.state === 'running')
  const supported = reports.every(q => !!q.data && !q.isError)
  const valid = steps.length > 0 && steps.length <= 64 && steps.every(validStep)
    && steps.every(s => !s.serverId || destinations.some(d => d.backendId === s.serverId))
  const run = async () => {
    if (!valid || busy || running || !supported) return
    setBusy(true)
    setConfirm(false)
    setErrors([])
    try {
      const failed = await forSelection(bots, async bot => {
        const receipt = await start(bot.id, steps, cleanup)
        client.setQueryData(['automation', bot.id], receipt)
      }, t('game.rejected'))
      setErrors(failed)
    } finally { setBusy(false) }
  }
  function move(index: number, by: number) {
    const next = [...steps]
    const item = next.splice(index, 1)[0]
    if (item) next.splice(index + by, 0, item)
    setSteps(next)
  }
  async function load(f?: File) {
    if (!f) return
    try {
      if (f.size > 65536) throw Error()
      const parsed = JSON.parse(await f.text()) as { steps: GameStep[]; cleanup: boolean }
      if (!Array.isArray(parsed?.steps) || !parsed.steps.length || parsed.steps.length > 64 || !parsed.steps.every(validStep)) throw Error()
      if (parsed.steps.some(s => s.serverId && !destinations.some(d => d.backendId === s.serverId))) throw Error()
      setSteps(parsed.steps)
      setCleanup(parsed.cleanup === true)
      setErrors([])
    } catch { setErrors([t('game.invalidImport')]) }
  }
  const choosePreset = () => {
    const first = destinations.find(d => d.backendId === bots[0]?.instanceId)
    setSteps([
      defaultStep('connect'), defaultStep('wait_ready'),
      ...(first ? [{ ...defaultStep('switch_server'), serverId: first.backendId }] : []),
      { ...defaultStep('command'), params: { action: 'command', text: '/list' } },
      { ...defaultStep('wait_message'), text: 'online' },
      defaultStep('assert_health'),
    ])
  }
  function describe(s: GameStep) {
    const label = (k: string) => t('game.' + k)
    const route = destinations.find(d => d.backendId === s.serverId)
    return [label(s.kind), route && (route.alias + ' #' + route.backendId), s.container && label('window'),
      s.params && actionSummary(s.params, label), s.text, s.durationMs && s.durationMs + ' ms',
      s.minimum, s.itemId != null && '#' + s.itemId + ' × ' + s.count].filter(v => v || v === 0).join(' ')
  }
  const disabled = !valid || running || busy || !supported || bots.length > 32
  return <div className="space-y-3" data-testid="automation">
    <div className="flex flex-wrap items-center gap-1.5">
      <Button size="sm" variant="outline" disabled={busy || running} onClick={choosePreset}>{t('game.preset')}</Button>
      <Button size="sm" variant="outline" disabled={busy || running} onClick={() => file.current?.click()}><Upload />{t('game.import')}</Button>
      <input ref={file} type="file" className="hidden" accept=".json" onChange={e => { void load(e.target.files?.[0]); e.target.value = '' }} />
      <Button size="sm" variant="outline" disabled={!valid} onClick={() => download('bot-test', { steps, cleanup })}><Download />{t('game.save')}</Button>
      <Button className="ml-auto" size="sm" disabled={disabled} onClick={() => setConfirm(true)}><Play />{t('game.run')}</Button>
    </div>
    <p className="text-xs text-muted-foreground">{t('game.automationHint')}</p>
    {(reports.some(q => q.isError) || bots.length > 32) && <p role="alert" className="text-destructive">{t(bots.length > 32 ? 'game.tooMany' : 'game.unsupported')}</p>}
    {reports.map((q, i) => {
      const result = q.data
      if (!result?.id) return null
      return <section key={result.id} className="space-y-2 rounded-xl border p-3" data-testid="test-report">
        <div className="flex flex-wrap items-center gap-2">
          <strong>{bots[i]?.name}</strong>
          <span className={cn('text-xs font-medium', result.state === 'failed' ? 'text-destructive' : 'text-primary')}>{t('game.' + result.state)}</span>
          <Button size="xs" variant="outline" className="ml-auto" onClick={() => download('bot-report-' + result.id, result)}>{t('game.export')}</Button>
          {result.state === 'running' && <Button size="xs" variant="outline" onClick={async () => {
            try { await cancel(bots[i]!.id, result.id!); await q.refetch() }
            catch (e) { setErrors([requestError(e, t('game.rejected'))]) }
          }}><Square />{t('game.cancel')}</Button>}
        </div>
        {result.steps.map((s, n) => <div key={n} className="flex flex-wrap gap-2 text-xs">
          <span>{n + 1}. {t('game.' + s.kind)}</span>
          <span className={s.state === 'failed' ? 'text-destructive' : 'text-muted-foreground'}>{t('game.' + s.state)} · {s.elapsedMs} ms</span>
          {s.detail && <span className="break-all">{s.detail}</span>}
        </div>)}
        {result.cleanup && <p className="text-xs">{t('game.disconnect')} · {t('game.' + result.cleanup)}</p>}
      </section>
    })}
    {errors.map((msg, n) => <p key={n} role="alert" className="break-all text-destructive">{msg}</p>)}
    <fieldset className="min-w-0 space-y-2" disabled={running || busy}>
      {steps.map((step, n) => {
        const change = (value: GameStep) => setSteps(old => old.map((item, i) => i === n ? value : item))
        return <div key={n} className={cn('rounded-lg border bg-muted/25 p-2.5', !validStep(step, n, steps) && 'border-destructive')} data-testid="test-step">
          <div className="flex items-center gap-1">
            <span className="text-xs font-medium tabular-nums">{n + 1}.</span>
            <select aria-label={t('game.step')} className="h-8 min-w-0 flex-1 rounded-md border bg-background px-2" value={step.kind}
              onChange={e => change(defaultStep(e.target.value as StepKind))}>
              {kinds.map(kind => <option key={kind} value={kind}>{t('game.' + kind)}</option>)}
            </select>
            <Button size="icon" variant="ghost" disabled={n === 0} aria-label={t('botsLoad.moveUp')} onClick={() => move(n, -1)}><ArrowUp /></Button>
            <Button size="icon" variant="ghost" disabled={n === steps.length - 1} aria-label={t('botsLoad.moveDown')} onClick={() => move(n, 1)}><ArrowDown /></Button>
            <Button size="icon" variant="ghost" aria-label={t('common.delete')} onClick={() => setSteps(steps.filter((_, i) => i !== n))}><Trash2 /></Button>
          </div>
          <StepFields step={step} change={change} destinations={destinations} />
        </div>
      })}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Button size="sm" variant="outline" disabled={steps.length >= 64} onClick={() => setSteps([...steps, defaultStep('wait')])}><Plus />{t('game.add')}</Button>
        <label className="flex items-center gap-2 text-xs"><Checkbox checked={cleanup} onCheckedChange={v => setCleanup(v === true)} />{t('game.cleanup')}</label>
      </div>
    </fieldset>
    {!valid && <p className="text-xs text-destructive">{t('game.invalid')}</p>}
    <DangerConfirm open={confirm} onCancel={() => setConfirm(false)} onConfirm={() => void run()} disabled={disabled}
      title={t('game.confirmTest', { count: bots.length, steps: steps.length })}
      description={[bots.map(b => b.name).join('、'), steps.map(describe).join(' → '), cleanup ? t('game.cleanup') : ''].filter(Boolean).join(' · ')}
      confirmLabel={t('game.run')} />
  </div>
}
