import type { BotLoadLoadCounts, BotLoadProfile, BotLoadRunState } from '@/lib/bot-load/bot-load-types'
import { useEffect, useRef, useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
// Bot 域契约已回迁应用侧（受控视图与业务页面共用）；此处原样再导出，调用点无需改动。
// 本地绑定供本文件的 hook 签名使用。
import type { BotConfig, BotInfo, BotListParams, BotListResponse, BotSummary, BotBatchRequest, BotBatchResult, CreateBotRequest } from '@/lib/bots/bot'
export type { BotConfig, BotInfo, BotListParams, BotListResponse, BotSummary, BotSummaryGroup, BotBatchAction, BotBatchFilter, BotBatchRequest, BotBatchResult, CreateBotRequest } from '@/lib/bots/bot'

import api, { ensureFreshToken } from '@/api/client'
import { useAuthStore } from '@/stores/auth'
import type { BotRealtimeEvent, BotRealtimeState } from '@/lib/bots/bot-realtime-types'

// 实现已回迁应用侧（迁包已撤销），此处保留 re-export 维持既有导入路径。
export type { BotRealtimeEvent, BotRealtimeState }

export interface BotStressSessionCounts {
  total: number
  byStatus: Record<string, number>
}

export interface BotStressOrchestrationSummary {
  enabled: boolean
  loop: boolean
  staggerMs: number
  phaseCount: number
  durationSec: number
  behaviors: string[]
}

export interface BotStressSession {
  name?: string
  instanceName?: string
  schemaVersion?: number
  runState?: BotLoadRunState
  loadCounts?: Partial<BotLoadLoadCounts>
  commandSchedule?: { commands: Array<{ command: string }> }
  loadProfile?: BotLoadProfile
  targetBots?: number
  id: number
  uuid: string
  instanceId: number
  count: number
  behavior: string
  namePrefix: string
  config?: BotConfig
  orchestrationYaml?: string
  orchestrationSummary?: BotStressOrchestrationSummary
  status: string
  startedAt?: string | null
  stoppedAt?: string | null
  createdAt: string
  updatedAt: string
  counts: BotStressSessionCounts
}

export interface BotStressSessionListResponse {
  items: BotStressSession[]
  total: number
  page: number
  pageSize: number
}

export interface CreateBotStressSessionRequest {
  instanceId: number
  count: number
  behavior?: string
  namePrefix: string
  config?: BotConfig
  orchestrationYaml?: string
}


/** Bot 列表筛选条件（分页 + 多维过滤）。 */

/** 分页列表响应。 */

/** 摘要分组计数。 */

/** Bot 计数聚合，不含逐条 Bot。 */

/** 批量操作筛选条件（与列表筛选维度一致）。 */

/** 批量操作请求，目标由 ids 或 filter 二选一指定。 */

/** 批量操作结果计数。 */

/** Bot 状态是异步演进的（connecting→connected/error 在秒级发生、且由读取触发回填），
 * 列表与聚合必须短轮询：此前仅挂载取一次，真机表现为「bot 已进服、面板永远显示连接中」。 */
const BOT_REFETCH_MS = 5000

/** 获取 Bot 分页列表，支持多维筛选。 */
export function useBots(params?: BotListParams) {
  return useQuery({
    queryKey: ['bots', params],
    queryFn: async () => {
      const { data } = await api.get<BotListResponse>('/bots', { params })
      return data
    },
    refetchInterval: BOT_REFETCH_MS,
  })
}

/** 
 * 获取 Bot 计数聚合，可按 instance/node/status/behavior 分组。
 *
 * `options.enabled` 供调用方门控：分组总览同时挂着 5 路 summary，每路都是 5s 轮询
 * （稳定 ≈1 req/s），而其中只有当前分组维度那一路是当场要用的。未启用的维度不必轮询。
 */
export function useBotSummary(
  params?: BotListParams & { groupBy?: string },
  options?: { enabled?: boolean },
) {
  return useQuery({
    queryKey: ['bots', 'summary', params],
    queryFn: async () => {
      const { data } = await api.get<BotSummary>('/bots/summary', { params })
      return data
    },
    enabled: options?.enabled ?? true,
    refetchInterval: BOT_REFETCH_MS,
  })
}

/** 获取单个 Bot 详情。 */
export function useBot(id: number) {
  return useQuery({
    queryKey: ['bots', id],
    refetchInterval: BOT_REFETCH_MS,
    queryFn: async () => {
      const { data } = await api.get<BotInfo>(`/bots/${id}`)
      return data
    },
    enabled: !!id,
  })
}

/** 创建 Bot。返回创建结果（含 status/lastError：委托 Worker 失败时 status=error 且带原因）。 */
export function useCreateBot() {
  const qc = useQueryClient()
  return useMutation({
    // 后端 Bot.config 以 JSON 字符串存储（CreateBotRequest.Config string），
    // 表单的 config 是对象，必须序列化后再提交，否则 Gin 绑定失败返回 400。
    mutationFn: (payload: CreateBotRequest) =>
      api.post<BotInfo>('/bots', { ...payload, config: JSON.stringify(payload.config) }).then((r) => r.data),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['bots'] }),
  })
}

