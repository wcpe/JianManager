import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'
import { PROBE_DEPLOY_TIMEOUT_MS } from '@/lib/instances/probe-deployment'

export interface ArtifactPackage {
  id: number
  key: string
  name: string
  assetType: string
  defaultVersionId: number
}

export interface ArtifactSource {
  id: number
  packageId: number
  provider: string
  name: string
  enabled: boolean
  lastSyncedAt: string | null
  lastError: string
}

export interface ArtifactVersion {
  id: number
  packageId: number
  sourceId: number
  version: string
  releaseRef: string
  assetName: string
  expectedSha256: string
  assetId: number
  cachedAt: string | null
  lastError: string
}

export interface ServerProbeCatalog {
  package: ArtifactPackage
  sources: ArtifactSource[]
  versions: ArtifactVersion[]
}

export interface SelectableProbeVersions {
  package: ArtifactPackage
  versions: ArtifactVersion[]
}

export interface ProbeVersionSelection {
  instanceId: number
  versionId: number
  resolvedVersion: ArtifactVersion
  origin: 'global' | 'node' | 'instance'
}

export interface NodeProbeVersion {
  nodeId: number
  versionId: number
}

/** 一键准备 ServerProbe 的结果（对应后端 Bootstrap 响应）。 */
export interface ServerProbeBootstrapResult {
  ready: boolean
  version: string
  versionId: number
  assetName: string
  sha256: string
  /** 版本来源类型：github-release / local-upload。 */
  source: string
  /** 字节早已在 CAS，本次未重新下载。 */
  reused: boolean
  /** 执行后的全局默认版本。 */
  defaultVersion: number
  /** 本次是否顺带设置了默认（已有默认时恒为 false）。 */
  defaultSet: boolean
  /** 是否已配置 platform.public_base_url（Worker 回拉 jar 的前提）。 */
  publicBaseReady: boolean
  publicBase: string
  /** 插件桥是否可用（探针接入的能力前提）。 */
  bridgeReady: boolean
}

export function useServerProbeCatalog(options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: ['artifact-package', 'serverprobe'],
    queryFn: () => api.get<ServerProbeCatalog>('/artifact-packages/serverprobe').then((r) => r.data),
    enabled: options?.enabled ?? true,
  })
}

export function useSelectableProbeVersions(options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: ['probe-versions'],
    queryFn: () => api.get<SelectableProbeVersions>('/probe-versions').then((r) => r.data),
    enabled: options?.enabled ?? true,
  })
}

function invalidateProbeVersions(qc: ReturnType<typeof useQueryClient>) {
  return () => {
    qc.invalidateQueries({ queryKey: ['artifact-package', 'serverprobe'] })
    qc.invalidateQueries({ queryKey: ['probe-versions'] })
  }
}

export function useSyncServerProbeSource() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (sourceId: number) => api.post<{ created: number }>(`/artifact-packages/serverprobe/sources/${sourceId}/sync`).then((r) => r.data),
    onSuccess: invalidateProbeVersions(qc),
  })
}

/** 管理员从本地上传 ServerProbe jar，上传完成后即作为已缓存版本可供选择。 */
export function useUploadServerProbeVersion() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ version, file }: { version: string; file: File }) => {
      const form = new FormData()
      form.append('version', version)
      form.append('file', file)
      return api.post<ArtifactVersion>('/artifact-packages/serverprobe/versions/upload', form, {
        headers: { 'Content-Type': 'multipart/form-data' },
        timeout: SERVER_PROBE_TRANSFER_TIMEOUT_MS,
      }).then((r) => r.data)
    },
    onSuccess: invalidateProbeVersions(qc),
  })
}

/**
 * ServerProbe jar 传输类请求的超时（缓存与本地上传共用）。
 * 共享 api 实例的默认超时仅 10s，而 jar 常达数十 MB（v0.3.0 约 39MB，上传上限 64MiB）：
 * - 缓存：CP 从 GitHub Releases 拉取整个 jar，慢链路实测十分钟量级；被掐断会让在途下载
 *   中断成「写入临时文件失败: context canceled」，版本停在「尚未缓存」。
 * - 本地上传：请求体本身就是 jar，超时即丢失上传体，服务端只看到半截 multipart。
 * 取值与 CP 侧缓存下载自限超时对齐（30 分钟），既覆盖极慢链路也避免请求无限悬挂。
 */
const SERVER_PROBE_TRANSFER_TIMEOUT_MS = 30 * 60 * 1000

export function useCacheServerProbeVersion() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (versionId: number) => api.post<ArtifactVersion>(`/artifact-packages/serverprobe/versions/${versionId}/cache`, null, { timeout: SERVER_PROBE_TRANSFER_TIMEOUT_MS }).then((r) => r.data),
    onSuccess: invalidateProbeVersions(qc),
  })
}

export function useSetGlobalProbeVersion() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (versionId: number) => api.put<{ defaultVersionId: number }>('/artifact-packages/serverprobe/default-version', { versionId }).then((r) => r.data),
    onSuccess: invalidateProbeVersions(qc),
  })
}

export function useDeleteProbeVersion() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (versionId: number) => api.delete(`/artifact-packages/serverprobe/versions/${versionId}`),
    onSuccess: invalidateProbeVersions(qc),
  })
}

/**
 * 一键准备 ServerProbe：同步来源 → 选最新正式版（或指定版本）→ 校验缓存 → 缺默认时补默认。
 *
 * 幂等，可重复点击；返回结果里有公共基址/插件桥的实况，供界面直接解释「为什么还不能接入」。
 * 版本 jar 可达数十 MB，故与缓存/上传共用长超时。
 */
export function useBootstrapServerProbe() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (version?: string) =>
      api.post<ServerProbeBootstrapResult>(
        '/artifact-packages/serverprobe/bootstrap',
        version ? { version } : {},
        { timeout: SERVER_PROBE_TRANSFER_TIMEOUT_MS },
      ).then((r) => r.data),
    onSuccess: invalidateProbeVersions(qc),
  })
}

export function useNodeProbeVersion(nodeId: number, options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: ['node-probe-version', nodeId],
    queryFn: () => api.get<NodeProbeVersion>(`/nodes/${nodeId}/probe-version`).then((r) => r.data),
    enabled: (options?.enabled ?? true) && nodeId > 0,
  })
}

export function useSetNodeProbeVersion(nodeId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (versionId: number) => api.put<NodeProbeVersion>(`/nodes/${nodeId}/probe-version`, { versionId }).then((r) => r.data),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['node-probe-version', nodeId] }),
  })
}

export function useInstanceProbeVersion(instanceId: number) {
  return useQuery({
    queryKey: ['instance-probe-version', instanceId],
    queryFn: () => api.get<ProbeVersionSelection>(`/instances/${instanceId}/probe-version`).then((r) => r.data),
    enabled: instanceId > 0,
  })
}

export function useSetInstanceProbeVersion(instanceId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (versionId: number) => api.put(`/instances/${instanceId}/probe-version`, { versionId }, { timeout: PROBE_DEPLOY_TIMEOUT_MS }).then((r) => r.data),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ['instance-probe-version', instanceId] })
      qc.invalidateQueries({ queryKey: ['probe-update', instanceId] })
    },
  })
}
