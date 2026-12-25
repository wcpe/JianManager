import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Search, Stethoscope } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Spinner } from '@jianmanager/ui/components/spinner'
import {
  queryProbe,
  readProbeDirectory,
  type Direction,
  type ProbeCategory,
  type ProbeDetails,
  type ProbeProblem,
  type ProbeQuery,
  type ProbeReply,
} from '@/api/probeDiagnostics'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import ProbeDiagnosticsResults from './ProbeDiagnosticsResults'

type TransientReply<T> = ProbeReply<T> | 'pending' | null
type ProbeSuccess = Extract<ProbeReply<ProbeDetails>, { available: true }>

/** 诊断结果只在当前可见生命周期内存在；卸载、隐藏或切换实例/权限时立即撤销并清空。 */
function useTransientRead<T>() {
  const [reply, setReply] = useState<TransientReply<T>>(null)
  const active = useRef<AbortController | null>(null)

  const clear = useCallback(() => {
    active.current?.abort()
    active.current = null
    setReply(null)
  }, [])

  const run = useCallback(async (request: (signal: AbortSignal) => Promise<ProbeReply<T>>) => {
    active.current?.abort()
    const current = new AbortController()
    active.current = current
    setReply('pending')
    const result = await request(current.signal)
    if (current.signal.aborted) return null
    if (active.current === current) active.current = null
    setReply(result)
    return result
  }, [])

  const restore = useCallback((next: ProbeReply<T>) => {
    active.current?.abort()
    active.current = null
    setReply(next)
  }, [])

  useLayoutEffect(() => clear, [clear])
  return { reply, run, clear, restore }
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
    <div role="alert" data-testid="probe-diagnostics-unavailable" className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/30 p-3 text-sm">
      <span className="min-w-0 break-words">{t(`metrics.diagnostics.problems.${code}`)}</span>
      {retry && <Button type="button" size="sm" variant="outline" className="min-h-10 shrink-0 sm:min-h-0" onClick={retry}>{t('common.retry')}</Button>}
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
    <Button
      type="button"
      data-testid={`probe-${id}`}
      aria-pressed={active}
      onClick={() => { if (!active) onSelect() }}
      variant={active ? 'secondary' : 'ghost'}
      size="sm"
      className="min-h-10 min-w-0 whitespace-normal sm:min-h-0 aria-pressed:text-primary"
    >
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
  const { reply, run, clear, restore } = useTransientRead<ProbeDetails>()
  const [threadMode, setThreadMode] = useState<'top' | 'deadlocks' | number>('top')
  const [logMode, setLogMode] = useState<'search' | 'tail'>('search')
  const [direction, setDirection] = useState<Direction | 'all'>('all')
  const [term, setTerm] = useState('')
  const [lastList, setLastList] = useState<ProbeSuccess | null>(null)
  const needsTerm = category === 'player' || (category === 'logs' && logMode === 'search')
  const disabled = reply === 'pending' || (needsTerm && !term.trim())

  const submit = (query: ProbeQuery) => {
    const pending = run((signal) => queryProbe(instanceId, query, signal))
    if (query.category === 'threads' && query.mode !== 'dump') {
      void pending.then((result) => {
        if (result && result.available && result.data.category === 'threads' && result.data.mode !== 'dump') {
          setLastList(result)
        }
      })
    }
    return pending
  }

  const clearResult = () => {
    clear()
    setLastList(null)
  }

  function query(offset?: number) {
    if (disabled) return
    switch (category) {
      case 'threads':
        if (typeof threadMode === 'number') return submit({ category, mode: 'dump', threadId: threadMode })
        setLastList(null)
        return submit({ category, mode: threadMode })
      case 'player': {
        const name = term.trim()
        setTerm('')
        return submit({ category, name })
      }
      case 'logs':
        return submit(logMode === 'search'
          ? { category, mode: logMode, query: term.trim(), offset }
          : { category, mode: logMode })
      case 'evidence': {
        const untilMs = Date.now()
        return submit({
          category,
          sinceMs: untilMs - 30 * 60 * 1000,
          untilMs,
          direction: direction === 'all' ? undefined : direction,
        })
      }
    }
  }

  function inspect(threadId: number) {
    setThreadMode(threadId)
    void run((signal) => queryProbe(instanceId, { category: 'threads', mode: 'dump', threadId }, signal))
  }

  function backToList() {
    if (!lastList) {
      clearResult()
      setThreadMode('top')
      return
    }
    setThreadMode(lastList.data.category === 'threads' && lastList.data.mode === 'deadlocks' ? 'deadlocks' : 'top')
    restore(lastList)
  }

  return (
    <div className="min-w-0 space-y-3">
      <form autoComplete="off" className="flex min-w-0 flex-wrap items-end gap-2" onSubmit={(event) => { event.preventDefault(); void query() }}>
        {category === 'threads' && (
          <div className="flex max-w-full min-w-0 flex-wrap items-center gap-1" role="group" aria-label={t('metrics.diagnostics.threads')}>
            {(['top', 'deadlocks'] as const).map((mode) => (
              <Choice key={mode} id={`thread-${mode}`} active={threadMode === mode} onSelect={() => { clearResult(); setThreadMode(mode) }}>
                {t(`metrics.diagnostics.${mode}`)}
              </Choice>
            ))}
            {typeof threadMode === 'number' && (
              <span className="text-xs text-muted-foreground">{t('metrics.diagnostics.stack')} #{threadMode}</span>
            )}
          </div>
        )}
        {category === 'logs' && (
          <div className="flex max-w-full flex-wrap gap-1" role="group" aria-label={t('metrics.diagnostics.logs')}>
            {(['search', 'tail'] as const).map((mode) => (
              <Choice
                key={mode}
                id={mode === 'tail' ? 'log-mode' : 'log-search'}
                active={logMode === mode}
                onSelect={() => { clearResult(); setTerm(''); setLogMode(mode) }}
              >
                {t(`metrics.diagnostics.${mode}`)}
              </Choice>
            ))}
          </div>
        )}
        {needsTerm && (
          <label className="min-w-0 flex-[1_1_12rem] space-y-1 text-xs font-medium">
            <span>{category === 'player' ? t('metrics.diagnostics.playerName') : t('metrics.diagnostics.keyword')}</span>
            <Input
              data-testid={category === 'player' ? 'probe-player-name' : 'probe-log-query'}
              autoComplete="off"
              autoCapitalize="off"
              autoCorrect="off"
              spellCheck={false}
              maxLength={category === 'player' ? 64 : 256}
              value={term}
              onChange={(event) => { clearResult(); setTerm(event.target.value) }}
            />
          </label>
        )}
        {category === 'evidence' && (
          <div className="min-w-0 space-y-2">
            <p className="text-xs text-muted-foreground">{t('metrics.diagnostics.window')}</p>
            <div className="flex max-w-full flex-wrap gap-1" role="group" aria-label={t('metrics.diagnostics.direction')}>
              {(['all', 'INGRESS', 'EGRESS'] as const).map((item) => (
                <Choice key={item} id={`direction-${item}`} active={direction === item} onSelect={() => { clearResult(); setDirection(item) }}>
                  {t(`metrics.diagnostics.${item}`)}
                </Choice>
              ))}
            </div>
          </div>
        )}
        <Button type="submit" data-testid="probe-run" className="ms-auto min-h-10 sm:min-h-0" disabled={disabled}>
          <Search aria-hidden />{t('metrics.diagnostics.run')}
        </Button>
      </form>
      {reply === 'pending' ? <Pending /> : reply && (
        reply.available
          ? (
            <ProbeDiagnosticsResults
              reply={reply}
              inspect={inspect}
              next={(offset) => { void query(offset) }}
              onBack={lastList ? backToList : undefined}
              highlight={category === 'logs' && logMode === 'search' ? term.trim() : ''}
            />
          )
          : <Problem code={reply.reasonCode} />
      )}
    </div>
  )
}

