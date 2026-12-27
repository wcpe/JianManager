import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { useInstance } from '@/api/instances'
import { isInstanceProcessStopped } from '@/lib/metrics/metrics-source'
import { useInstanceMetrics } from '@/api/metrics'
import { useServerState } from '@/api/serverState'
import type { InstanceMetricsData } from '@/lib/instances/instance-metrics'
import type { MonitorSectionKey } from '@/lib/instances/instance-monitor-sections'
import MonitorWorkspaceView from '@/components/views/console/MonitorWorkspaceView'
import MonitorKpiStrip from './MonitorKpiStrip'
import MetricsTabSegment from './MetricsTabSegment'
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

/**
 * 监控页签的应用接线层：顶部 KPI 摘要条 + 左侧导航工作区。
 *
 * 只负责分区渲染映射、导航徽标与「采集与刷新」上下文卡；KPI 取数与状态分区复用既有接线组件，
 * 当前激活分区与切换回调由外层控制台持有。
 */
export interface MonitorTabSegmentProps {
  instanceId: number
  sections: MonitorSectionKey[]
  activeSection: MonitorSectionKey
  onSectionChange: (section: MonitorSectionKey) => void
}

export default function MonitorTabSegment({
  instanceId,
  sections,
  activeSection,
  onSectionChange,
}: MonitorTabSegmentProps) {
  const { t } = useTranslation()
  const { data: instance } = useInstance(instanceId)
  const live = !!instance && !isInstanceProcessStopped(instance.status)
  // 禁用查询后缓存里仍可能保留上次进程的采样，徽标和摘要均按当前进程状态取值。
  const { data: lastMetrics } = useInstanceMetrics(instanceId, live)
  const { data: lastState } = useServerState(instanceId, live)
  const metrics = live ? lastMetrics : undefined
  const serverState = live ? lastState : undefined

  const badges = useMemo<Partial<Record<MonitorSectionKey, { text: string; tone?: 'green' | 'amber' | 'neutral' }>>>(
    () => ({
      metrics: metrics?.probeAvailable
        ? { text: t('serverConsole.monitorBadgeLive'), tone: 'green' }
        : { text: t('serverConsole.monitorBadgeUnavailable'), tone: 'neutral' },
      server: serverState?.available
        ? { text: t('serverConsole.monitorBadgeSnapshot'), tone: 'neutral' }
        : undefined,
      diagnostics: { text: t('serverConsole.monitorBadgeOnDemand'), tone: 'amber' },
    }),
    [metrics?.probeAvailable, serverState?.available, t],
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
      <MonitorKpiStrip instance={instance} metrics={metrics} serverState={serverState} />
      <MonitorWorkspaceView
        sections={sections}
        activeSection={activeSection}
        onSectionChange={onSectionChange}
        context={sections.length > 0 ? context : undefined}
        badges={badges}
        renderSection={(section) => {
          if (section === 'metrics') return <MetricsTabSegment instanceId={instanceId} embedded />
          if (section === 'server') return <ServerStateSegment instanceId={instanceId} />
          return <ProbeDiagnostics instanceId={instanceId} />
        }}
      />
    </div>
  )
}
