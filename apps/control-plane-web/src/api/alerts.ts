import { useAuthStore } from '@/stores/auth'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import api from '@/api/client'

// 实现已回迁应用侧（迁包已撤销），此处保留 re-export 维持既有导入路径。
import type { AlertRuleInfo, AlertEventInfo, CreateRuleBody, UpdateRuleBody, ChannelConfig, AlertChannelInfo, QQBindTaskInfo, QQBindResult } from '@/lib/alerts/alert-contracts'

export type { AlertRuleInfo, CreateRuleBody, UpdateRuleBody, ChannelConfig, AlertChannelInfo, QQBindTaskInfo, QQBindResult }


// ── 规则 ──

export function useAlertRules() {
  return useQuery({
    queryKey: ['alertRules'],
    queryFn: async () => {
      const { data } = await api.get<AlertRuleInfo[]>('/alerts/rules')
      return data
    },
  })
}

export function useCreateAlertRule() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: CreateRuleBody) => api.post('/alerts/rules', body),
    onSuccess: () => {
      toast.success('告警规则已创建')
      qc.invalidateQueries({ queryKey: ['alertRules'] })
    },
    onError: (err: { response?: { data?: { message?: string } } }) =>
      toast.error(err.response?.data?.message || '创建告警规则失败'),
  })
}


export function useUpdateAlertRule() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: UpdateRuleBody) => api.put(`/alerts/rules/${id}`, body),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['alertRules'] }),
    onError: (err: { response?: { data?: { message?: string } } }) =>
      toast.error(err.response?.data?.message || '更新失败'),
  })
}

export function useDeleteAlertRule() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/alerts/rules/${id}`),
    onSuccess: () => {
      toast.success('告警规则已删除')
      qc.invalidateQueries({ queryKey: ['alertRules'] })
    },
  })
}

// ── 事件 ──

export interface EventQuery {
  ruleId?: number
  resolved?: boolean
  acknowledged?: boolean
  level?: string
  triggerType?: string
  /** 模糊匹配 message。 */
  keyword?: string
  /** fired_at 下界（RFC3339）。 */
  from?: string
  /** fired_at 上界（RFC3339）。 */
  to?: string
  /** 页码，从 1 起。 */
  page?: number
  /** 每页条数（默认后端 50）。 */
  pageSize?: number
}

/** 告警事件分页响应（后端 GET /alerts/events 返回 {items,total}）。 */
export interface AlertEventPage {
  items: AlertEventInfo[]
  total: number
}

/** 
 * 告警事件分页查询。
 *
 * `options.enabled` 供调用方按当前 Tab 门控：事件列表原挂在事件 Tab 组件内，Radix 未激活即不挂载，
 * 因此只有在事件 Tab 才发起请求；视图受控化后 hook 归容器，改由该开关保住同一时机。
 */
export function useAlertEvents(params?: EventQuery, options?: { enabled?: boolean; refetchInterval?: number | false }) {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: ['alertEvents', params, viewer],
    queryFn: async () => {
      const { data } = await api.get<AlertEventPage>('/alerts/events', { params })
      return data
    },
    enabled: options?.enabled ?? true,
    // 事件 Tab 激活时由容器传 30s：未读角标已在轮询，列表不跟进会让两者长期不一致。
    refetchInterval: options?.refetchInterval ?? false,
    refetchIntervalInBackground: false,
  })
}

export function useUnreadAlertCount() {
  const viewer = useAuthStore(s => s.claimsUserId)
  return useQuery({
    queryKey: ['alertUnread', viewer],
    queryFn: async () => {
      const { data } = await api.get<{ unread: number }>('/alerts/events/unread-count')
      return data.unread
    },
    refetchInterval: 30000,
  })
}

export function useAcknowledgeEvent() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.post(`/alerts/events/${id}/ack`),
    onSuccess: () => {
      toast.success('告警已确认')
      qc.invalidateQueries({ queryKey: ['alertEvents'] })
      qc.invalidateQueries({ queryKey: ['alertUnread'] })
      qc.invalidateQueries({ queryKey: ['inbox'] })
      qc.invalidateQueries({ queryKey: ['notificationFeed'] })
      qc.invalidateQueries({ queryKey: ['notifications'] })
    },
  })
}

export function useMarkAllRead() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.post('/alerts/events/read-all'),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['alertEvents'] })
      qc.invalidateQueries({ queryKey: ['alertUnread'] })
      qc.invalidateQueries({ queryKey: ['inbox'] })
      qc.invalidateQueries({ queryKey: ['notificationFeed'] })
      qc.invalidateQueries({ queryKey: ['notifications'] })
    },
  })
}

// ── 通道 ──

export function useAlertChannels() {
  return useQuery({
    queryKey: ['alertChannels'],
    queryFn: async () => {
      const { data } = await api.get<AlertChannelInfo[]>('/alerts/channels')
      return data
    },
  })
}

export interface ChannelBody {
  name: string
  type: string
  enabled?: boolean
  config: ChannelConfig
}

export function useCreateAlertChannel() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: ChannelBody) => api.post('/alerts/channels', body),
    onSuccess: () => {
      toast.success('通道已创建')
      qc.invalidateQueries({ queryKey: ['alertChannels'] })
    },
    onError: (err: { response?: { data?: { message?: string } } }) =>
      toast.error(err.response?.data?.message || '创建通道失败'),
  })
}

export function useUpdateAlertChannel() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: ChannelBody & { id: number }) =>
      api.put(`/alerts/channels/${id}`, body),
    onSuccess: () => {
      toast.success('通道已更新')
      qc.invalidateQueries({ queryKey: ['alertChannels'] })
    },
    onError: (err: { response?: { data?: { message?: string } } }) =>
      toast.error(err.response?.data?.message || '更新通道失败'),
  })
}

export function useDeleteAlertChannel() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/alerts/channels/${id}`),
    onSuccess: () => {
      toast.success('通道已删除')
      qc.invalidateQueries({ queryKey: ['alertChannels'] })
    },
    onError: (err: { response?: { data?: { message?: string } } }) =>
      toast.error(err.response?.data?.message || '删除失败（可能被规则引用）'),
  })
}

