import { toast } from 'sonner'
import { useTranslation } from 'react-i18next'
import { useInstance } from '@/api/instances'
import { useInstanceMetrics } from '@/api/metrics'
import { useProbeUpdateStatus, useUpdateProbe } from '@/api/probe'
import { useInstanceProbeVersion, useSelectableProbeVersions, useSetInstanceProbeVersion } from '@/api/artifactVersions'
import { useInstanceCapabilities } from '@/lib/instances/capabilities'
import { ProbeSettingsCard, ProxyProbeStatus } from '@/components/views/console/ProbeSettingsCard'

/**
 * 实例设置中的 ServerProbe 管理区：探针安装、版本选择、下发与重启统一归设置，
 * 监控页只负责展示指标，不再混入改变实例运行环境的操作。
 */
export default function ProbeSettingsSegment({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const { data: inst, isLoading: instanceLoading } = useInstance(instanceId)
  const profile = useInstanceCapabilities(inst)
  const probeCapable = profile.sources?.metrics?.includes('probe') ?? false
  const probeApplicable = inst?.type === 'minecraft_java' && inst?.role !== 'proxy' && inst?.role !== 'beacon'
  const canDeploy = probeCapable && probeApplicable
  const proxy = inst?.type === 'minecraft_java' && inst.role === 'proxy'
  const running = inst?.status === 'RUNNING'
  const { data: metrics } = useInstanceMetrics(instanceId, running)
  const { data: status, isLoading: statusLoading, isError: statusError } = useProbeUpdateStatus(instanceId)
  const update = useUpdateProbe(instanceId)
  const { data: selectable } = useSelectableProbeVersions({ enabled: canDeploy })
  const { data: selection } = useInstanceProbeVersion(canDeploy ? instanceId : 0)
  const setVersion = useSetInstanceProbeVersion(instanceId)

  if (instanceLoading || statusLoading) {
    return <div className="p-3 text-xs text-muted-foreground" role="status">{t('common.loading')}</div>
  }
  if (!inst || statusError || !status) {
    return <div className="p-3 text-xs text-status-warning" role="alert">{t('probe.statusError')}</div>
  }
  const runtime = {
    bridgeConnected: !!status.probeConnected,
    connectionUnknown: status.connectionUnknown,
    metricsActive: running && !!metrics?.probeAvailable,
    runningVersion: status.runningVersion,
  }
  if (proxy) return <ProxyProbeStatus data={runtime} />
  if (!canDeploy) {
    return (
      <div className="rounded-lg border border-dashed px-3 py-4 text-xs text-muted-foreground" data-testid="probe-settings-unavailable">
        ServerProbe 仅适用于 Minecraft Java 后端实例；当前实例不提供探针安装设置。
      </div>
    )
  }

  return (
    <ProbeSettingsCard
      instanceId={instanceId}
      data={{
        ...runtime,
        version: status.version || '',
        versionOrigin: status.versionOrigin,
        lastPushedAt: status.lastPushedAt ?? undefined,
        versionId: status.versionId ?? 0,
        versionError: status.versionError ?? undefined,
        selectableVersions: (selectable?.versions ?? []).map((v) => ({ id: v.id, version: v.version })),
        selectionVersionId: selection?.versionId ?? 0,
        resolvedVersion: selection?.resolvedVersion?.version || '',
        updating: update.isPending,
        changing: setVersion.isPending,
      }}
      onUpdate={(restart) => update.mutateAsync(restart)}
      onVersionChange={(versionId) => setVersion.mutateAsync(versionId).then(() => undefined)}
      notify={(kind, message) => (kind === 'success' ? toast.success(message) : toast.error(message))}
    />
  )
}
