import { isAxiosError } from 'axios'
import api, { ensureFreshToken } from '@/api/client'

/**
 * JBIS 业务批量命令：先按目标和动作预览，再按服务端的风险评估执行。
 * 确认令牌绑定签发者、目标集合、动作和风险；任一确认依据失效都需要重新预览。
 * 客户端不解释插件的业务字段，也不提交风险等级。
 */

/** 目标选择：各条件为 AND 语义，从粗到细收敛（分组展开 → 与 instanceIds 取交集 → filters）。 */
export interface BusinessBatchTarget {
  groupIds?: number[]
  includeDescendants?: boolean
  instanceIds?: number[]
  filters?: {
    nodeId?: number
    status?: string
    role?: string
  }
}

/** 服务端返回的批量影响面等级，不是单个动作的策略等级。 */
export type BusinessBatchRiskLevel = 'low' | 'medium' | 'high' | 'critical'

/** 预览请求只提交目标和待评估的动作，不提交风险。 */
export interface BusinessBatchPreviewRequest {
  target: BusinessBatchTarget
  domain: string
  action: string
}

/** 风险评估明细。 */
export interface BusinessRiskAssessment {
  level: BusinessBatchRiskLevel
  /** 人类可读的风险说明，如「跨 2 个大区」。 */
  reasons: string[]
  /** high / critical 为 true，执行时必须回传 confirmToken。 */
  requiresConfirmation?: boolean
  /** critical 为 true，执行时必须填写 reason。 */
  requiresReason?: boolean
  online?: number
  offline?: number
}

/** 预览响应。 */
export interface BusinessBatchPreviewResponse {
  resolved: {
    instanceCount: number
    online: number
    offline: number
    /** 超过 500 个时只返回前 100 个，完整集合需分页再查。 */
    instanceIds?: number[]
    truncated?: boolean
  }
  /** 命中的分组及路径，便于判断影响范围。 */
  groups?: Array<{ id: number; name: string; path?: string; instanceCount?: number }>
  risk: BusinessRiskAssessment
  /** 不透明令牌，绑定签发者、解析出的目标集合、动作和风险。仅 high / critical 时签发。 */
  confirmToken?: string
  /** 默认 5 分钟有效。 */
  expiresAt?: string
}

/** 单实例执行结果。 */
export interface BusinessInstanceResult {
  instanceId: number
  status: string
  output?: unknown
  error?: string
  durationMs: number
}

/** 执行响应。部分失败不整体失败——HTTP 200 时逐实例结果在这里表达。 */
export interface BusinessBatchExecuteResponse {
  requestId: string
  total: number
  succeeded: number
  failed: number
  /** 离线实例数（未下发，独立于 failed 统计）。 */
  offline: number
  /** 下发后超时未回执的实例数。 */
  timeout?: number
  /** 前置校验失败或调用已取消（未下发）的实例数。 */
  skipped?: number
  results: BusinessInstanceResult[]
  /** 本次响应是否为同 requestId 的幂等重放。 */
  idempotentReplay?: boolean
}

/** 执行请求体。 */
export interface BusinessBatchExecuteRequest {
  domain: string
  action: string
  /** 对象，或表单输入的 JSON 对象文本。空白文本视为未提供载荷。 */
  payload?: Record<string, unknown> | string | null
  /** UUID。同 requestId 重复提交返回首次结果，窗口 24 小时。 */
  requestId: string
  /** 高风险必填；分组在预览后变动会导致失效。 */
  confirmToken?: string
  /** destructive 级动作必填，透传给插件审计流水。 */
  reason?: string
  target: BusinessBatchTarget
}

/** 解析批量目标并由服务端评估动作风险。无副作用，可重复调用。 */
export async function previewBusinessBatch({
  target,
  domain,
  action,
}: BusinessBatchPreviewRequest): Promise<BusinessBatchPreviewResponse> {
  const { data } = await api.post<BusinessBatchPreviewResponse>('/business/batch/preview', {
    target,
    domain,
    action,
  })
  return data
}

class BusinessBatchInvalidPayloadError extends Error {}

/** 只校验表单载荷的 JSON 容器，不解释字段，也不重新编码正文中的数字。 */
function encodeBusinessBatchRequest(input: BusinessBatchExecuteRequest): string {
  const { payload, ...envelope } = input
  if (typeof payload !== 'string') return JSON.stringify(input)
  const text = payload.trim()
  if (!text) return JSON.stringify(envelope)

  try {
    JSON.parse(text)
    if (text.startsWith('{') || text === 'null') {
      return `${JSON.stringify(envelope).slice(0, -1)},"payload":${text}}`
    }
  } catch {
    // 只显示固定错误，避免错误提示带出载荷原文。
  }
  throw new BusinessBatchInvalidPayloadError('批量载荷须为 JSON 对象或留空')
}

/**
 * 批量下发业务命令（同步模式）。
 *
 * 等待全部完成后返回完整结果。目标较多时用 {@link executeBusinessBatchStream}
 * 拿实时进度——同步模式在 100 台上要转圈到全部结束才有任何反馈。
 */
export async function executeBusinessBatch(
  input: BusinessBatchExecuteRequest,
): Promise<BusinessBatchExecuteResponse> {
  const { data } = await api.post<BusinessBatchExecuteResponse>(
    '/business/batch',
    encodeBusinessBatchRequest(input),
    { headers: { 'Content-Type': 'application/json' } },
  )
  return data
}

