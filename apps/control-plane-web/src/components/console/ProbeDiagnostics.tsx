import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Search, Stethoscope } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { Spinner } from '@jianmanager/ui/components/spinner'
import { queryProbe, readProbeDirectory, type Direction, type ProbeCategory, type ProbeDetails, type ProbeProblem, type ProbeQuery, type ProbeReply } from '@/api/probeDiagnostics'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import ProbeDiagnosticsResults from './ProbeDiagnosticsResults'

/** 页签和跨服热缓存会保留本地状态；被隐藏时也必须撤销读取、关闭弹窗。 */
function useTransientRead<T>() {
  const [reply, setReply] = useState<ProbeReply<T> | 'pending' | null>(null)
  const active = useRef<AbortController | null>(null)
  const clear = useCallback(() => {
    active.current?.abort()
    active.current = null
    setReply(null)
  }, [])
  useLayoutEffect(() => clear, [clear])
  async function run(request: (signal: AbortSignal) => Promise<ProbeReply<T>>) {
    active.current?.abort()
    const current = new AbortController()
    active.current = current
    setReply('pending')
    const result = await request(current.signal)
    if (current.signal.aborted) return
    active.current = null
    setReply(result)
  }
  return { reply, run, clear }
}

function Pending({ directory = false }: { directory?: boolean }) {
  const { t } = useTranslation()
  return (
    <p role="status" className="flex items-center gap-2 py-3 text-sm text-muted-foreground">
      <Spinner />{directory ? t('metrics.diagnostics.loading') : t('metrics.diagnostics.running')}
    </p>
  )
}

function Problem({ code, retry }: { code: ProbeProblem; retry?: () => void }) {
  const { t } = useTranslation()
  return (
    <div role="alert" data-testid="probe-diagnostics-unavailable" className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/30 p-3 text-sm">
      <span>{t(`metrics.diagnostics.problems.${code}`)}</span>
      {retry && <Button size="sm" variant="outline" onClick={retry}>{t('common.retry')}</Button>}
    </div>
  )
}

/** 分类和模式只做本地选择，不能在切换或焦点移动时触发查询。 */
interface ChoiceProps {
  id: string
  active: boolean
  onSelect: () => void
  children: ReactNode
}
function Choice({ id, active, onSelect, children }: ChoiceProps) {
  return (
    <Button type="button" data-testid={`probe-${id}`} aria-pressed={active} onClick={() => { if (!active) onSelect() }}
      variant={active ? 'secondary' : 'ghost'} size="sm" className="min-h-11 min-w-0 whitespace-normal sm:min-h-0 aria-pressed:text-primary">
      {children}
    </Button>
  )
}

