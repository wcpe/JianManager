import { useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import type { MetricSeriesResponse } from '@/api/metrics'
import { useMonitorData } from './useMonitorData'
import { readInstanceCpu, type InstanceMetricsData } from '@/lib/instances/instance-metrics'
import { ProcessPanel } from '@/components/views/instances/ProcessPanel'
import { HealthPanel } from '@/components/views/instances/HealthPanel'
import type { MonitorSectionKey } from '@/lib/instances/instance-monitor-sections'
import MonitorWorkspaceView from '@/components/views/console/MonitorWorkspaceView'
import MonitorKpiStrip from './MonitorKpiStrip'
import { MetricsTabContent } from './MetricsTabSegment'
import ServerStateSegment from './ServerStateSegment'
import ProbeDiagnostics from './ProbeDiagnostics'

/** 指标来源徽标文案：按实时指标可用性位给出来源名称。 */
function sourceLabelKey(metrics: InstanceMetricsData | undefined): string {
  if (!metrics) return 'serverConsole.monitorContextSourceUnavailable'
  if (metrics.probeAvailable) return 'serverConsole.monitorContextSourceProbe'
  if (metrics.slpAvailable) return 'serverConsole.monitorContextSourceSlp'
  if (metrics.queryAvailable) return 'serverConsole.monitorContextSourceQuery'
  return 'serverConsole.monitorContextSourceUnavailable'
}

/** 节点指标中的负数是缺测哨兵，进程分区必须转成不可用而非展示伪值。 */
function knownMetric(value: number | undefined, positive = false): number | undefined {
  if (value == null || !Number.isFinite(value) || value < 0 || (positive && value === 0)) return undefined
  return value
}

/**
 * 监控页签的应用接线层：顶部 KPI 摘要条 + 左侧导航工作区。
 *
 * 只负责分区渲染映射、导航徽标与「采集与刷新」上下文卡；KPI 取数与状态分区复用既有接线组件，
 * 当前激活分区与切换回调由外层控制台持有。
 */
export interface MonitorTabSegmentProps {
  instanceId: number
  series?: MetricSeriesResponse['series']
  sections: MonitorSectionKey[]
  activeSection: MonitorSectionKey
  onSectionChange: (section: MonitorSectionKey) => void
  /** 节点核对结果独立于探针，服务端快照不可用时仍可查看。 */
  processStatus?: ReactNode
}

export default function MonitorTabSegment({
  instanceId,
  series,
  sections,
  activeSection,
  onSectionChange,
  processStatus,
}: MonitorTabSegmentProps) {
  const { t } = useTranslation()
  const data = useMonitorData(instanceId, activeSection)
  const { instance, metrics, serverState, generation } = data
  const isBackend = instance?.role === 'backend'
  const processMetrics = useMemo(() => ({
    cpuPercent: readInstanceCpu(metrics),
    memoryMb: knownMetric(metrics?.memoryMb),
    heapMaxMb: knownMetric(metrics?.heapMaxMb),
    threads: knownMetric(metrics?.threads, true),
    uptimeSeconds: knownMetric(metrics?.uptimeSeconds, true),
  }), [metrics])

  const badges = useMemo<Partial<Record<MonitorSectionKey, { text: string; tone?: 'green' | 'amber' | 'neutral' }>>>(
    () => ({
      metrics: metrics?.probeAvailable
        ? { text: t('serverConsole.monitorBadgeLive'), tone: 'green' }
        : { text: t('serverConsole.monitorBadgeUnavailable'), tone: 'neutral' },
      server: serverState?.available
        ? { text: t('serverConsole.monitorBadgeSnapshot'), tone: 'neutral' }
        : undefined,
      diagnostics: { text: t('serverConsole.monitorBadgeOnDemand'), tone: 'amber' },
      process: { text: t('serverConsole.monitorBadgeNode'), tone: 'neutral' },
      health: instance?.status === 'RUNNING'
        ? { text: t('serverConsole.monitorBadgeRuntime'), tone: 'green' }
        : { text: t('serverConsole.monitorBadgeUnavailable'), tone: 'neutral' },
    }),
    [instance?.status, metrics?.probeAvailable, serverState?.available, t],
  )

  const context = (
    <>
      <div className="mb-2 flex items-center justify-between gap-2 text-[10px] font-semibold text-foreground/75">
        <span>{t('serverConsole.monitorContextTitle')}</span>
        <span className="font-mono font-normal text-muted-foreground">#{instanceId}</span>
      </div>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2 gap-y-1.5">
        <dt className="text-muted-foreground/70">{t('serverConsole.monitorContextSource')}</dt>
        <dd className="truncate text-right">{t(sourceLabelKey(metrics))}</dd>
        <dt className="text-muted-foreground/70">{t('serverConsole.monitorContextMetricsRate')}</dt>
        <dd className="truncate text-right font-mono">{t('serverConsole.monitorContextMetricsRateValue')}</dd>
        <dt className="text-muted-foreground/70">{t('serverConsole.monitorContextSnapshot')}</dt>
        <dd className="truncate text-right">{t('serverConsole.monitorContextSnapshotValue')}</dd>
        <dt className="text-muted-foreground/70">{t('serverConsole.monitorContextDiagnostics')}</dt>
        <dd className="truncate text-right">{t('serverConsole.monitorContextDiagnosticsValue')}</dd>
        <dt className="text-muted-foreground/70">{t('serverConsole.monitorContextProbe')}</dt>
        <dd className="truncate text-right">
          {metrics?.probeAvailable
            ? t('serverConsole.monitorContextProbeConnected')
            : t('serverConsole.monitorContextProbeDisconnected')}
        </dd>
      </dl>
    </>
  )

  return (
    <div data-testid="monitor-tab-segment" className="min-w-0 space-y-3">
      <MonitorKpiStrip instance={instance} metrics={metrics} serverState={serverState} series={series} />
      <MonitorWorkspaceView
        sections={sections}
        activeSection={activeSection}
        onSectionChange={onSectionChange}
        context={sections.length > 0 ? context : undefined}
        badges={badges}
        renderSection={(section) => {
          if (section === 'metrics') return <MetricsTabContent data={data} embedded />
          if (section === 'server' || section === 'process') {
            return (
              <>
                {processStatus}
                {section === 'process'
                  ? <ProcessPanel metrics={processMetrics} embedded />
                  : <ServerStateSegment instanceId={instanceId} />}
              </>
            )
          }
          if (section === 'health') {
            return (
              <HealthPanel
                status={instance?.status}
                serverPort={instance?.serverPort}
                queryPort={instance?.queryPort}
                probePort={instance?.probePort}
                serverState={isBackend ? serverState : undefined}
                probeAvailable={metrics?.probeAvailable}
              />
            )
          }
          return <ProbeDiagnostics key={`${generation}:${instance?.status}`} instanceId={instanceId} />
        }}
      />
    </div>
  )
}
