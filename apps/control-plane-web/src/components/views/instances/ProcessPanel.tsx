import { readInstanceCpu } from '@/lib/instances/instance-metrics'
import { useTranslation } from 'react-i18next'
import { Cpu, Gauge, MemoryStick, Timer, Waypoints } from 'lucide-react'

import { Panel } from '@jianmanager/ui/components/panel'
import { Card } from '@jianmanager/ui/components/card'
import { cn } from '@jianmanager/ui'

/** 进程指标（本组件所需的最小结构；外壳传 API 返回项会结构兼容）。 */
export interface ProcessMetricsView {
  cpuAvailable?: boolean
  cpuPercent?: number
  memoryMb?: number
  /** JVM 堆上限；> 0 表示有 JVM 堆语义，否则按 RSS 呈现。 */
  heapMaxMb?: number
  /** 线程数；节点侧对非 JVM 进程恒返回 0（伪值），故 0 视为无数据。 */
  threads?: number
  uptimeSeconds?: number
}

/** 
 * 通用进程指标面板（§2.3.1）——不写死产品名，供二进制/beacon 与 BC 复用。
 *
 * 数据来自节点侧进程采集通道（`/instances/:id/metrics` 的 CPU/内存/线程/运行时长档）：
 * - 有 JVM 堆语义（heapMaxMb>0）展示「已用/上限」；无 JVM 堆（beacon 等原生二进制）展示 RSS。
 * - 探针缺失时**不伪造 -1 占位**，缺测项显「—」，与三态语义一致。
 * - `threads` 仅 ServerProbe（JVM）提供；节点侧对非 JVM 进程恒返回 0（伪值），故无数据时
 *   显「—」而非 0。
 *
 * 受控视图：不取数——指标经 props 注入，面板只做呈现与格式化。
 *
 * TODO(§2.3.1)：文件句柄（fd）与重启次数尚无数据源——需在 worker 指标通道补采
 * （`GetInstanceMetricsResponse` 增可用标记字段）后再落到本面板；当前不伪造占位值。
 */
export interface ProcessPanelProps {
  /** 进程指标；缺测项显「—」。 */
  metrics?: ProcessMetricsView
  /** 内嵌于监控工作区分区时不渲染 Panel 标题，仅保留统计卡。 */
  embedded?: boolean
}

export function ProcessPanel({ metrics, embedded = false }: ProcessPanelProps) {
  const { t } = useTranslation()

  const cpu = readInstanceCpu(metrics)
  const mem = metrics?.memoryMb
  const heapMax = metrics?.heapMaxMb ?? 0
  const hasHeap = heapMax > 0
  // threads <= 0 视为「无数据」（进程至少有 1 个线程，0 是节点侧占位伪值）。
  const threads = metrics?.threads ?? 0
  const threadsKnown = threads > 0
  const uptime = metrics?.uptimeSeconds

  const grid = (
    <div className={cn('grid grid-cols-2 gap-2 text-xs sm:grid-cols-4', !embedded && 'p-2')}>
      <ProcessStat
        icon={Cpu}
        label={t('process.cpu')}
        value={cpu == null ? '—' : `${Math.round(cpu)}%`}
        tone={cpu != null && cpu > 85 ? 'warn' : undefined}
      />
      <ProcessStat
        icon={MemoryStick}
        label={t('process.memory')}
        value={mem == null ? '—' : hasHeap ? `${formatMb(mem)} / ${formatMb(heapMax)}` : `${formatMb(mem)} RSS`}
        tone={hasHeap && mem != null && mem / heapMax > 0.9 ? 'warn' : undefined}
      />
      <ProcessStat icon={Waypoints} label={t('process.threads')} value={threadsKnown ? String(threads) : '—'} />
      <ProcessStat icon={Timer} label={t('process.uptime')} value={formatUptime(uptime)} />
    </div>
  )

  if (embedded) {
    return (
      <div data-testid="process-panel" className="min-w-0">
        {grid}
      </div>
    )
  }

  return (
    <Panel title={t('process.title')} data-testid="process-panel">
      {grid}
    </Panel>
  )
}

function ProcessStat({
  icon: Icon,
  label,
  value,
  tone,
}: {
  icon: typeof Gauge
  label: string
  value: string
  tone?: 'warn'
}) {
  return (
    /* 统计格：Card 只作外壳；格内是两段紧排文本（标签 + 数值，靠 mt-1 控距），故 gap-0。 */
    <Card className="gap-0 px-3 py-2">
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <Icon className="size-3.5 shrink-0" />
        <span>{label}</span>
      </div>
      <p className={cn('mt-1 text-sm font-semibold tabular-nums', tone === 'warn' && 'text-status-warning')}>{value}</p>
    </Card>
  )
}

function formatMb(v: number): string {
  if (!Number.isFinite(v)) return '—'
  if (v >= 1024) return `${(v / 1024).toFixed(1)}G`
  return `${Math.round(v)}M`
}

/** 运行时长（秒）人性化：Xd Yh / Xh Ym / Xm / Xs；无值显 —。 */
function formatUptime(sec?: number): string {
  if (!sec || sec <= 0) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m`
  return `${Math.floor(sec)}s`
}
