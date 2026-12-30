import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowUpRight, ChevronRight, Cpu, Gauge, MemoryStick, Pin, PinOff, X } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { MiniBar } from '@jianmanager/ui/components/mini-bar'
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from '@jianmanager/ui/components/sheet'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import { resourceLevel, statusColorVar } from '@jianmanager/ui/lib/threshold'
import { OverviewLink, type OverviewLinkArgs } from './OverviewLink'
import { displayNumber, fmtBytes } from './overview-format'

export type AttributionGauge = 'cpu' | 'load' | 'memory'
export type GaugeSelection = { gauge: AttributionGauge; mode: 'preview' | 'pinned' } | null

export interface OverviewAttributionSnapshot {
  sampledAt: string | null
  freshness: string
  nodes: {
    nodeId: number
    nodeUuid: string
    name: string
    status: string
    cpuPct: number | null
    memoryUsedBytes: number | null
    memoryTotalBytes?: number | null
    loadPct?: number | null
    load5Pct?: number | null
    load15Pct?: number | null
    procsRunning?: number | null
    procsTotal?: number | null
    cpuBreakdown?: {
      user: number
      nice: number
      system: number
      idle: number
      iowait: number
      irq: number
      softirq: number
      steal: number
    } | null
    mounts?: {
      mountpoint: string
      totalBytes: number
      usedBytes: number
      usedPct: number
    }[]
  }[]
  topInstances: {
    instanceId: number
    instanceUuid: string
    instanceName: string
    cpuPct: number
    rssBytes: number
  }[]
  topProcesses: {
    instanceId: number
    instanceUuid: string
    instanceName: string
    pid: number
    name: string
    cpuPercent: number
    rssBytes: number
  }[]
  hostTopProcesses?: {
    nodeId: number
    nodeName: string
    pid: number
    comm: string
    cpuPct: number
    rssBytes: number
  }[]
}

function buildCpuBreakdownRows(b: {
  user: number
  nice: number
  system: number
  idle: number
  iowait: number
  irq: number
  softirq: number
  steal: number
}): { key: string; pct: number }[] {
  const all = [
    { key: 'user', pct: b.user },
    { key: 'system', pct: b.system },
    { key: 'idle', pct: b.idle },
    { key: 'iowait', pct: b.iowait },
    { key: 'nice', pct: b.nice },
    { key: 'irq', pct: b.irq },
    { key: 'softirq', pct: b.softirq },
    { key: 'steal', pct: b.steal },
  ].sort((x, y) => y.pct - x.pct)

  const head = all.slice(0, 4)
  const rest = all.slice(4)
  const restSum = rest.reduce((n, r) => n + r.pct, 0)
  // 只在「其余」确实有量时才加这一行：全为 0 时加一行 `其余 0.0%` 纯属占位。
  if (restSum > 0.05) head.push({ key: 'other', pct: restSum })
  return head
}

type SnapshotNode = OverviewAttributionSnapshot['nodes'][number]
type Section = 'overview' | 'host' | 'processes'

interface GaugeAttributionTooltipProps {
  gauge: AttributionGauge
  label: string
  /** 与仪表同源的集群百分数。负载 100 表示 1.00 倍。 */
  value?: number
  children: ReactNode
  caption?: ReactNode
  compact?: boolean
  selection: GaugeSelection
  onSelect: (selection: GaugeSelection) => void
  data?: OverviewAttributionSnapshot
  isLoading: boolean
  isError: boolean
  onRetry?: () => void
  renderLink?: (args: OverviewLinkArgs) => ReactNode
}

function loadRatio(value?: number | null) {
  return value == null || !Number.isFinite(value) ? '--' : (value / 100).toFixed(2) + '×'
}

function nodeReading(node: SnapshotNode, gauge: AttributionGauge) {
  if (node.status !== 'fresh') return '--'
  if (gauge === 'load') return loadRatio(node.loadPct)
  if (gauge === 'memory') return node.memoryUsedBytes == null ? '--' : fmtBytes(node.memoryUsedBytes)
  return displayNumber(node.cpuPct, '%')
}

function detailsAvailable(node: SnapshotNode) {
  return node.status === 'fresh' && !!(
    node.cpuBreakdown || node.mounts?.length || node.procsTotal != null ||
    node.load5Pct != null || node.load15Pct != null
  )
}