export function useTestAlertChannel() {
  return useMutation({
    mutationFn: (id: number) => api.post(`/alerts/channels/${id}/test`),
    onSuccess: () => toast.success('测试通知已发送'),
    onError: (err: { response?: { data?: { message?: string } } }) =>
      toast.error(err.response?.data?.message || '测试发送失败'),
  })
}

// ── QQ 扫码接入与已发现群 ──
// 字段名与后端 QQDiscoveredGroup / QQGatewayConnection 的 JSON tag 对齐（camelCase，
// 与 AlertChannelInfo 等既有接口风格一致）；响应均不含 appSecret（密钥安全验收）。

/** 已发现群（后端 QQDiscoveredGroup 落库 GROUP_ADD_ROBOT 事件）。 */
export interface QQDiscoveredGroup {
  id: number
  groupOpenid: string
  opMemberOpenid: string
  firstSeenAt: string
  lastSeenAt: string
  sourceAppId: string
}

/** 
 * 已发现群列表响应：真实后端为分页信封 `{items,total}`（internal/controlplane/router/alert.go
 * QQGroups，devmock 同形状）；仍兼容纯数组，因为故障注入 / 历史 mock 可能给 `[]`
 * （见 normalizeQQDiscoveredGroups）。两种形状都有单测钉住（alerts.test.ts）。
 */
export type QQDiscoveredGroupList = QQDiscoveredGroup[] | { items: QQDiscoveredGroup[]; total: number }

/** 
 * 归一化群列表响应为数组（信封取 items，数组原样返回，空/半截响应退化为 `[]`）。
 * 用 `?? []` 是为了半截信封（后端漏 items 字段）不退化成 undefined 而崩在下游 `.map`。
 */
export function normalizeQQDiscoveredGroups(
  data: QQDiscoveredGroupList | undefined | null,
): QQDiscoveredGroup[] {
  if (!data) return []
  return Array.isArray(data) ? data : (data.items ?? [])
}

/**
 * 已发现群一页：items 用于展示，total 用于「共 N 个」计数。
 *
 * 为什么需要单独包一层 total：后端 `/qq/groups` 默认 pageSize=20（internal/controlplane/router/alert.go
 * 的 QQGroups 默认 pageSize），items 只会是其中一页。只拿 items.length 当「已发现群总数」会在
 * 超过 20 个群时静默少报，而这正是运维判断「机器人到底进了多少群」的唯一入口。
 */
export interface QQDiscoveredGroupPage {
  items: QQDiscoveredGroup[]
  total: number
}

/**
 * 归一化为「一页群 + 总数」，形状宽容与 {@link normalizeQQDiscoveredGroups} 一致。
 * total 取 `max(items.length, 信封 total)`：信封缺 total / 给小了都不能让计数低于实际展示到的条数。
 */
export function normalizeQQDiscoveredGroupsPage(
  data: QQDiscoveredGroupList | undefined | null,
): QQDiscoveredGroupPage {
  const items = normalizeQQDiscoveredGroups(data)
  const rawTotal = Array.isArray(data) || !data ? 0 : (data.total ?? 0)
  return { items, total: Math.max(items.length, rawTotal) }
}

