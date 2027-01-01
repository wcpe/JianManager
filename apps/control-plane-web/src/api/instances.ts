import { useMemo } from 'react'
import { keepPreviousData, queryOptions, useInfiniteQuery, useQuery, useMutation, useMutationState, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import api from '@/api/client'
import { removeServer } from '@/lib/console/server-selection'
import { apiErrorMessage } from '@/lib/shared/api-error'
import type { InstanceBatchAction, InstanceBatchResult } from '@/lib/instances/instance-batch'

/** 
 * 实例域查询缓存保留时长：控制台来回切换（页签/跨服）时命中缓存先呈现旧数据、
 * 后台刷新，避免每次回切都白屏等待。默认 gcTime 5 分钟不够覆盖运营者巡检节奏，提至 15 分钟。
 */
export const INSTANCE_QUERY_GC_TIME_MS = 15 * 60_000

// 实例实体类型已回迁应用侧（迁包已撤销）；此处转出，调用点零改动。
import type { InstanceInfo } from '@/lib/instances/instance-types'
export type { InstanceInfo } from '@/lib/instances/instance-types'

export { isProvisioningInstance, isRebuildingInstance } from '@/lib/instances/instance-lifecycle-status'

/** 实例列表多维筛选参数：任意组合，留空表示该维度不过滤。 */
export interface InstanceListParams {
  nodeId?: number
  status?: string
  groupId?: number
  instanceGroupId?: number
  processType?: string
  role?: string
  /** 群组（Network）ID。 */
  networkId?: number
  /** 环境维度（dev/test/prod），对应 `env:` 前缀标签。 */
  env?: string
  /** 单个自由标签精确匹配。 */
  tag?: string
}

export interface InstanceSearchParams extends InstanceListParams {
  /** 名称子串搜索。 */
  q?: string
  /** 
   * 按实例 uuid 精确查。用于把 URL 里的实例 uuid（下钻深链 `?instance=<uuid>`）解析成数字 id，
   * 无需为此拉全量实例列表。
   */
  uuid?: string
  sort?: 'name' | 'status' | 'createdAt' | 'nodeId' | 'serverPort' | 'role'
  order?: 'asc' | 'desc'
  page?: number
  pageSize?: number
}

export interface InstanceSearchResult {
  items: InstanceInfo[]
  total: number
  page: number
  pageSize: number
}

export interface InstanceNodeCount {
  nodeId: number
  count: number
}

export interface InstanceFilterOptions {
  envOptions: string[]
  tagOptions: string[]
}

export interface InstanceAggregate {
  total: number
  byStatus: Record<string, number>
  byNode: InstanceNodeCount[]
  byRole: Record<string, number>
  /** 
   * 按进程类型（direct / daemon / docker / rcon）的计数，含全部枚举键零补。
   * 有了它，统计页不必为一张「进程类型分布」图而拉全量实例列表。
   */
  byProcessType: Record<string, number>
}

/** 
 * 实例列表的兜底轮询间隔（阶段 6 补丁）。
 *
 * 【为什么删掉了原先的「过渡态 2 秒轮询」】原实现是
 * `some(STARTING || STOPPING) ? 2000 : false`，设计意图是「只在实例启停过程中加速刷新」。
 * 它有两个致命问题：
 *   1. **与 SSE 重复**。`api/events.ts` 的 `useInstanceEvents` 已经在推送 `state_change`
 *      并 `invalidateQueries(['instances'])`，其注释写明定位就是「替代轮询方案」。
 *      两套机制同时存在，等于每次状态变化都要走一遍推送 + 一遍轮询。
 *   2. **条件可能永久为真**。真实环境里实例卡在 STARTING（启动超时、端口占用、OOM）
 *      是常见故障，而非瞬时态；一旦如此，这些查询就退化为**永不停止的 2 秒轮询**。
 *      实测（devmock 把 2/5 状态随机设为过渡态且不收敛）：静止无操作时 6 秒内仍产生
 *      37 个请求、132 次 DOM 变更，每 2 秒触发约 440ms 的 React 渲染，页面持续发烫。
 *
 * 现在只留一个很长的兜底：SSE 是长连接，经代理/网关时仍可能被静默切断，
 * 兜底保证「推送万一失效，状态最终仍会收敛」。30 秒一次的固定开销可忽略，
 * 与原先动辄 2 秒一轮完全不是一个量级。
 */
const INSTANCE_FALLBACK_POLL_MS = 30_000

/** 
 * 获取实例列表（状态变化由 SSE 推送，兜底见 INSTANCE_FALLBACK_POLL_MS）。
 *
 * `enabled` 用于抑制「只在特定视图下才需要」的调用：例如监控页仅在下钻到实例层时才需要
 * 把 URL 里的实例 uuid 解析成 id，平台/节点层不该为这件事付千级全量列表的代价。
 */
export function useInstances(params?: InstanceListParams, enabled = true) {
  return useQuery({
    queryKey: ['instances', params],
    enabled,
    queryFn: async () => {
      const { data } = await api.get<InstanceInfo[]>('/instances', { params })
      return data
    },
    refetchInterval: INSTANCE_FALLBACK_POLL_MS,
  })
}

/** 分页搜索实例：用于 1000+ 实例页面，避免首屏拉取全集。 */
export function useInstanceSearch(params: InstanceSearchParams = {}, enabled = true) {
  return useQuery({
    queryKey: ['instances', 'search', params],
    enabled,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<InstanceSearchResult>('/instances/search', { params, signal })
      return data
    },
    refetchInterval: INSTANCE_FALLBACK_POLL_MS,
    /* 
      【换排序/翻页时保留上一批数据】此前换排序键会让查询进入 pending、`data` 变 undefined，
      列表页据此渲染整表骨架——用户看到的是一次全屏闪动，而不是「表格还在、只是内容更新」。
      保留旧数据后配合 `isFetching` 做局部淡出，才是列表页该有的手感。
    */
    placeholderData: keepPreviousData,
  })
}