/** 流式进度帧（契约 `event: progress`）。 */
export interface BusinessBatchProgress {
  done: number
  total: number
  succeeded: number
  failed: number
  offline: number
}

/**
 * 批量下发的流式回调。
 *
 * `onDone` 拿到的就是同步模式那份完整结果——两种模式的终态结构一致，
 * 这样面板可以用同一套渲染逻辑处理两种来源。
 */
export interface BusinessBatchStreamHandlers {
  onProgress: (p: BusinessBatchProgress) => void
  onDone: (r: BusinessBatchExecuteResponse) => void
}

interface BusinessBatchErrorBody {
  code?: string
  error?: string
  message?: string
}

/** 统一读取预览、同步执行和流式执行的错误，优先保留服务端提示。 */
export function getBusinessBatchError(error: unknown): { code?: string; message: string; status?: number } {
  if (error instanceof BusinessBatchStreamError) return error
  const message = error instanceof Error ? error.message : String(error)
  if (error instanceof BusinessBatchInvalidPayloadError) return { code: 'CLIENT_INVALID_PAYLOAD', message }
  if (isAxiosError<BusinessBatchErrorBody>(error)) {
    const body = error.response?.data
    return { code: body?.code ?? body?.error, message: body?.message ?? message, status: error.response?.status }
  }
  return { message }
}

/** 流式接口的错误类型，保留服务端的机器错误码。 */
export class BusinessBatchStreamError extends Error {
  readonly code: string
  readonly status?: number

  constructor(code: string, message: string, status?: number) {
    super(message)
    this.name = 'BusinessBatchStreamError'
    this.code = code
    this.status = status
  }
}

/**
 * 批量下发业务命令（流式）。
 *
 * ## 为什么不用 EventSource
 *
 * EventSource 无法携带 `Authorization` 头，只能把 JWT 塞进 URL——
 * 那会把凭据留在浏览器历史与服务端访问日志里。这里用 `fetch` + `ReadableStream`
 * 手动解析 SSE，与 `api/logLive.ts` 的做法一致。
 *
 * ## 断开语义（契约明确规定）
 *
 * 客户端断开 **≠ 取消执行**：已下发的实例会继续完成，只是结果不再推送。
 * 所以 `signal.abort()` 只停止接收，界面上必须如实说明，不能让人以为点「取消」就停了。
 *
 * @param signal 中止信号。仅停止接收进度，不撤销已下发的命令。
 */
export async function executeBusinessBatchStream(
  input: BusinessBatchExecuteRequest,
  handlers: BusinessBatchStreamHandlers,
  signal?: AbortSignal,
): Promise<void> {
  const body = encodeBusinessBatchRequest(input)
  const token = await ensureFreshToken()
  const response = await fetch('/api/v1/business/batch', {
    method: 'POST',
    credentials: 'same-origin',
    signal,
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
    },
    body,
  })

  if (!response.ok) {
    let code = response.status === 409 ? 'CONFLICT' : 'FAILED'
    let message = `批量下发失败 (${response.status})`
    try {
      const body = (await response.json()) as BusinessBatchErrorBody | null
      code = body?.code ?? body?.error ?? code
      message = body?.message ?? message
    } catch {
      /* 非 JSON 响应保留 HTTP 状态 */
    }
    throw new BusinessBatchStreamError(code, message, response.status)
  }

  if (!response.body || !response.headers.get('Content-Type')?.startsWith('text/event-stream')) {
    await response.body?.cancel()
    throw new BusinessBatchStreamError('UNSUPPORTED', '服务器未返回事件流')
  }

  await consumeBatchSSE(response.body, handlers, signal)
}

/** 逐帧消费批量下发的 SSE 流。 */
async function consumeBatchSSE(
  body: ReadableStream<Uint8Array>,
  handlers: BusinessBatchStreamHandlers,
  signal?: AbortSignal,
): Promise<void> {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''

  try {
    for (;;) {
      if (signal?.aborted) return
      const { done, value } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })

      // SSE 以空行分帧。保留最后一段（可能是不完整的帧）继续拼接。
      let sep = buffer.indexOf('\n\n')
      while (sep >= 0) {
        const raw = buffer.slice(0, sep)
        buffer = buffer.slice(sep + 2)
        dispatchBatchFrame(raw, handlers)
        sep = buffer.indexOf('\n\n')
      }
    }
    // 流关闭时把残留的最后一帧也处理掉（服务端可能不以空行收尾）。
    if (buffer.trim() !== '') dispatchBatchFrame(buffer, handlers)
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}

/** 解析并派发单帧。 */
function dispatchBatchFrame(raw: string, handlers: BusinessBatchStreamHandlers): void {
  let event = 'message'
  const dataLines: string[] = []
  for (const line of raw.split('\n')) {
    if (line.startsWith('event:')) event = line.slice(6).trim()
    else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim())
  }
  if (dataLines.length === 0) return
  const data = dataLines.join('\n')

  try {
    if (event === 'progress') {
      handlers.onProgress(JSON.parse(data) as BusinessBatchProgress)
    } else if (event === 'done') {
      handlers.onDone(JSON.parse(data) as BusinessBatchExecuteResponse)
    }
  } catch {
    // 单帧解析失败不中断整条流：丢一帧进度不影响终态结果，
    // 而中途抛错会让面板永远停在「执行中」。
  }
}
