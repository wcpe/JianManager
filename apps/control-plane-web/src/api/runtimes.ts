import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'

/** JDK 运行时视图行。 */
export interface NodeRuntimeItem {
  id: number
  nodeId: number
  /** 运行时类型。 */
  type: string
  /** JDK 厂商展示名。 */
  name: string
  majorVersion: number
  version: string
  arch: string
  path: string
  managed: boolean
  createdAt: string
}

/** 一条扫描发现的运行时候选。 */
export interface RuntimeCandidate {
  type: string
  vendor: string
  version: string
  majorVersion: number
  arch: string
  path: string
  /** 已在库（托管根下 / DB 已登记同路径）：默认不勾选、不可重复入库。 */
  alreadyRegistered: boolean
}

/** JDK 登记请求体。 */
export interface RegisterRuntimeBody {
  type: string
  name?: string
  vendor?: string
  majorVersion: number
  version: string
  arch?: string
  path: string
  managed?: boolean
}

/** GET /nodes/:id/runtimes — 统一 Runtime 视图（含 syncFromWorker 容忍语义）。 */
export function useNodeRuntimes(nodeId: number, opts?: { enabled?: boolean }) {
  return useQuery({
    queryKey: ['node-runtimes', nodeId],
    queryFn: async () => {
      const { data } = await api.get<NodeRuntimeItem[]>(`/nodes/${nodeId}/runtimes`)
      return data
    },
    enabled: !!nodeId && (opts?.enabled ?? true),
  })
}

/** POST /nodes/:id/runtimes/scan — 扫描节点常见安装路径回候选列表（节点离线 503）。 */
export function useScanRuntimes(nodeId: number) {
  return useMutation({
    mutationFn: (types?: string[]) =>
      api
        .post<{ candidates: RuntimeCandidate[] }>(`/nodes/${nodeId}/runtimes/scan`, { types: types ?? [] })
        .then((r) => r.data.candidates),
  })
}

/**
 * 探测结果（POST /nodes/:id/runtimes/probe）。
 *
 * `valid=false` 是**常规业务结果**而不是请求失败：用户输错路径、或那个路径确实不是
 * 该运行时，都返回 200 + valid=false + error 文案。界面直接把 error 显示在输入框下方，
 * 不该当成"服务出错"弹错误 toast。
 */
export interface RuntimeProbeResult {
  valid: boolean
  /** 失败原因（valid=false 时有值）。 */
  error?: string
  /** 探测成功时的候选（字段同扫描候选，alreadyRegistered 由 CP 按 DB 补标）。 */
  candidate?: RuntimeCandidate
}

/**
 * POST /nodes/:id/runtimes/probe — 探测**指定路径**上的运行时。
 *
 * 【为什么需要它】扫描（`useScanRuntimes`）只在节点上硬编码的常见目录里找。
 * 用户把运行时装在 /opt/my-runtime 这类位置时扫不到，但他自己知道路径。
 * 登记接口又要求提供 version/majorVersion——让用户手填既容易错也没必要，
 * 节点上跑一次 `java -version` 就是准确值。
 */
export function useProbeRuntime(nodeId: number) {
  return useMutation({
    mutationFn: (body: { type: string; path: string }) =>
      api.post<RuntimeProbeResult>(`/nodes/${nodeId}/runtimes/probe`, body, { timeout: 25_000 }).then((r) => r.data),
  })
}

/** POST /nodes/:id/runtimes — 登记单条运行时（扫描候选入库 / 手动登记泛化）。 */
export function useRegisterRuntime(nodeId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: RegisterRuntimeBody) =>
      api.post<NodeRuntimeItem>(`/nodes/${nodeId}/runtimes`, body).then((r) => r.data),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['node-runtimes', nodeId] })
      // type=jdk 落 node_jdks：JDK 列表与带引用视图一并失效。
      qc.invalidateQueries({ queryKey: ['node-jdks', nodeId] })
      qc.invalidateQueries({ queryKey: ['node-jdks-refs', nodeId] })
    },
  })
}

/** DELETE /nodes/:id/runtimes/:rid?type=jdk — 删除 JDK。 */
export function useDeleteRuntime(nodeId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, type }: { id: number; type: string }) =>
      api.delete(`/nodes/${nodeId}/runtimes/${id}?type=${encodeURIComponent(type)}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['node-runtimes', nodeId] })
      qc.invalidateQueries({ queryKey: ['node-jdks', nodeId] })
      qc.invalidateQueries({ queryKey: ['node-jdks-refs', nodeId] })
    },
  })
}