/** 分页搜索实例（面向 1000+ 实例）。 */
export const useSearchInstances = useInstanceSearch

/** 无限分页实例搜索：滚动到未加载区域时按页补齐。 */
export function useInfiniteInstanceSearch(params: Omit<InstanceSearchParams, 'page'>, initialPage = 1) {
  return useInfiniteQuery({
    queryKey: ['instances', 'search', 'infinite', params, initialPage],
    initialPageParam: initialPage,
    queryFn: async ({ pageParam }) => {
      const { data } = await api.get<InstanceSearchResult>('/instances/search', {
        params: { ...params, page: pageParam },
      })
      return data
    },
    getNextPageParam: (lastPage) => {
      const loaded = lastPage.page * lastPage.pageSize
      return loaded < lastPage.total ? lastPage.page + 1 : undefined
    },
    refetchInterval: INSTANCE_FALLBACK_POLL_MS,
  })
}

/** 候选按筛选范围缓存，翻页和切换排序不重复查询。老控制面会把路径当作实例编号。 */
export function useInstanceFilterOptions(params: InstanceListParams & { q?: string }, enabled: boolean) {
  return useQuery({
    queryKey: ['instances', 'filter-options', params],
    queryFn: async ({ signal }) => {
      const response = await api.get<InstanceFilterOptions>('/instances/filter-options', {
        params,
        signal,
        validateStatus: (status) => status === 200 || status === 400 || status === 404,
      })
      return response.status === 200 ? response.data : null
    },
    enabled,
  })
}

/** 无筛选时统一使用空参数，使页眉、侧栏和主表共用同一份聚合计数。 */
export function useInstanceAggregate(params: InstanceListParams & { q?: string } = {}, enabled = true) {
  return useQuery({
    queryKey: ['instances', 'aggregate', params],
    // 推送意外断开时，状态汇总与分页数据按同一周期校正。
    refetchInterval: INSTANCE_FALLBACK_POLL_MS,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<InstanceAggregate>('/instances/aggregate', { params, signal })
      return data
    },
    enabled,
  })
}

