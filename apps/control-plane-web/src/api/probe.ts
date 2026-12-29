import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'
import { PROBE_DEPLOY_TIMEOUT_MS } from '@/lib/instances/probe-deployment'

/** 探针在线更新状态（409）：桥连接状态 + 运行版本 + 解析目标版本 + 上次推送时间。 */
export interface ProbeUpdateStatus {
  instanceId: number
  instanceUuid: string
  probeConnected: boolean
  connectionUnknown?: boolean
  /** 由当前桥会话报告。旧探针或断线时缺省。 */
  runningVersion?: string
  versionId: number
  version: string
  versionSha256: string
  versionOrigin: 'global' | 'node' | 'instance' | ''
  versionError?: string
  /** 兼容旧服务端响应；新版 UI 不再使用内嵌制品字段。 */
  embeddedVersion: string
  embeddedFingerprint: string
  embeddedAvailable: boolean
  librariesAvailable: boolean
  librariesBytes: number
  librariesShortSha: string
  lastPushedAt: string | null
}

/** 探针推送结果。 */
export interface ProbeUpdateResult {
  instanceId: number
  deployed: boolean
  restarted: boolean
  probeConnected?: boolean
  versionId: number
  version: string
  /** 兼容旧服务端响应；新版 UI 不再使用内嵌制品字段。 */
  embeddedVersion: string
  embeddedFingerprint: string
  librariesAvailable: boolean
  librariesBytes: number
  librariesShortSha: string
  message: string
}

/** 查询某实例探针在线更新状态（连接/运行版本/下发目标/上次推送）。 */
export function useProbeUpdateStatus(instanceId: number, enabled = true) {
  return useQuery({
    queryKey: ['probe-update', instanceId],
    queryFn: () => api.get<ProbeUpdateStatus>(`/instances/${instanceId}/probe/update`).then((r) => r.data),
    enabled: enabled && instanceId > 0,
    refetchInterval: enabled ? 15000 : false,
  })
}

/** 推送当前解析的探针版本到实例（restart=true 推送并重启使其立即生效）409。 */
export function useUpdateProbe(instanceId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (restart: boolean) =>
      api.post<ProbeUpdateResult>(`/instances/${instanceId}/probe/update`, { restart }, { timeout: PROBE_DEPLOY_TIMEOUT_MS }).then((r) => r.data),
    onSettled: () => { void qc.invalidateQueries({ queryKey: ['probe-update', instanceId] }) },
  })
}
