/** 
 * 审计契约。
 * 与后端 model 对齐的纯数据类型，供 `@jianmanager/ui` 内筛选逻辑与应用侧 api 共用。
 */

export interface AuditLogInfo {
  id: number
  uuid: string
  userId: number
  action: string
  targetType: string
  targetId: string
  detail: string
  ip: string
  /** 操作是否失败（：失败操作也留痕；历史行零值=未失败）。 */
  failed: boolean
  /** 失败时的错误内容（响应 error body 截断）。 */
  error: string
  createdAt: string
  user?: { id: number; username: string }
  /**
   * 业务通道维度（仅业务下发相关审计行有值，其余为 undefined）。
   *
   * 这些字段是**通道事实**：往哪个域发了什么动作、从哪条入口进来。
   * 不含 payload/output——平台不存业务内容。
   */
  domain?: string
  /** 业务动作名（如 `player.kick`）。 */
  verb?: string
  /** 下发入口：`human`（浏览器 JWT）/ `agent`（Agent Token）。 */
  channel?: string
}

/** 
 * 审计日志筛选参数：任意组合，留空表示该维度不过滤。
 * 全部透传为 `GET /audit` 的 query；后端按 RFC3339 解析 from/to。
 */
export interface AuditQueryParams {
  userId?: number
  action?: string
  targetType?: string
  /** 目标对象 id（按对象回溯，如「这个节点被改过什么」）。 */
  targetId?: string
  /** 起始时间（RFC3339，含时区，如 2026-06-22T10:30:00Z）。 */
  from?: string
  /** 结束时间（RFC3339，含时区）。 */
  to?: string
  /**
   * 业务通道维度筛选。
   *
   * 后端把这三项做成独立可索引列（而不是塞在 detail JSON 里），
   * 所以按业务域回溯走索引而非全表扫描。留空表示该维度不过滤。
   */
  domain?: string
  verb?: string
  /** `human` / `agent`。 */
  channel?: string
}

export interface AuditLogPage {
  items: AuditLogInfo[]
  total: number
  page: number
  pageSize: number
}