/** 
 * 实例详情查询选项：useInstance 与悬停预取（`lib/instance-prefetch.ts`）共用
 * 同一 queryKey/queryFn/gcTime，保证预取结果能被后续 useInstance 直接命中。
 */
export function instanceQueryOptions(id: number) {
  return queryOptions({
    queryKey: ['instances', id],
    queryFn: async () => {
      const { data } = await api.get<InstanceInfo>(`/instances/${id}`)
      return data
    },
    gcTime: INSTANCE_QUERY_GC_TIME_MS,
  })
}

/** 
 * 获取实例详情（回切先呈现缓存后台刷新）。
 * 状态刷新同样走 SSE：`useInstanceEvents` 的 `invalidateQueries(['instances'])`
 * 前缀匹配会命中本 query 的 `['instances', id]`，故这里也只留兜底间隔。
 */
export function useInstance(id: number) {
  return useQuery({
    ...instanceQueryOptions(id),
    enabled: !!id,
    placeholderData: keepPreviousData,
    refetchInterval: INSTANCE_FALLBACK_POLL_MS,
  })
}

/** 同一 QueryClient 中的启停请求共享在途状态；不改写后端 status，避免预检未通过却先闪 STARTING。 */
const LIFECYCLE_MUTATION_KEY = ['instance-lifecycle'] as const
const lifecycleRequests = new WeakMap<QueryClient, Set<number>>()
type LifecycleAction = 'start' | 'stop' | 'restart' | 'kill'
class LifecycleRequestBusyError extends Error {}

async function postLifecycleRequest(qc: QueryClient, id: number, action: LifecycleAction) {
  let requests = lifecycleRequests.get(qc)
  if (!requests) { requests = new Set(); lifecycleRequests.set(qc, requests) }
  if (requests.has(id)) throw new LifecycleRequestBusyError('该实例已有启停请求进行中，请等待当前操作完成')
  requests.add(id)
  try {
    return await api.post(`/instances/${id}/${action}`)
  } finally {
    requests.delete(id)
  }
}

export interface InstanceLifecyclePending {
  starting: boolean
  stopping: boolean
  restarting: boolean
  busy: boolean
}
const NO_LIFECYCLE_PENDING: InstanceLifecyclePending = { starting: false, stopping: false, restarting: false, busy: false }

/** 只观察 mutation cache，不产生网络请求；页面可一次订阅后按实例 ID 下发给受控列表。 */
export function useInstanceLifecyclePendingMap(): ReadonlyMap<number, InstanceLifecyclePending> {
  const pending = useMutationState({
    filters: { mutationKey: LIFECYCLE_MUTATION_KEY, status: 'pending' },
    select: (mutation) => ({ id: mutation.state.variables as number, action: mutation.options.mutationKey?.[1] as LifecycleAction }),
  })
  return useMemo(() => {
    const map = new Map<number, InstanceLifecyclePending>()
    for (const { id, action } of pending) {
      const current = map.get(id) ?? { ...NO_LIFECYCLE_PENDING }
      if (action === 'start') current.starting = true
      if (action === 'stop' || action === 'kill') current.stopping = true
      if (action === 'restart') current.restarting = true
      current.busy = true
      map.set(id, current)
    }
    return map
  }, [pending])
}

/** 接线层订阅该实例在任一入口发出的启动/停止/重启请求。 */
export function useInstanceLifecyclePending(id: number): InstanceLifecyclePending {
  return useInstanceLifecyclePendingMap().get(id) ?? NO_LIFECYCLE_PENDING
}