/** 单类别独占表单；外层用类别作为键，切换后不复用旧词、游标或结果。 */
interface QueryPanelProps {
  category: ProbeCategory
  instanceId: number
}
function QueryPanel({ category, instanceId }: QueryPanelProps) {
  const { t } = useTranslation()
  const { reply, run, clear } = useTransientRead<ProbeDetails>()
  const [threadMode, setThreadMode] = useState<'top' | 'deadlocks' | number>('top')
  const [logMode, setLogMode] = useState<'search' | 'tail'>('search')
  const [direction, setDirection] = useState<Direction | 'all'>('all')
  const [term, setTerm] = useState('')
  const needsTerm = category === 'player' || (category === 'logs' && logMode === 'search')
  const disabled = reply === 'pending' || (needsTerm && !term.trim())
  const submit = (query: ProbeQuery) => run((signal) => queryProbe(instanceId, query, signal))
  function query(offset?: number) {
    if (disabled) return
    switch (category) {
      case 'threads':
        return submit(typeof threadMode === 'number'
          ? { category, mode: 'dump', threadId: threadMode } : { category, mode: threadMode })
      case 'player':
        setTerm('')
        return submit({ category, name: term.trim() })
      case 'logs':
        return submit(logMode === 'search' ? { category, mode: logMode, query: term.trim(), offset } : { category, mode: logMode })
      case 'evidence': {
        const untilMs = Date.now()
        return submit({ category, sinceMs: untilMs - 30 * 60 * 1000, untilMs, direction: direction === 'all' ? undefined : direction })
      }
    }
  }
  function inspect(threadId: number) {
    setThreadMode(threadId)
    void submit({ category: 'threads', mode: 'dump', threadId })
  }

  return (
    <div className="min-w-0 space-y-3">
      <form autoComplete="off" className="flex flex-wrap items-end gap-2" onSubmit={(event) => { event.preventDefault(); void query() }}>
        {category === 'threads' && (
          <div className="flex flex-wrap items-center gap-1" role="group" aria-label={t('metrics.diagnostics.threads')}>
            {(['top', 'deadlocks'] as const).map((mode) => (
              <Choice key={mode} id={`thread-${mode}`} active={threadMode === mode} onSelect={() => { clear(); setThreadMode(mode) }}>
                {t(`metrics.diagnostics.${mode}`)}
              </Choice>
            ))}
            {typeof threadMode === 'number' && <span className="text-xs text-muted-foreground">{t('metrics.diagnostics.stack')} #{threadMode}</span>}
          </div>
        )}
        {category === 'logs' && (
          <div className="flex flex-wrap gap-1" role="group" aria-label={t('metrics.diagnostics.logs')}>
            {(['search', 'tail'] as const).map((mode) => (
              <Choice key={mode} id={mode === 'tail' ? 'log-mode' : 'log-search'} active={logMode === mode}
                onSelect={() => { clear(); setTerm(''); setLogMode(mode) }}>
                {t(`metrics.diagnostics.${mode}`)}
              </Choice>
            ))}
          </div>
        )}
        {needsTerm && (
          <label className="min-w-0 flex-[1_1_12rem] space-y-1 text-xs font-medium">
            <span>{category === 'player' ? t('metrics.diagnostics.playerName') : t('metrics.diagnostics.keyword')}</span>
            <Input data-testid={category === 'player' ? 'probe-player-name' : 'probe-log-query'} autoComplete="off"
              autoCapitalize="off" autoCorrect="off" spellCheck={false} maxLength={category === 'player' ? 64 : 256}
              value={term} onChange={(event) => { clear(); setTerm(event.target.value) }} />
          </label>
        )}
        {category === 'evidence' && (
          <div className="space-y-2">
            <p className="text-xs text-muted-foreground">{t('metrics.diagnostics.window')}</p>
            <div className="flex flex-wrap gap-1" role="group" aria-label={t('metrics.diagnostics.direction')}>
              {(['all', 'INGRESS', 'EGRESS'] as const).map((item) => (
                <Choice key={item} id={`direction-${item}`} active={direction === item} onSelect={() => { clear(); setDirection(item) }}>
                  {t(`metrics.diagnostics.${item}`)}
                </Choice>
              ))}
            </div>
          </div>
        )}
        <Button type="submit" data-testid="probe-run" className="ms-auto min-h-11 sm:min-h-0" disabled={disabled}>
          <Search aria-hidden />{t('metrics.diagnostics.run')}
        </Button>
      </form>
      {reply === 'pending' ? <Pending /> : reply && (
        reply.available
          ? <ProbeDiagnosticsResults reply={reply} inspect={inspect} next={(offset) => { void query(offset) }} />
          : <Problem code={reply.reasonCode} />
      )}
    </div>
  )
}

/** 诊断只接受经过实例画像与会话权限裁剪的入口。 */
interface ProbeDiagnosticsProps {
  instanceId: number
}
function ProbeDialog({ instanceId, allowPlayer, allowLogs }: ProbeDiagnosticsProps & { allowPlayer: boolean; allowLogs: boolean }) {
  const { t } = useTranslation()
  const { reply, run, clear } = useTransientRead<ProbeCategory[]>()
  const [selected, select] = useState<ProbeCategory | null>(null)
  const load = () => run((signal) => readProbeDirectory(instanceId, signal))
  const categories = reply && reply !== 'pending' && reply.available
    ? reply.data.filter((item) => item === 'threads' || (item === 'player' ? allowPlayer : allowLogs)) : []
  const current = selected && categories.includes(selected) ? selected : categories[0]
  return (
    <Dialog open={reply !== null} onOpenChange={(open) => {
      select(null)
      if (open) void load()
      else clear()
    }}>
      <div className="flex flex-none flex-wrap items-center gap-2 border-b px-4 py-2">
        <DialogTrigger asChild>
          <Button variant="outline" size="sm" className="min-h-11 sm:min-h-0" data-testid="probe-diagnostics-open">
            <Stethoscope aria-hidden />{t('metrics.diagnostics.title')}
          </Button>
        </DialogTrigger>
        <span className="hidden text-xs text-muted-foreground sm:inline">{t('metrics.diagnostics.hint')}</span>
      </div>
      {reply && (
        <DialogContent className={`${scrollableDialogContentClass} w-[calc(100%-2rem)] sm:max-w-3xl`}>
          <DialogHeader className="min-w-0 pe-6 text-start">
            <DialogTitle>{t('metrics.diagnostics.title')}</DialogTitle>
            <DialogDescription>{t('metrics.diagnostics.description')}</DialogDescription>
          </DialogHeader>
          <ScrollableDialogBody className="min-w-0 space-y-3 py-1">
            {reply === 'pending' ? <Pending directory /> : !reply.available ? <Problem code={reply.reasonCode} retry={load} />
              : !current ? <Problem code="EMPTY" retry={load} /> : (
                <>
                  <div role="group" aria-label={t('metrics.diagnostics.category')} className="grid grid-cols-2 gap-1 border-b pb-3 sm:flex sm:flex-wrap">
                    {categories.map((item) => (
                      <Choice key={item} id={`category-${item}`} active={item === current} onSelect={() => select(item)}>
                        {t(`metrics.diagnostics.${item}`)}
                      </Choice>
                    ))}
                  </div>
                  {reply.truncated && <p className="text-xs text-muted-foreground">{t('metrics.diagnostics.truncated')}</p>}
                  <QueryPanel key={current} category={current} instanceId={instanceId} />
                </>
              )}
          </ScrollableDialogBody>
        </DialogContent>
      )}
    </Dialog>
  )
}

export default function ProbeDiagnostics({ instanceId }: ProbeDiagnosticsProps) {
  const { hasPerm, loaded, roleKey, isPlatformAdmin } = usePermissionsStore()
  const authenticated = useAuthStore((state) => state.isAuthenticated)
  const userId = useAuthStore((state) => state.claimsUserId)
  if (!authenticated || !loaded || !hasPerm('instance.read') || !hasPerm('monitor.read')) return null
  const allowPlayer = hasPerm('player.read')
  const allowLogs = hasPerm('log.read')
  return <ProbeDialog key={`${instanceId}:${userId}:${roleKey}:${isPlatformAdmin}:${allowPlayer}:${allowLogs}`}
    instanceId={instanceId} allowPlayer={allowPlayer} allowLogs={allowLogs} />
}
