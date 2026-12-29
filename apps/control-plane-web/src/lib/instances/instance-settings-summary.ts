/**
 * 设置页所需的实例摘要纯逻辑。
 *
 * 这里不依赖 React、查询状态或翻译上下文，只把 API 返回的真实数据归并成
 * 设置页可以直接展示的稳定值，便于其它实例视图复用和单独测试。
 */
import type { ConfigSurfaceItem } from '@/lib/config-explorer/config-surface'
import type { InstanceInfo } from './instance-types'

/** 运行时长和状态原因所需的最小实例数据。 */
export type InstanceSettingsRuntimeInput = Pick<InstanceInfo, 'status' | 'statusReason' | 'startedAt'>

/** 配置项统计所需的最小配置项数据。 */
export type InstanceSettingsConfigInput = Pick<ConfigSurfaceItem, 'itemKey' | 'source' | 'previewError'>

/** 探针摘要所需的最小实时数据；metricsActive 来自指标查询。 */
export interface InstanceSettingsProbeInput {
  probeConnected?: boolean | null
  connectionUnknown?: boolean
  metricsActive?: boolean | null
  versionId?: number | null
  versionError?: string | null
}

/** 探针连接状态：桥接在线、仅指标在线、未安装、断开或查询失败。 */
export type InstanceSettingsProbeKind =
  | 'connected'
  | 'metrics-only'
  | 'not-installed'
  | 'disconnected'
  | 'error'
  | 'unknown'

/** 配置项汇总计数。 */
export interface InstanceSettingsConfigSummary {
  /** 过滤 startup.* 后的配置项总数。 */
  total: number
  /** 过滤 startup.* 后，来源为 file 的配置项数。 */
  fileReferences: number
  /** 过滤 startup.* 后，带文件预览错误的配置项数。 */
  previewErrors: number
}

/**
 * 格式化实例启动以来的运行时长。
 *
 * 无效或缺省的启动时间返回短横线；未来时间按 0 秒处理，避免展示负时长。
 * 输出只保留两级单位，例如「2天 3小时」或「8分钟 12秒」。
 */
export function formatInstanceUptime(startedAt?: string | null, now = Date.now()): string {
  if (!startedAt) return '—'
  const started = Date.parse(startedAt)
  if (!Number.isFinite(started) || !Number.isFinite(now)) return '—'

  let seconds = Math.max(0, Math.floor((now - started) / 1000))
  if (seconds < 60) return `${seconds}秒`

  const days = Math.floor(seconds / 86_400)
  seconds %= 86_400
  const hours = Math.floor(seconds / 3_600)
  seconds %= 3_600
  const minutes = Math.floor(seconds / 60)
  seconds %= 60

  if (days > 0) return `${days}天${hours > 0 ? ` ${hours}小时` : ''}`
  if (hours > 0) return `${hours}小时${minutes > 0 ? ` ${minutes}分` : ''}`
  return `${minutes}分${seconds > 0 ? ` ${seconds}秒` : ''}`
}

/**
 * 取得可展示的状态原因；空白原因不向界面泄漏，失败原因保留原文。
 *
 * 没有后端原因时使用状态对应的简短兜底，避免设置页出现空白摘要。
 */
export function instanceStatusReason(
  input: Pick<InstanceInfo, 'status' | 'statusReason'>,
): string {
  const reason = input.statusReason?.trim()
  if (reason) return reason

  switch (input.status) {
    case 'RUNNING': return '运行中'
    case 'STARTING': return '正在启动'
    case 'STOPPING': return '正在停止'
    case 'STOPPED': return '已停止'
    case 'CRASHED':
    case 'DAMAGED': return '实例异常'
    default: return input.status || '未知状态'
  }
}

/**
 * 汇总受管配置项。
 *
 * startup.* 是启动参数专用项，不计入设置页的关键配置统计；file 来源和
 * previewError 都按剩余项逐项计数，缺省列表按空列表处理。
 */
export function summarizeConfigSurface(
  items?: readonly InstanceSettingsConfigInput[] | null,
): InstanceSettingsConfigSummary {
  const summary: InstanceSettingsConfigSummary = { total: 0, fileReferences: 0, previewErrors: 0 }
  for (const item of items ?? []) {
    if (item.itemKey.startsWith('startup.')) continue
    summary.total++
    if (item.source === 'file') summary.fileReferences++
    if (item.previewError?.trim()) summary.previewErrors++
  }
  return summary
}

/**
 * 将探针的桥接/指标/版本数据归并为设置页可用的状态类别。
 * 目标制品解析与运行中的探针相互独立，优先展示已确认的在线状态。
 */
export function classifyProbeStatus(
  input?: InstanceSettingsProbeInput | null,
): InstanceSettingsProbeKind {
  if (!input || input.connectionUnknown) return 'unknown'
  if (input.probeConnected) return 'connected'
  if (input.metricsActive) return 'metrics-only'
  if (input.versionError?.trim()) return 'error'
  if (input.versionId === 0) return 'not-installed'
  return 'disconnected'
}