/**
 * 生命期动作结束后的缓存失效。
 *
 * 除了实例本身，还要失效**依赖运行态**的几类查询：启停会让指标、server-state、
 * 配额实时用量全部变旧。只失效 ['instances'] 时，详情页会继续显示旧 CPU/玩家数/
 * uptime，直到各自轮询周期（10s / 15s）才刷新，看起来像操作没生效。
 *
 * instanceId 未知时只失效实例列表，不扫全量指标缓存。
 */
function refreshInstanceQueries(qc: QueryClient, instanceId: number | undefined, stopping = false) {
  void qc.invalidateQueries({ queryKey: ['instances'] })
  if (instanceId == null) return
  // 列表前缀已覆盖详情。停止已受理时，旧页面可能仍短暂处于 RUNNING。
  // 只标记实时数据过期，避免向即将退出的进程追取指标；再次启用查询时会重取。
  const refetchType = stopping ? 'none' : 'active'
  void qc.invalidateQueries({ queryKey: ['instanceMetrics', instanceId], refetchType })
  void qc.invalidateQueries({ queryKey: ['server-state', instanceId], refetchType })
  void qc.invalidateQueries({ queryKey: ['instance-quota', instanceId] })
}

/** 重新取证，不经过启停请求通道。 */
export function useRecheckInstance() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationFn: async (id: number) => (await api.post<InstanceInfo>(`/instances/${id}/recheck`)).data,
    onSuccess: (instance) => {
      qc.setQueryData(['instances', instance.id], instance)
      refreshInstanceQueries(qc, instance.id)
    },
    onError: (err: Error) => toast.error(apiErrorMessage(err, t('instances.lifecycle.recheckFailed'))),
  })
}

/** 启动实例。 */
export function useStartInstance() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationKey: [...LIFECYCLE_MUTATION_KEY, 'start'],
    mutationFn: (id: number) => postLifecycleRequest(qc, id, 'start'),
    onSuccess: () => {
      toast.success(t('instances.lifecycle.toastStarting', { defaultValue: '实例启动中…' }))
    },
    onError: (err: Error) => {
      if (err instanceof LifecycleRequestBusyError) {
        toast.message(t('instances.lifecycle.requestBusy', { defaultValue: err.message }))
        return
      }
      toast.error(apiErrorMessage(err, t('instances.lifecycle.toastStartFailed', { defaultValue: '启动失败' })))
    },
    // 预检失败也会写 statusReason，失败分支必须刷新，不能只靠成功或下一次心跳。
    onSettled: (_data, _err, instanceId) => refreshInstanceQueries(qc, instanceId),
  })
}

/** 停止实例。 */
export function useStopInstance() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationKey: [...LIFECYCLE_MUTATION_KEY, 'stop'],
    mutationFn: (id: number) => postLifecycleRequest(qc, id, 'stop'),
    onSuccess: () => {
      toast.success(t('instances.lifecycle.toastStopping', { defaultValue: '实例停止中…' }))
    },
    onError: (err: Error) => {
      if (err instanceof LifecycleRequestBusyError) {
        toast.message(t('instances.lifecycle.requestBusy', { defaultValue: err.message }))
        return
      }
      toast.error(apiErrorMessage(err, t('instances.lifecycle.toastStopFailed', { defaultValue: '停止失败' })))
    },
    onSettled: (_data, err, instanceId) => refreshInstanceQueries(qc, instanceId, !err),
  })
}

/** 重启实例。 */
export function useRestartInstance() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationKey: [...LIFECYCLE_MUTATION_KEY, 'restart'],
    mutationFn: (id: number) => postLifecycleRequest(qc, id, 'restart'),
    onSuccess: () => {
      toast.success(t('instances.lifecycle.toastRestarting', { defaultValue: '实例重启中…' }))
    },
    onError: (err: Error) => {
      if (err instanceof LifecycleRequestBusyError) {
        toast.message(t('instances.lifecycle.requestBusy', { defaultValue: err.message }))
        return
      }
      toast.error(apiErrorMessage(err, t('instances.lifecycle.toastRestartFailed', { defaultValue: '重启失败' })))
    },
    onSettled: (_data, err, instanceId) => refreshInstanceQueries(qc, instanceId, !err),
  })
}