function HostDetails({ node }: { node: SnapshotNode }) {
  const { t } = useTranslation()
  return (
    <>
      {node.load5Pct != null || node.load15Pct != null ? (
        <>
          <h4>{t('dashboard.attributionLoadTiers')}</h4>
          <div className="jm-load-tiers">
            {([1, 5, 15] as const).map((n, i) => (
              <span key={n} aria-label={t(`dashboard.loadTier${n}`)}>
                {n}m <b>{displayNumber([node.loadPct, node.load5Pct, node.load15Pct][i], '%')}</b>
              </span>
            ))}
          </div>
        </>
      ) : null}
      {node.procsTotal != null && (
        <div className="jm-reading-row">
          <span>{t('dashboard.attributionProcs')}</span>
          <b>{displayNumber(node.procsRunning)} / {node.procsTotal}</b>
        </div>
      )}
      {node.cpuBreakdown && (
        <>
          <h4>{t('dashboard.attributionCpuBreakdown')}</h4>
          {buildCpuBreakdownRows(node.cpuBreakdown).map(row => (
            <div className="jm-reading-row" key={row.key}>
              <span>{t('dashboard.cpuPart.' + row.key)}</span>
              <MiniBar value={row.pct} level="info" className="jm-reading-meter" />
              <b>{displayNumber(row.pct, '%')}</b>
            </div>
          ))}
        </>
      )}
      {!!node.mounts?.length && (
        <>
          <h4>{t('dashboard.attributionMounts')}</h4>
          {node.mounts.slice(0, 5).map(m => (
            <div className="jm-reading-row" key={m.mountpoint}>
              <span className="truncate" title={m.mountpoint}>{m.mountpoint}</span>
              <b className={m.usedPct >= 90 ? 'text-status-danger' : undefined}>{displayNumber(m.usedPct, '%')}</b>
            </div>
          ))}
        </>
      )}
    </>
  )
}

function ResourceDetails({ data, gauge, renderLink, onPin }: {
  data: OverviewAttributionSnapshot
  gauge: AttributionGauge
  renderLink: GaugeAttributionTooltipProps['renderLink']
  onPin: () => void
}) {
  const { t } = useTranslation()
  const scroll = useRef<HTMLDivElement>(null)
  const [current, setCurrent] = useState<Section>('overview')
  const [hostId, setHostId] = useState<number>()
  const hosts = data.nodes.filter(detailsAvailable)
  const host = hosts.find(node => node.nodeId === hostId) ?? hosts[0]
  const unit = gauge === 'memory' ? 'RSS' : 'CPU'
  const usage = (cpu: number, rss: number) => gauge === 'memory' ? fmtBytes(rss) : displayNumber(cpu, '%')

  // 只移动浮层内部的滚动区，点选明细不会带动首页。
  function jump(section: Section) {
    const el = scroll.current
    const target = el?.querySelector<HTMLElement>(`[data-reading-section="${section}"]`)
    if (!el || !target) return
    onPin()
    el.scrollTop = target.offsetTop
    setCurrent(section)
  }

  return (
    <>
      <div role="group" className="jm-reading-nav" aria-label={t('dashboard.reading.sections')}>
        {(['overview', 'host', 'processes'] as const).map(id => (
          id !== 'host' || host ? (
            <button key={id} type="button" aria-pressed={current === id} onClick={() => jump(id)}>
              {t('dashboard.reading.' + id)}
            </button>
          ) : null
        ))}
      </div>
      <div
        className="jm-reading-body"
        ref={scroll}
        onScroll={event => {
          const el = event.currentTarget
          const sections = Array.from(el.querySelectorAll<HTMLElement>('[data-reading-section]'))
          const item = el.scrollTop + el.clientHeight >= el.scrollHeight - 1
            ? sections.at(-1)
            : sections.filter(section => section.offsetTop <= el.scrollTop + 12).at(-1)
          setCurrent((item?.dataset.readingSection as Section | undefined) ?? 'overview')
        }}
      >
        <section data-reading-section="overview">
          <h4>{t('dashboard.attributionByNode')}</h4>
          {data.nodes.slice(0, 5).map(node => (
            <OverviewLink key={node.nodeId} href={'/monitor?node=' + encodeURIComponent(node.nodeUuid)}
              className="jm-reading-row" renderLink={renderLink}>
              <span className="truncate">{node.name}</span>
              <small data-fresh={node.status === 'fresh'}>{t('dashboard.freshness.' + node.status)}</small>
              <b>{nodeReading(node, gauge)}</b>
              <ChevronRight aria-hidden />
            </OverviewLink>
          ))}
          {!data.nodes.length && <p>{t('dashboard.noData')}</p>}
          {gauge === 'load' ? <p>{t('dashboard.reading.loadHint')}</p> : (
            <>
              <h4><span>{t('dashboard.attributionTopInstances')}</span><span>{unit}</span></h4>
              {data.topInstances?.slice(0, 3).map(item => (
                <OverviewLink key={item.instanceId} href={'/monitor?instance=' + encodeURIComponent(item.instanceUuid)}
                  className="jm-reading-row" renderLink={renderLink}>
                  <span className="truncate">{item.instanceName}</span>
                  <b>{usage(item.cpuPct, item.rssBytes)}</b>
                  <ChevronRight aria-hidden />
                </OverviewLink>
              ))}
              {!data.topInstances?.length && <p>{t('dashboard.noData')}</p>}
            </>
          )}
        </section>
        {host && (
          <section data-reading-section="host">
            <div className="jm-reading-host">
              <span className="truncate">{host.name}</span>
              {hosts.length > 1 && (
                <Button type="button" variant="ghost" size="xs" onClick={() => {
                  onPin()
                  setHostId(hosts[(hosts.indexOf(host) + 1) % hosts.length]!.nodeId)
                }}>
                  {t('dashboard.reading.nextHost')} <ChevronRight aria-hidden />
                </Button>
              )}
            </div>
            <HostDetails node={host} />
          </section>
        )}
        <section data-reading-section="processes">
          <h4><span>{t('dashboard.attributionTopProcesses')}</span><span>{unit}</span></h4>
          {data.topProcesses?.slice(0, 4).map(item => (
            <OverviewLink key={item.instanceId + '-' + item.pid}
              href={'/monitor?instance=' + encodeURIComponent(item.instanceUuid)}
              className="jm-reading-row" renderLink={renderLink}>
              <span className="truncate">{item.instanceName} / {item.name || 'PID ' + item.pid}</span>
              <b>{usage(item.cpuPercent, item.rssBytes)}</b>
              <ChevronRight aria-hidden />
            </OverviewLink>
          ))}
          {!data.topProcesses?.length && <p>{t('dashboard.noData')}</p>}
          {!!data.hostTopProcesses?.length && (
            <>
              <h4><span>{t('dashboard.attributionHostProcesses')}</span><span>CPU</span></h4>
              {data.hostTopProcesses.slice(0, 5).map(item => (
                <div className="jm-reading-row" key={item.nodeId + '-' + item.pid}>
                  <span className="truncate">{item.comm || 'PID ' + item.pid}</span>
                  <small className="truncate">{item.nodeName}</small>
                  <b>{displayNumber(item.cpuPct, '%')}</b>
                </div>
              ))}
            </>
          )}
          {gauge === 'memory' && <p>{t('dashboard.resourceObservation')}</p>}
        </section>
      </div>
    </>
  )
}