/**
 * 已发现群列表（enabled=false 时不请求）。
 *
 * 群聊投递路径已从前端下线（QQ 平台拒绝群主动消息 40034105），但**群发现状态仍需可观测**：
 * 后端网关在连、`qq_discovered_groups` 在落库，运维却只能翻日志看「机器人进了哪些群」。
 * 现有调用点是通道对话框的只读折叠区（QQConnectivityPanel）——只看不选，不提供建群通道入口。
 */
export function useQQDiscoveredGroups(enabled = true, refetchInterval: number | false = false) {
  return useQuery({
    queryKey: ['qqDiscoveredGroups'],
    queryFn: async () => {
      const { data } = await api.get<QQDiscoveredGroupList>('/alerts/qq/groups')
      return normalizeQQDiscoveredGroupsPage(data)
    },
    enabled,
    refetchInterval,
  })
}

/**
 * 接入状态轮询节拍：30s。
 *
 * 网关掉线（1<<25 权限失效、4006 会话失效）后运维需要尽快看到，而这两个端点都是单条 SELECT/
 * 内存读，30s 对 CP 无感。不用更密是因为：① 对话框可能长时间开着，刷太快只是噪声；② 与
 * `useQQGatewayStatus` 现有 semantics 一致（组件卸载即停）。
 */
export const QQ_GATEWAY_POLL_MS = 30_000

/** QQ 网关连接状态（后端 QQGatewayConnection：connected/connecting/disconnected/error）。 */
export interface QQGatewayStatusInfo {
  appId: string
  status: string
  lastEventAt?: string | null
  lastError: string
}

/** 网关连接状态（轮询供接入视图实时展示；失败不抛 toast，由视图内联错误态）。 */
export function useQQGatewayStatus(refetchInterval: number | false = false) {
  return useQuery({
    queryKey: ['qqGatewayStatus'],
    queryFn: async () => {
      const { data } = await api.get<QQGatewayStatusInfo>('/alerts/qq/gateway/status')
      return data
    },
    refetchInterval,
  })
}

/** 
 * 生成 QQ 机器人分享链接（appId 为空 = 默认机器人；请求不带密钥、响应只有 url）。
 * 用 mutation 而不用 query：每次调用都重新生成，窗口聚焦等自动 refetch 不得静默触发。
 */
export function useCreateQQShareLink() {
  return useMutation({
    mutationFn: async (appId?: string) => {
      const { data } = await api.post<{ url: string }>('/alerts/qq/share-link', {
        appId: appId?.trim() || undefined,
      })
      return data
    },
  })
}

// ── QQ 扫码绑定（接入体验改造） ──
// 契约（internal/controlplane/router/alert.go）：
//   POST /alerts/qq/bind-task         → {taskId, qrUrl}；平台侧失败 502 BIND_TASK_FAILED
//   GET  /alerts/qq/bind-task/:taskId → {status}；仅 completed 追加 {appId, userOpenid, secretEnv}
// 响应**绝不含 appSecret 明文**——前端只把 secretEnv（形如 ${QQ-1020001}）填进表单。


/** 
 * 轮询节拍：2s。
 *
 * 上限约束来自平台频率限制（实测分享链接类接口约 9 次即被限流），故节拍不宜更密；
 * 对话框关闭（观察者销毁）后 react-query 会清掉定时器，不会继续打接口。
 */
export const QQ_BIND_POLL_MS = 2000

/** 创建扫码绑定任务（mutation：每次点击都重新申请，不参与缓存与自动重取）。 */
export function useCreateQQBindTask() {
  return useMutation({
    mutationFn: async () => {
      const { data } = await api.post<QQBindTaskInfo>('/alerts/qq/bind-task')
      return data
    },
  })
}

/** 绑定任务本地密钥已过期（后端 404 BIND_TASK_EXPIRED）——提示重扫即可，无需报错。 */
export function isBindTaskExpiredError(err: unknown): boolean {
  const status = (err as { response?: { status?: number } })?.response?.status
  return status === 404
}

/** 
 * 查询绑定任务结果（供对话框的轮询循环按 {@link QQ_BIND_POLL_MS} 节流调用）。
 *
 * 不用 react-query 轮询：这轮轮询的判活条件带「过期即重新申请」的副作用，且要暴露
 * 「清定时器」给卸载路径，交给一个显式循环比塞进 refetchInterval 更好读。接口形状与
 * 取消语义（组件卸载后不再请求）仍在组件侧保证。
 */
export async function fetchQQBindResult(taskId: string): Promise<QQBindResult> {
  const { data } = await api.get<QQBindResult>(`/alerts/qq/bind-task/${taskId}`)
  return data
}