/** 强制终止实例。 */
export function useKillInstance() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationKey: [...LIFECYCLE_MUTATION_KEY, 'kill'],
    mutationFn: (id: number) => postLifecycleRequest(qc, id, 'kill'),
    onSuccess: () => {
      toast.success(t('instances.lifecycle.toastKilling'))
    },
    onError: (err: Error) => {
      if (err instanceof LifecycleRequestBusyError) {
        toast.message(t('instances.lifecycle.requestBusy', { defaultValue: err.message }))
        return
      }
      toast.error(apiErrorMessage(err, t('instances.lifecycle.toastKillFailed')))
    },
    onSettled: (_data, err, instanceId) => refreshInstanceQueries(qc, instanceId, !err),
  })
}

/** 
 * 接管运行态漂移：把实例工作目录下未被平台纳管的活进程接管进平台生命周期。
 * 后端语义为「先停止该外在进程，再以受管方式重新拉起」——成功后实例真正进入平台管理，
 * 面板状态与磁盘进程一一对应（此前可能显示 STOPPED 而磁盘在跑）。
 * 失败信息由后端定向给出（如进程无法停止），原样透传给后端 message。
 */
export async function adoptInstanceRuntime(id: number): Promise<{ message?: string }> {
  const { data } = await api.post<{ message?: string }>(`/instances/${id}/adopt-runtime`)
  return data
}

/** 
 * 接管运行态漂移的写操作 hook：成功后 toast 并失效实例列表/详情缓存，
 * 失败把后端定向 message（如「节点未连接」）原样透出。
 */
export function useAdoptInstanceRuntime() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationFn: (id: number) => adoptInstanceRuntime(id),
    onSuccess: (_data, id) => {
      toast.success(t('serverConsole.runtimeDriftAdoptDone'))
      // 接管会改状态与漂移字段：列表与详情缓存一并失效（详情 key 为 ['instances', id]）。
      void qc.invalidateQueries({ queryKey: ['instances'] })
      void qc.invalidateQueries({ queryKey: ['instances', id] })
    },
    onError: (err: unknown) => {
      toast.error(apiErrorMessage(err, t('serverConsole.runtimeDriftAdoptFailed')))
    },
  })
}

/** 重建损毁实例：复用已存搭建参数重跑搭建，无需重填；起后台任务，进度见任务中心。 */
export function useRebuildInstance() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.post(`/instances/${id}/rebuild`),
    onSuccess: () => {
      toast.success('实例重建中…')
      qc.invalidateQueries({ queryKey: ['instances'] })
      qc.invalidateQueries({ queryKey: ['tasks'] })
    },
    onError: (err: Error & { response?: { data?: { message?: string } } }) => {
      toast.error(err.response?.data?.message || '重建失败')
    },
  })
}

/** 可更新的实例字段（新增 tags：环境/标签维度）。 */
export interface UpdateInstanceBody {
  name?: string
  serverPort?: number
  startCommand?: string
  autoStart?: boolean
  autoRestart?: boolean
  /** 控制台编码显式配置：auto=自动+类型记忆，utf8/gbk=钉死。变更对下次启动生效。 */
  consoleEncoding?: string
  jdkId?: number
  /** 传数组（含空数组）覆盖标签；不传则不变。 */
  tags?: string[]
  expectedTags?: string[]
  /** 自定义启动环境变量：传对象（含空对象=清空）覆盖，不传则不变。变更对下次启动生效。 */
  envVars?: Record<string, string>
  /** docker 资源限额：传值（含 0=清除限制）覆盖，不传则不变。变更对下次启动生效。 */
  cpuLimit?: number
  memLimitMb?: number
  diskLimitMb?: number
}