/** 诊断只接受经过实例画像与会话权限裁剪的入口。 */
interface ProbeDiagnosticsProps {
  instanceId: number
}

function Workspace({ instanceId, allowPlayer, allowLogs }: ProbeDiagnosticsProps & { allowPlayer: boolean; allowLogs: boolean }) {
  const { t } = useTranslation()
  const { reply: directory, run: runDirectory, clear: clearDirectory } = useTransientRead<ProbeCategory[]>()
  const [selected, setSelected] = useState<ProbeCategory | null>(null)
  const lastInstance = useRef(instanceId)
  const mounted = useRef(false)

  const load = useCallback(
    () => runDirectory((signal) => readProbeDirectory(instanceId, signal)),
    [instanceId, runDirectory],
  )

  // 离屏 Activity 会使 effect 重新运行。首轮挂载读取一次目录；同一实例隐藏再激活不重查，
  // 只有实例真正改变时才丢弃旧目录并重新读取。
  useEffect(() => {
    const firstMount = !mounted.current
    mounted.current = true
    if (firstMount) {
      void load()
      return
    }
    if (lastInstance.current === instanceId) return
    clearDirectory()
    setSelected(null)
    lastInstance.current = instanceId
    void load()
  }, [clearDirectory, instanceId, load])

  useLayoutEffect(() => clearDirectory, [clearDirectory])

  const categories = directory && directory !== 'pending' && directory.available
    ? directory.data.filter((item) => item === 'threads' || (item === 'player' ? allowPlayer : allowLogs))
    : []
  const current = selected && categories.includes(selected) ? selected : categories[0]
  const retry = () => { void load() }

  return (
    <section data-testid="probe-diagnostics-workspace" data-probe-diagnostics="workspace" className="min-w-0">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-baseline gap-2">
          <Stethoscope className="size-3.5 shrink-0 text-primary" aria-hidden="true" />
          <h3 className="text-xs font-semibold">{t('metrics.diagnostics.title')}</h3>
          <p className="break-words text-[10px] text-muted-foreground [overflow-wrap:anywhere]">{t('metrics.diagnostics.description')}</p>
        </div>
      </div>

      <div className="mt-2 grid min-w-0 grid-cols-1 items-start gap-3 lg:grid-cols-[140px_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-1">
          {directory && directory !== 'pending' && directory.available && current && (
            <div
              role="group"
              aria-label={t('metrics.diagnostics.category')}
              className="flex min-w-0 gap-1 overflow-x-auto lg:flex-col lg:overflow-visible"
            >
              {categories.map((item) => (
                <Choice key={item} id={`category-${item}`} active={item === current} onSelect={() => setSelected(item)}>
                  {t(`metrics.diagnostics.${item}`)}
                </Choice>
              ))}
            </div>
          )}
          <p className="hidden px-1 pt-1 text-[10px] leading-4 text-muted-foreground/80 lg:block">
            {t('serverConsole.monitorDiagnosticsHint')}
          </p>
        </div>

        <div className="min-w-0 space-y-3 rounded-lg border border-border/60 bg-background/60 p-3">
          {directory === 'pending' ? <Pending directory /> : null}

          {directory === null ? (
            <div className="flex min-w-0 flex-wrap items-center gap-2 rounded-md border border-dashed border-border/70 bg-muted/15 p-3 text-xs text-muted-foreground">
              <span className="min-w-0 break-words">{t('metrics.diagnostics.hint')}</span>
              <Button type="button" size="sm" variant="outline" className="ms-auto min-h-10 sm:min-h-0" onClick={retry}>
                {t('common.retry')}
              </Button>
            </div>
          ) : null}

          {directory && directory !== 'pending' && !directory.available ? <Problem code={directory.reasonCode} retry={retry} /> : null}

          {directory && directory !== 'pending' && directory.available && !current ? <Problem code="EMPTY" retry={retry} /> : null}

          {directory && directory !== 'pending' && directory.available && current && (
            <>
              {directory.truncated && <p className="text-xs text-muted-foreground">{t('metrics.diagnostics.truncated')}</p>}
              <QueryPanel key={current} category={current} instanceId={instanceId} />
            </>
          )}
        </div>
      </div>
    </section>
  )
}

export default function ProbeDiagnostics({ instanceId }: ProbeDiagnosticsProps) {
  const { hasPerm, loaded, roleKey, isPlatformAdmin } = usePermissionsStore()
  const authenticated = useAuthStore((state) => state.isAuthenticated)
  const userId = useAuthStore((state) => state.claimsUserId)
  if (!authenticated || !loaded || !hasPerm('instance.read') || !hasPerm('monitor.read')) return null
  const allowPlayer = hasPerm('player.read')
  const allowLogs = hasPerm('log.read')
  return (
    <Workspace
      key={`${instanceId}:${userId}:${roleKey}:${isPlatformAdmin}:${allowPlayer}:${allowLogs}`}
      instanceId={instanceId}
      allowPlayer={allowPlayer}
      allowLogs={allowLogs}
    />
  )
}