export function GaugeAttributionTooltip({
  gauge, label, value, children, caption, compact, selection, onSelect, data, isLoading, isError, onRetry, renderLink,
}: GaugeAttributionTooltipProps) {
  const { t } = useTranslation()
  const mode = selection?.gauge === gauge ? selection.mode : null
  const pinned = mode === 'pinned'
  const trigger = useRef<HTMLButtonElement>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const restoreFocus = useRef(false)
  const Icon = { cpu: Cpu, memory: MemoryStick, load: Gauge }[gauge]
  const verdict = resourceLevel(value ?? Number.NaN)
  const pinLabel = t(pinned ? 'dashboard.reading.unpin' : 'dashboard.reading.pin')
  const time = !isError && data?.sampledAt ? new Date(data.sampledAt) : null

  function cancelClose() {
    if (timer.current !== null) clearTimeout(timer.current)
    timer.current = null
  }
  useEffect(() => cancelClose, [mode])
  useEffect(() => {
    const el = trigger.current
    if (!mode || !el || typeof IntersectionObserver === 'undefined') return
    const observer = new IntersectionObserver(([entry]) => {
      if (entry && !entry.isIntersecting) onSelect(null)
    }, { root: el.closest('[data-workspace-scroll]') })
    observer.observe(el)
    return () => observer.disconnect()
  }, [mode, onSelect])

  function show(next: 'preview' | 'pinned') {
    cancelClose()
    if (mode !== next) onSelect({ gauge, mode: next })
  }

  function leave() {
    cancelClose()
    if (mode === 'preview') timer.current = setTimeout(() => onSelect(null), 160)
  }

  const button = (
    <Button
      ref={trigger}
      type="button" variant="invisible" size="auto"
      aria-label={t('dashboard.resourceAttributionLabel', { label })}
      onMouseEnter={() => {
        cancelClose()
        if (!compact && !mode && selection?.mode !== 'pinned') show('preview')
      }}
      onMouseLeave={leave}
      onClick={event => {
        if (mode !== 'preview') return
        // 只有点击当前仪表才把悬停转换为固定。Esc 和外部点击始终关闭。
        event.preventDefault()
        show('pinned')
      }}
      className="group flex-col gap-0.5 rounded-sm [&_svg:not([class*='size-'])]:size-auto [&_svg_circle:last-child]:transition-[stroke-width] hover:[&_svg_circle:last-child]:stroke-[10] focus-visible:[&_svg_circle:last-child]:stroke-[10]"
    >
      {children}
      {caption}
    </Button>
  )

  const content = (
    <>
      <header className="jm-reading-header">
        <Icon className="size-4 text-primary" aria-hidden />
        <strong>{label}</strong>
        <b className="tabular-nums" style={{ color: statusColorVar(verdict) }}>
          {gauge === 'load' ? loadRatio(value) : displayNumber(value, '%')}
        </b>
        {verdict !== 'neutral' && <span style={{ color: statusColorVar(verdict) }}>{t('dashboard.loadVerdict.' + verdict)}</span>}
        <div className="ml-auto flex shrink-0 items-center">
          {!compact && <Button type="button" variant="ghost" size="icon" aria-label={pinLabel} title={pinLabel}
            aria-pressed={pinned} onClick={() => show(pinned ? 'preview' : 'pinned')}>
            {pinned ? <PinOff aria-hidden /> : <Pin aria-hidden />}
          </Button>}
          <Button type="button" variant="ghost" size="icon" aria-label={t('common.close')}
            onClick={() => { restoreFocus.current = true; onSelect(null) }}>
            <X aria-hidden />
          </Button>
        </div>
      </header>
      {isLoading ? <p role="status">{t('dashboard.resourceAttributionLoading')}</p>
        : isError || !data ? (
          <p role="alert">
            {t('dashboard.resourceAttributionUnavailable')}
            {onRetry && <Button size="sm" variant="outline" className="mt-2 block" onClick={onRetry}>{t('dashboard.reading.retry')}</Button>}
          </p>
        )
        : <ResourceDetails gauge={gauge} data={data} renderLink={renderLink} onPin={() => show('pinned')} />}
      <footer>
        <span className="truncate">
          {time && Number.isFinite(time.getTime()) ? time.toLocaleTimeString() : t('dashboard.sampleTimeUnknown')}
          {data && !isError && ' · ' + t('dashboard.freshness.' + data.freshness)}
        </span>
        <OverviewLink href="/monitor" className="inline-flex items-center gap-1 text-primary hover:underline" renderLink={renderLink}>
          {t('dashboard.viewFullMonitor')}<ArrowUpRight aria-hidden className="size-3.5" />
        </OverviewLink>
      </footer>
    </>
  )

  return (
    <div className="jm-home-gauge" data-slot="resource-gauge">
      <div className="flex min-w-0 flex-col items-center gap-0.5">
        {compact ? (
          <Sheet open={!!mode} onOpenChange={open => open ? show('pinned') : onSelect(null)}>
            <SheetTrigger asChild>{button}</SheetTrigger>
            <SheetContent side="bottom" className="jm-reading-sheet" aria-describedby={undefined}
              data-testid="overview-resource-attribution" data-gauge={gauge} data-mode={mode} showCloseButton={false}>
              <SheetTitle className="sr-only">{t('dashboard.resourceAttributionLabel', { label })}</SheetTitle>
              {content}
            </SheetContent>
          </Sheet>
        ) : (
          <Popover open={!!mode} onOpenChange={open => open ? show('pinned') : onSelect(null)}>
            <PopoverTrigger asChild>{button}</PopoverTrigger>
            <PopoverContent
              data-testid="overview-resource-attribution"
              data-gauge={gauge}
              data-mode={mode}
              aria-label={t('dashboard.resourceAttributionLabel', { label })}
              className="jm-reading-popover"
              align={gauge === 'cpu' ? 'start' : 'center'}
              sideOffset={8}
              collisionPadding={12}
              onMouseEnter={cancelClose}
              onMouseLeave={leave}
              onOpenAutoFocus={event => {
                restoreFocus.current = pinned
                if (!pinned) event.preventDefault()
              }}
              onEscapeKeyDown={() => { restoreFocus.current = pinned }}
              onInteractOutside={() => { restoreFocus.current = false }}
              onCloseAutoFocus={event => {
                event.preventDefault()
                if (restoreFocus.current) trigger.current?.focus({ preventScroll: true })
              }}
            >
              {content}
            </PopoverContent>
          </Popover>
        )}
      </div>
    </div>
  )
}