/** 更新实例配置（含标签）。 */
export function useUpdateInstance() {
  const qc = useQueryClient()
  const { t } = useTranslation()
  return useMutation({
    mutationFn: ({ id, body }: { id: number; body: UpdateInstanceBody }) =>
      api.put<InstanceInfo>(`/instances/${id}`, body).then((r) => r.data),
    onSuccess: (_data, { id }) => {
      qc.invalidateQueries({ queryKey: ['instances'] })
      qc.invalidateQueries({ queryKey: ['instances', id] })
      // CPU/内存/磁盘限额变更会改变 effective quota（限额来源与待收紧值），
      // 不失效时详情页配额卡会继续显示旧值。
      qc.invalidateQueries({ queryKey: ['instance-quota', id] })
    },
    onError: (err: Error & { response?: { data?: { message?: string } } }) => {
      toast.error(err.response?.data?.message || t('instances.updateFailed', { defaultValue: '更新失败' }))
    },
  })
}

/** 实例环境（环境变量页签）：configured=自定义启动 env（可编辑源）、runtime=运行时进程实际环境。 */
export interface InstanceEnvData {
  configured: Record<string, string>
  runtime: Record<string, string> | null
  runtimeAvailable: boolean
  note: string
}

/** 查询实例环境：configured + 运行时实际环境；15s 轮询（运行时段随进程变化）。 */
export function useInstanceEnv(instanceId: number, enabled = true) {
  return useQuery({
    queryKey: ['instance-env', instanceId],
    queryFn: () => api.get<InstanceEnvData>(`/instances/${instanceId}/env`).then((r) => r.data),
    enabled: enabled && instanceId > 0,
    refetchInterval: 15000,
  })
}

/** 删除实例。 */
export function useDeleteInstance() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/instances/${id}`),
    onSuccess: (_data, id) => {
      toast.success('实例已删除')
      qc.invalidateQueries({ queryKey: ['instances'] })
      void qc.invalidateQueries({ queryKey: ['instanceGroups'] })
      void qc.invalidateQueries({ queryKey: ['topology'] })
      // 从侧栏「最近打开/收藏」剔除，避免残留死链（BUG 修复）。
      removeServer(id)
    },
    onError: (err: Error & { response?: { data?: { message?: string } } }) => {
      toast.error(err.response?.data?.message || '删除失败')
    },
  })
}

/** 
 * 实例批量操作动作与结果计数：契约归包，受控视图与 API 层共用。
 * 本地绑定来自文件顶部的 import，此处仅对外再导出，避免两处各写一份。
 */
export type { InstanceBatchAction, InstanceBatchResult } from '@/lib/instances/instance-batch'

/** 批量操作筛选条件（与列表筛选维度一致）。 */
export interface InstanceBatchFilter {
  nodeId?: number
  status?: string
  role?: string
  /** 显式实例集合（可选）：按选中实例走 filter 语义，使滚动编排的灰度抽样（ratio）生效。 */
  instanceIds?: number[]
}

/** 批量操作请求，目标由 ids 或 filter 二选一指定。 */
export interface InstanceBatchRequest {
  action: InstanceBatchAction
  ids?: number[]
  filter?: InstanceBatchFilter
  /** action=command 时下发的命令。 */
  command?: string
}

// 批量操作结果计数 `InstanceBatchResult` 的定义已随受控视图归包（见上方 re-export）。

/** 批量执行 command/start/stop/restart/kill。 */
export function useInstanceBatch() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (payload: InstanceBatchRequest) => {
      const { data } = await api.post<InstanceBatchResult>('/instances/batch', payload)
      return data
    },
    onSuccess: (_result, request) => {
      const targets = new Set(request.ids ?? [])
      if (targets.size && request.action !== 'command') {
        void qc.invalidateQueries({
          predicate: ({ queryKey: [key, id] }) => ['instanceMetrics', 'server-state', 'instance-quota'].includes(String(key)) && targets.has(Number(id)),
        })
      }
      return qc.invalidateQueries({ queryKey: ['instances'] })
    },
  })
}
