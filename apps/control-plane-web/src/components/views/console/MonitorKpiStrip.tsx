import { useTranslation } from 'react-i18next'

import { Card } from '@jianmanager/ui/components/card'
import { cn } from '@jianmanager/ui'
import { isInstanceProcessStopped } from '@/lib/metrics/metrics-source'
import { readInstanceCpu, type InstanceMetricsData } from '@/lib/instances/instance-metrics'
import type { ServerStateResponse } from '@/lib/console/server-state'

type HealthState = 'reachable' | 'timeout' | 'unreachable' | 'unknown'

/** 迷你曲线点位：数值或 null（断点），x 轴等距。 */
export type KpiSparkPoints = readonly (number | null)[]

/** 监控页 KPI 顶栏入参：实例状态、实时指标、探针快照、声明端口与可选历史点位均由外壳注入。 */
export interface MonitorKpiStripProps {
  /** 实例运行状态；undefined = 实例尚未加载（健康态判为未知）。 */
  status?: string
  /** 实时指标；缺失时对应 KPI 显「—」。 */
  metrics?: InstanceMetricsData
  /** 探针全量状态快照（线程数回退与健康态来源）。 */
  serverState?: ServerStateResponse
  /** 实时指标中的探针可用位，作为旧全量快照不可用时的健康证据。 */
  probeAvailable?: boolean
  serverPort?: number
  queryPort?: number
  probePort?: number
  /** 顶部行内迷你曲线点位（CPU / 内存 / 线程），来自已共享的实时指标历史，不额外取数。 */
  sparks?: {
    cpu?: KpiSparkPoints
    memory?: KpiSparkPoints
    threads?: KpiSparkPoints
  }
  /** 实例启动时间（ISO），用于运行时长卡的副说明。 */
  startedAt?: string
  /** 处理器核数（来自实例或探针快照），用于 CPU 卡副说明。 */
  cpuCores?: number
}

/** 有限数值守卫：非数或缺测返回 null，避免把 0 / NaN 冒充真实读数。 */
function finiteNumber(value: number | undefined | null): number | null {
  return value != null && Number.isFinite(value) ? value : null
}

/** 正整数守卫（线程数等不允许 0 冒充有效读数）。 */
function positiveNumber(value: number | undefined | null): number | null {
  const n = finiteNumber(value)
  return n != null && n > 0 ? n : null
}

/** MB → 紧凑容量：≥1024 转 G（小值保留 1 位小数、≥10G 取整），否则显示 M。 */
function formatCapacityMb(mb: number): string {
  if (mb >= 1024) {
    const gb = mb / 1024
    return `${gb >= 10 ? Math.round(gb) : gb.toFixed(1).replace(/\.0$/, '')}G`
  }
  return `${Math.round(mb)}M`
}

