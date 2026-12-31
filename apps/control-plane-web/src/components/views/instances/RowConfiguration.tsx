import { useTranslation } from 'react-i18next'
import { launchSummary } from '@/lib/instances/launch-summary'
import { fmtBytes } from '@/lib/metrics/metrics-format'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { InstanceMetricSnapshot } from './InstanceRowMetrics'

export interface RowConfigurationProps {
  inst: InstanceInfo
  metrics?: Pick<InstanceMetricSnapshot, 'cpuPct' | 'memUsedBytes'>
}

export function RowConfiguration({ inst, metrics }: RowConfigurationProps) {
  const { t } = useTranslation()
  if (inst.status !== 'RUNNING') {
    const launch = launchSummary(inst)
    const args = [
      inst.processType ?? inst.type,
      launch.major && 'Java ' + launch.major,
      [launch.minHeap && '-Xms' + launch.minHeap, launch.maxHeap && '-Xmx' + launch.maxHeap].filter(Boolean).join(' '),
      launch.jar,
    ].filter(Boolean)
    return (
      <div
        data-testid="instance-row-config"
        title={t('instanceOps.staticTitle', '启动配置')}
        className="mt-1 text-[11px] leading-4 font-normal whitespace-normal text-muted-foreground [overflow-wrap:anywhere]"
      >
        {args.join(' · ') || t('instanceOps.unknown', '未指定')}
      </div>
    )
  }
  const cpu = metrics?.cpuPct
  const fields = [
    ['pid', 'PID', inst.pid && inst.pid > 0 ? inst.pid : '—'],
    ['port', t('instanceOps.port', '端口'), inst.serverPort || '—'],
    ['cpu', t('nodes.cpu', 'CPU'), cpu == null ? '—' : cpu.toFixed(cpu > 0 && cpu < 10 ? 1 : 0) + '%'],
    ['memory', t('nodes.memory', '内存'), metrics?.memUsedBytes != null ? fmtBytes(metrics.memUsedBytes) : '—'],
  ] as const
  // 以名称单元格的实际宽度排版，手动调列宽和展开分组侧栏也会改变可用空间。
  return (
    <div className="@container/runtime mt-1">
      <div
        data-testid="instance-row-runtime"
        role="group"
        aria-label={t('instanceOps.runningTitle', '运行配置')}
        className="grid grid-cols-1 gap-x-2 gap-y-0.5 text-[11px] leading-4 font-normal whitespace-normal text-muted-foreground tabular-nums @[156px]/runtime:grid-cols-2 @[352px]/runtime:grid-cols-4"
      >
        {fields.map(([key, label, value]) => (
          <span key={key} data-field={key}>
            {label} <span className="font-medium whitespace-nowrap text-foreground">{value}</span>
          </span>
        ))}
      </div>
    </div>
  )
}
