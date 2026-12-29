import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'

/**
 * 桥线路状态与事件订阅（见 docs/openapi/paths/bridge.yaml）。
 *
 * **只渲染不解释**：本模块按契约取回探针上报的原始通道事实
 * （连接态 / 队列 / 丢弃 / 在途重载），不做任何业务语义归类。
 * 这些数字描述的是「CP↔Worker↔探针」这条线路本身，与业务域无关。
 */

/**
 * 桥线路运行状态，字段对齐 OpenAPI `BridgeStatus` 与后端 `BridgeStatusResult`。
 *
 * 注意 `error` 的语义：它是**降级原因**而非「请求失败」。探针没连时后端仍回 200，
 * 只是把原因放在这里。所以面板不该因为它非空就渲染成错误页。
 */
export interface BridgeStatus {
  instanceId: number
  /** 探针是否已连入本机 Worker。 */
  connected: boolean
  connectionUnknown?: boolean
  /** 本次连接建立的时刻（RFC3339）。从未连过时缺省。 */
  connectedSince?: string
  /** 探针启动以来的重连次数。 */
  reconnectCount: number
  /** 最近一次断开的可读原因；从未断开为空串。 */
  lastDisconnectReason: string
  /** 待发送帧队列深度（探针侧三个池的待发之和）。 */
  queueDepth: number
  /** 因背压丢弃的帧数。**可靠事件不应丢弃**，故非零是明确的异常信号。 */
  droppedFrames: number
  /** 在途配置重载数。 */
  pendingReloads: number
  /** 探针协议版本。 */
  probeVersion: string
  /** 插件自报的运行版本，旧版探针不提供。 */
  runningVersion?: string
  /** 本次快照的采集时刻（RFC3339）。 */
  fetchedAt?: string
  /** 降级原因（节点未连 / 探针未连 / 查询失败）；正常时缺省。 */
  error?: string
}

/** 订阅设置请求体，字段对齐 OpenAPI `SubscriptionRequest`。 */
export interface BridgeSubscriptionRequest {
  topics: string[]
  domains: string[]
}

/** 订阅设置响应，字段对齐 OpenAPI。 */
export interface BridgeSubscriptionResult {
  applied: boolean
  topics: string[]
  domains: string[]
}

/** 取某实例的桥线路状态（GET /instances/:id/bridge/status）。 */
export async function fetchBridgeStatus(instanceId: number): Promise<BridgeStatus> {
  const { data } = await api.get<BridgeStatus>(`/instances/${instanceId}/bridge/status`)
  return data
}

/**
 * 设置事件主题订阅（PUT /instances/:id/bridge/subscription）。
 *
 * 语义（契约原话）：
 *   - 未设置过：探针全量上报
 *   - 设置后：只上报匹配 topics/domains 的事件 **+ 所有非业务事件**
 *     （connected / heartbeat / bridge_status 等不受过滤影响）
 *   - 幂等：重复 PUT 覆盖而非追加；传空数组表示「订阅全部」
 */
export async function setBridgeSubscription(
  instanceId: number,
  input: BridgeSubscriptionRequest,
): Promise<BridgeSubscriptionResult> {
  const { data } = await api.put<BridgeSubscriptionResult>(
    `/instances/${instanceId}/bridge/subscription`,
    input,
  )
  return data
}

/**
 * 桥线路状态的查询 hook。
 *
 * 轮询间隔取 15 秒而非后端缓存 TTL 的 30 秒：
 * 面板上这些指标（队列深度、丢弃帧）是排障时盯着看的，
 * 半 TTL 轮询能在缓存翻转后尽快反映，又不会把请求量翻倍。
 *
 * `retry: false`：探针不可达时后端仍回 200（用 error 字段表达），
 * 走到错误分支说明是权限/实例不存在这类不该重试的失败。
 */
export function useBridgeStatus(instanceId: number, enabled = true) {
  return useQuery({
    queryKey: ['bridge-status', instanceId],
    queryFn: () => fetchBridgeStatus(instanceId),
    enabled: enabled && instanceId > 0,
    staleTime: 15_000,
    refetchInterval: 15_000,
    retry: false,
  })
}

/**
 * 订阅设置的 mutation。
 *
 * 成功后同时失效桥状态：订阅会改变探针的上报量，队列深度等指标
 * 在订阅生效后会立刻变化，不失效会让人以为「设了没反应」。
 */
export function useSetBridgeSubscription(instanceId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: BridgeSubscriptionRequest) => setBridgeSubscription(instanceId, input),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['bridge-status', instanceId] })
    },
  })
}
