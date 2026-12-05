import type { AuditLogInfo, AuditQueryParams } from './audit-contracts'

/** 
 * 审计页筛选栏的可编辑状态。
 * 时间为 HTML `datetime-local` 输入的本地值（如 `2026-06-22T10:30`），无时区。
 */
export interface AuditFilterState {
  /** 用户文本输入，可填用户名匹配项对应的 userId（字符串以便兼容空值）。 */
  userId: string
  action: string
  targetType: string
  /** datetime-local 本地时间，空串表示不限。 */
  from: string
  to: string
  /**
   * 业务通道维度（留空表示不过滤）。
   *
   * 这三项对应后端的独立可索引列，专门回答「某个业务域被下发过什么」。
   * 非业务审计行没有这三个维度，选中任一项后自然只剩业务下发记录。
   */
  domain: string
  verb: string
  /** `human` / `agent` / 空串（不限）。 */
  channel: string
}

/** 默认筛选状态：全部不过滤。 */
export const DEFAULT_AUDIT_FILTER: AuditFilterState = {
  userId: '',
  action: '',
  targetType: '',
  from: '',
  to: '',
  domain: '',
  verb: '',
  channel: '',
}

/** 
 * 把 datetime-local 本地时间转为后端期望的 RFC3339（带时区偏移）。
 * 后端用 `time.Parse(time.RFC3339, ...)` 解析，必须含时区；裸的本地值（缺秒/缺时区）解析会失败。
 * 空串或非法时间返回 undefined（该维度不过滤）。
 */
export function toRFC3339(local: string): string | undefined {
  if (!local) return undefined
  const d = new Date(local)
  if (Number.isNaN(d.getTime())) return undefined
  return d.toISOString()
}

/** 
 * 把筛选状态规整为 `GET /audit` 的 query 参数。
 * 留空 / 非法的维度一律省略，时间转为 RFC3339。
 */
export function toAuditParams(filter: AuditFilterState): AuditQueryParams {
  const params: AuditQueryParams = {}

  const userId = filter.userId.trim()
  if (userId) {
    const n = Number(userId)
    if (Number.isInteger(n) && n > 0) params.userId = n
  }

  const action = filter.action.trim()
  if (action) params.action = action

  const targetType = filter.targetType.trim()
  if (targetType) params.targetType = targetType

  const from = toRFC3339(filter.from)
  if (from) params.from = from

  const to = toRFC3339(filter.to)
  if (to) params.to = to

  // 业务通道三维度：后端是独立可索引列，透传即走索引。
  const domain = filter.domain.trim()
  if (domain) params.domain = domain

  const verb = filter.verb.trim()
  if (verb) params.verb = verb

  const channel = filter.channel.trim()
  if (channel) params.channel = channel

  return params
}

/** 
 * 格式化审计行详情（行展开）。
 * detail 多为后端写入的 JSON 串，能解析则缩进美化，否则原样返回；空串返回空串。
 */
export function formatAuditDetail(detail: string | undefined): string {
  const raw = (detail ?? '').trim()
  if (!raw) return ''
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

/** 
 * 把审计行序列化为 NDJSON；保留给纯函数测试与旧调用兼容。
 * 每行一条对象，扁平化 username 便于检阅。
 */
export function auditRowsToNDJSON(rows: AuditLogInfo[]): string {
  return rows
    .map((r) =>
      JSON.stringify({
        id: r.id,
        uuid: r.uuid,
        createdAt: r.createdAt,
        userId: r.userId,
        username: r.user?.username ?? '',
        action: r.action,
        targetType: r.targetType,
        targetId: r.targetId,
        ip: r.ip,
        detail: r.detail,
      }),
    )
    .join('\n')
}