/** 删除 Bot。 */
export function useDeleteBot() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/bots/${id}`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['bots'] }),
  })
}

/** 切换 Bot 行为模式。 */
export function useSetBotBehavior() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, behavior, target }: { id: number; behavior: string; target?: string }) =>
      api.post(`/bots/${id}/behavior`, { behavior, target }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['bots'] }),
  })
}

/** 批量执行 set-behavior/start/stop/delete。 */
export function useBotBatch() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (payload: BotBatchRequest) => {
      if (payload.ids && !payload.ids.length) throw new Error('Empty bot selection')
      if (payload.filter) payload = { ...payload, filter: { ...payload.filter, kind: 'persistent' } }
      const { data } = await api.post<BotBatchResult>('/bots/batch', payload)
      return data
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['bots'] }),
  })
}

/** 查询 Bot 压测会话列表。 */
export function useBotStressSessions(params?: { page?: number; pageSize?: number; q?: string; instanceId?: number; runState?: string }, options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: ['bots', 'stress-sessions', params],
    enabled: options?.enabled ?? true,
    refetchInterval: 10000,
    queryFn: async () => {
      const { data } = await api.get<BotStressSessionListResponse>('/bots/stress-sessions', { params })
      return data
    },
  })
}

/** 查询单个 Bot 压测会话详情。 */
export function useBotStressSession(id: number | null) {
  return useQuery({
    queryKey: ['bots', 'stress-sessions', id],
    queryFn: async () => {
      const { data } = await api.get<BotStressSession>(`/bots/stress-sessions/${id}`)
      return data
    },
    enabled: id !== null,
  })
}

/** 创建 Bot 压测会话。 */
export function useCreateBotStressSession() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (payload: CreateBotStressSessionRequest) => {
      const { data } = await api.post<BotStressSession>('/bots/stress-sessions', payload)
      return data
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['bots', 'stress-sessions'] }),
  })
}

/** 启动 Bot 压测会话。 */
export function useStartBotStressSession() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { data } = await api.post<BotStressSession>(`/bots/stress-sessions/${id}/start`)
      return data
    },
    onSuccess: (_data, id) => {
      qc.invalidateQueries({ queryKey: ['bots'] })
      qc.invalidateQueries({ queryKey: ['bots', 'stress-sessions'] })
      qc.invalidateQueries({ queryKey: ['bots', 'stress-sessions', id] })
    },
  })
}

/** 停止 Bot 压测会话。 */
export function useStopBotStressSession() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { data } = await api.post<BotStressSession>(`/bots/stress-sessions/${id}/stop`)
      return data
    },
    onSuccess: (_data, id) => {
      qc.invalidateQueries({ queryKey: ['bots'] })
      qc.invalidateQueries({ queryKey: ['bots', 'stress-sessions'] })
      qc.invalidateQueries({ queryKey: ['bots', 'stress-sessions', id] })
    },
  })
}

/** 向单个 Bot 发送聊天/控制命令。 */
export function useSendBotCommand() {
  return useMutation({
    mutationFn: ({ id, command }: { id: number; command: string }) =>
      api.post(`/bots/${id}/command`, { command }),
  })
}

/** 订阅单个 Bot 的实时事件流。 */
export function useBotEvents(botId: number | null): BotRealtimeState {
  const [state, setState] = useState<BotRealtimeState>({ connected: false, events: [] })
  const mounted = useRef(true)

  useEffect(() => {
    mounted.current = true
    if (!botId || !useAuthStore.getState().accessToken) {
      queueMicrotask(() => setState({ connected: false, events: [] }))
      return
    }

    queueMicrotask(() => setState({ connected: false, events: [] }))
    const controller = new AbortController()
    const base = api.defaults.baseURL || ''
    const url = `${base}/bots/${botId}/events`

    const applyEvent = (evt: BotRealtimeEvent) => {
      if (controller.signal.aborted) return
      setState((cur) => {
        const next: BotRealtimeState = {
          ...cur,
          connected: true,
          events: evt.type === 'state' ? cur.events : [evt, ...cur.events].slice(0, 100),
        }
        if (evt.type === 'state') {
          const data = evt.data
          next.status = typeof data.status === 'string' ? data.status : next.status
          next.behavior = typeof data.behavior === 'string' ? data.behavior : next.behavior
          next.health = typeof data.health === 'number' ? data.health : undefined
          next.food = typeof data.food === 'number' ? data.food : undefined
          next.position = undefined
          if (data.position && typeof data.position === 'object') {
            next.position = data.position as BotRealtimeState['position']
          }
        }
        return next
      })
    }

    async function connect() {
      try {
        const token = await ensureFreshToken()
        if (!token || controller.signal.aborted) return
        const resp = await fetch(url, {
          headers: { Authorization: `Bearer ${token}` },
          signal: controller.signal,
        })
        if (!resp.ok || !resp.body) {
          scheduleReconnect()
          return
        }

        const reader = resp.body.getReader()
        const decoder = new TextDecoder()
        let buffer = ''
        let currentEvent = ''

        while (true) {
          const { done, value } = await reader.read()
          if (done) {
            scheduleReconnect()
            break
          }
          buffer += decoder.decode(value, { stream: true })
          const lines = buffer.split('\n')
          buffer = lines.pop() || ''

          for (const line of lines) {
            if (line.startsWith('event: ')) {
              currentEvent = line.slice(7).trim()
              continue
            }
            if (line.startsWith('data: ') && currentEvent === 'bot') {
              try {
                applyEvent(JSON.parse(line.slice(6)) as BotRealtimeEvent)
              } catch {
                // 忽略坏帧，保持事件流不断。
              }
            }
          }
        }
      } catch {
        scheduleReconnect()
      }
    }

    function scheduleReconnect() {
      if (controller.signal.aborted || !mounted.current) return
      setState(cur => ({ connected: false, events: cur.events }))
      window.setTimeout(connect, 5000)
    }

    connect()
    return () => {
      mounted.current = false
      controller.abort()
    }
  }, [botId])

  return state
}