/** 运行时长（秒）→ d/h/m/s 紧凑展示；无值或非正数显「—」。 */
function formatUptime(sec: number | null): string {
  if (sec == null || sec <= 0) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m`
  return `${Math.floor(sec)}s`
}

/** 健康四态：与端口健康面板同口径（未知 / 不可达 / 可达 / 超时）。 */
function resolveHealthState(status?: string, serverState?: ServerStateResponse, probeAvailable?: boolean): HealthState {
  if (status == null) return 'unknown'
  if (status !== 'RUNNING') return 'unreachable'
  if (probeAvailable || serverState?.available) return 'reachable'
  if (serverState?.connected) return 'timeout'
  return 'unknown'
}

const HEALTH_TONE: Record<HealthState, string> = {
  reachable: 'text-status-success',
  timeout: 'text-status-warning',
  unreachable: 'text-status-danger',
  unknown: 'text-muted-foreground',
}

const HEALTH_DOT: Record<HealthState, string> = {
  reachable: 'bg-status-success',
  timeout: 'bg-status-warning',
  unreachable: 'bg-status-danger',
  unknown: 'bg-muted-foreground/50',
}

/** 极简内联迷你曲线：只画折线与淡色面积，无坐标轴；点不足两个时退化为占位。 */
function MiniSpark({ points, className }: { points?: KpiSparkPoints; className?: string }) {
  const values = (points ?? []).filter((p): p is number => p != null && Number.isFinite(p))
  if (values.length < 2) return null
  const w = 100
  const h = 22
  const min = Math.min(...values)
  const max = Math.max(...values)
  const span = max - min || 1
  const step = w / (values.length - 1)
  const coords = values.map((v, i) => `${(i * step).toFixed(1)},${(h - 2 - ((v - min) / span) * (h - 4)).toFixed(1)}`)
  const line = coords.join(' ')
  return (
    <svg
      aria-hidden="true"
      viewBox={`0 0 ${w} ${h}`}
      preserveAspectRatio="none"
      className={cn('block h-5 w-full', className)}
    >
      <polygon points={`0,${h} ${line} ${w},${h}`} className="fill-current opacity-[0.08]" />
      <polyline
        points={line}
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  )
}

/** 单张 KPI 卡：标签 + 数值 + 可选副说明/迷你曲线，保持等宽数字与窄屏不溢出。 */
function KpiTile({
  testId,
  label,
  valueClassName,
  healthState,
  note,
  spark,
  sparkClassName,
  children,
}: {
  testId: string
  label: string
  valueClassName?: string
  healthState?: HealthState
  note?: string
  spark?: KpiSparkPoints
  sparkClassName?: string
  children: React.ReactNode
}) {
  return (
    <Card
      data-testid={testId}
      data-health-state={healthState}
      className="min-w-0 gap-0 px-2 py-1.5 sm:px-2.5 sm:py-2"
    >
      <div className="flex items-center justify-between gap-1.5 text-[10px] text-muted-foreground">
        <span className="truncate">{label}</span>
        {healthState && (
          <span aria-hidden="true" className={cn('size-1.5 shrink-0 rounded-full', HEALTH_DOT[healthState])} />
        )}
      </div>
      <div
        className={cn(
          // 避免默认 22.5px 行高让整排卡片多出半个像素，导致桌面滚轮提前停下。
          'mt-0.5 min-w-0 break-words text-[15px]/[22px] font-semibold tracking-[-.01em] tabular-nums',
          valueClassName,
        )}
      >
        {children}
      </div>
      {spark && spark.length >= 2 ? (
        <div className={cn('mt-1 min-w-0', sparkClassName)}>
          <MiniSpark points={spark} />
        </div>
      ) : note ? (
        <div className="mt-1 truncate text-[10px] text-muted-foreground" title={note}>
          {note}
        </div>
      ) : null}
    </Card>
  )
}

/**
 * 监控页 KPI 顶栏：六张 vitals 风格摘要卡覆盖 CPU/内存/线程/运行时长/健康状态/监听端口。
 *
 * 受控视图：不取数；数据缺失一律显「—」，健康态沿用端口面板四态语义并配状态圆点，
 * 端口按声明逐项展示 chips，未声明任何端口时给明确空态。CPU/内存/线程可选迷你曲线。
 */
export default function MonitorKpiStrip({
  status,
  metrics,
  serverState,
  probeAvailable,
  serverPort,
  queryPort,
  probePort,
  sparks,
  startedAt,
  cpuCores,
}: MonitorKpiStripProps) {
  const { t } = useTranslation()

  const stopped = isInstanceProcessStopped(status)
  const cpu = finiteNumber(readInstanceCpu(metrics))
  const cpuWarn = cpu != null && cpu > 85

  const mem = finiteNumber(metrics?.memoryMb)
  const heapMax = finiteNumber(metrics?.heapMaxMb) ?? 0
  const hasHeap = heapMax > 0
  const memWarn = hasHeap && mem != null && mem / heapMax > 0.9
  const memoryLabel = mem == null
    ? '—'
    : hasHeap
      ? `${formatCapacityMb(mem)} / ${formatCapacityMb(heapMax)}`
      : `${formatCapacityMb(mem)} RSS`
  const memoryNote = mem != null && hasHeap ? t('serverConsole.monitorKpiMemoryNote', { pct: Math.round((mem / heapMax) * 100) }) : undefined

  const threads = positiveNumber(metrics?.threads)
    ?? positiveNumber(serverState?.state?.jvm?.threadCount)
  const peakThreads = positiveNumber(serverState?.state?.jvm?.peakThreadCount)
  const uptime = formatUptime(finiteNumber(metrics?.uptimeSeconds))
  const health = resolveHealthState(status, serverState, probeAvailable)
  const cores = positiveNumber(cpuCores) ?? positiveNumber(serverState?.state?.jvm?.availableProcessors)
  const startedNote = startedAt && Date.parse(startedAt) > 0
    ? t('serverConsole.monitorKpiUptimeNote', { time: new Date(startedAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) })
    : undefined
  const probeNote = health === 'reachable'
    ? t('serverConsole.monitorKpiHealthProbe')
    : health === 'timeout'
      ? t('serverConsole.monitorKpiHealthNoProbe')
      : undefined

  const ports: { key: string; testId: string; label: string; value: number }[] = []
  if (positiveNumber(serverPort) != null) {
    ports.push({ key: 'game', testId: 'monitor-kpi-port-game', label: t('serverConsole.monitorKpi.portGame'), value: serverPort as number })
  }
  if (positiveNumber(queryPort) != null) {
    ports.push({ key: 'query', testId: 'monitor-kpi-port-query', label: t('serverConsole.monitorKpi.portQuery'), value: queryPort as number })
  }
  if (positiveNumber(probePort) != null) {
    ports.push({ key: 'probe', testId: 'monitor-kpi-port-probe', label: t('serverConsole.monitorKpi.portProbe'), value: probePort as number })
  }

  return (
    <div
      data-testid="monitor-kpi-strip"
      className={cn(
        'grid min-w-0 grid-cols-2 gap-1.5 sm:gap-2',
        // 常规手机用两行展示六项读数，为实例告警和时间筛选留出空间。
        !stopped && 'min-[22.5rem]:grid-cols-3 xl:grid-cols-6',
      )}
    >
      {!stopped && (
        <>
          <KpiTile
            testId="monitor-kpi-cpu"
            label={t('serverConsole.monitorKpi.cpu')}
            valueClassName={cn('font-mono', cpuWarn && 'text-status-warning')}
            note={cores ? t('serverConsole.monitorKpiCoreNote', { n: cores }) : undefined}
            spark={sparks?.cpu}
            sparkClassName="text-primary"
          >
            {cpu == null ? '—' : `${Math.round(cpu)}%`}
          </KpiTile>

          <KpiTile
            testId="monitor-kpi-memory"
            label={t('serverConsole.monitorKpi.memory')}
            valueClassName={cn('font-mono max-sm:text-[13px]', memWarn && 'text-status-warning')}
            note={memoryNote}
            spark={sparks?.memory}
            sparkClassName="text-status-info"
          >
            {memoryLabel}
          </KpiTile>

          <KpiTile
            testId="monitor-kpi-threads"
            label={t('serverConsole.monitorKpi.threads')}
            valueClassName="font-mono"
            note={peakThreads ? t('serverConsole.monitorKpiThreadsPeak', { n: peakThreads }) : undefined}
            spark={sparks?.threads}
            sparkClassName="text-muted-foreground"
          >
            {threads == null ? '—' : String(threads)}
          </KpiTile>

          <KpiTile
            testId="monitor-kpi-uptime"
            label={t('serverConsole.monitorKpi.uptime')}
            valueClassName="font-mono"
            note={startedNote}
          >
            {uptime}
          </KpiTile>
        </>
      )}

      <KpiTile
        testId="monitor-kpi-health"
        label={t('serverConsole.monitorKpi.health')}
        valueClassName={HEALTH_TONE[health]}
        healthState={health}
        note={probeNote}
      >
        {t(`serverConsole.monitorKpi.${health}`)}
      </KpiTile>

      <KpiTile
        testId="monitor-kpi-ports"
        label={t('serverConsole.monitorKpi.ports')}
        valueClassName="flex flex-wrap items-center gap-1 text-xs font-medium"
      >
        {ports.length === 0 ? (
          <span className="font-normal text-muted-foreground">{t('serverConsole.monitorKpi.noPorts')}</span>
        ) : (
          ports.map((port) => (
            <span
              key={port.key}
              data-testid={port.testId}
              className="inline-flex max-w-full flex-wrap items-center gap-1 rounded-md bg-muted/70 px-1.5 py-0.5"
            >
              <span className="text-muted-foreground">{port.label}</span>
              <span className="font-mono tabular-nums">:{port.value}</span>
            </span>
          ))
        )}
      </KpiTile>
    </div>
  )
}
