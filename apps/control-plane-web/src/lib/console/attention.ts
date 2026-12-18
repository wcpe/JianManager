/**
 * 「需要处理」条目的共享组装逻辑。
 *
 * 这份组装原先内联在 `ConsoleHeader.tsx`（页眉铃铛），本次首页「异常优先」重排需要同一份数据——
 * 为避免「同一信息两处两套算法」漂移，提取为纯函数供页眉与首页共同调用。
 *
 * 纯逻辑（不取数、不依赖 React）：三路输入（崩溃实例 / 失败任务 / 告警事件）+ 节点名映射 + i18n `t`，
 * 输出排好序的 `AttentionEntry[]`。排序口径 rank（崩溃 0 < 失败任务 1 < 严重告警 1.5 < 警告 2）
 * 与历史上首页/页眉一致，两处呈现不致产生不同的紧急度判断。
 *
 * 告警数据源说明：本函数吃 `AlertEventInfo`（独立告警事件查询 `/alerts/events`），而非页眉惯用的
 * 「统一通知 feed 过滤」——后者受 feed pageSize 窗口限制会漏告警，前者是独立的、带 instanceName/
 * targetId 的完整事件，能做出「实例维度告警直达实例详情」的更优跳转。
 */
import type { TFunction } from 'i18next'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { Task } from '@/lib/tasks/task-status'
import type { AlertEventInfo } from '@/lib/alerts/alert-contracts'

/**
 * 「需处理」三路数据源标识。与 {@link AttentionEntry.kind} 同名：
 * 取数层按来源记录失败，展示层据此在「部分失败」时点名是哪些来源，
 * 而不是把「没取到」当成「没有异常」。
 */
export type AttentionSourceKind = 'instance' | 'task' | 'alert'

/**
 * 「需要处理」条目。
 *
 * 与「已发生的通知」分开：那些是阅读的，这些是**此刻就要动手**的事（跳转去修）。
 * `at` 为可选相对时间来源（任务 updatedAt / 告警 firedAt）；崩溃实例的崩溃时刻不在
 * `InstanceInfo` 契约上（只有 createdAt），但可经「同实例的未解决 instance_crash 告警」的
 * firedAt 近似——那条告警正是在「转入 CRASHED」那一刻触发的（见后端 alert_triggers.go
 * handleStateChange）。匹配不到（用户没配崩溃规则 / 告警已解决）时恒无 at：
 * 宁可不显示，也不编造一个不存在的时间。
 */
export interface AttentionEntry {
  key: string
  /** 紧急度：0 崩溃实例 / 1 失败任务 / 1.5 严重告警 / 2 警告。 */
  rank: number
  /** 类别，用于图标与分组。 */
  kind: 'instance' | 'task' | 'alert'
  title: string
  /** 补充说明（实例的节点名、任务的失败原因、告警的 message 等）。 */
  detail?: string
  /** 状态徽标文案。 */
  statusLabel?: string
  /** 状态级别：决定徽标配色。 */
  statusLevel?: 'danger' | 'warning' | 'info' | 'neutral' | 'success'
  /** 点击跳转目标。 */
  href?: string
  /**
   * 相对时间来源（RFC3339）：任务取 updatedAt、告警取 firedAt；
   * 崩溃实例取匹配的 instance_crash 告警 firedAt（无匹配则缺省）。
   */
  at?: string
}

/** `buildAttentionEntries` 的输入。各数组均按调用方已过滤好的形态传入。 */
export interface AttentionSource {
  /** 崩溃实例（`useSearchInstances({status:'CRASHED'})` 的 items）。 */
  crashedItems: readonly InstanceInfo[]
  /** 失败任务（`useTasks()` 的 items 已滤 `state==='failed'`）。 */
  failedTasks: readonly Task[]
  /** 未解决告警事件（`useAlertEvents({resolved:false})` 的 items，只取 critical/warning）。 */
  alertEvents: readonly AlertEventInfo[]
  /**
   * 崩溃时刻匹配专用的未解决 `instance_crash` 事件全集（可选）。
   *
   * 【为什么不能复用 `alertEvents` 做匹配】`alertEvents` 是**展示窗口**（首页/页眉只取前 8 条，
   * 按 firedAt 倒序、混合所有 triggerType），而 `instance_crash` 事件散布在完整事件流里——
   * 告警一多，某台崩溃实例对应的崩溃事件几乎必然落在窗口外，「持续 X」就恒不显示。
   * 调用方应额外发一条 `useAlertEvents({resolved:false, triggerType:'instance_crash', pageSize:较大})`
   * 专项查询传入此处；不传时回落到 `alertEvents`（页眉现状，匹配率低的旧行为，但不报错）。
   */
  crashEvents?: readonly AlertEventInfo[]
  /** 节点 id → 节点名（崩溃实例 detail 用）。 */
  nodeNames: ReadonlyMap<number, string>
  t: TFunction
}

/** 告警级别是否属于「需要处理」档位（critical/error 为严重，warning/warn 为警告）。 */
function isAttentionAlertLevel(level: string): boolean {
  const l = level.toLowerCase()
  return l === 'critical' || l === 'error' || l === 'warning' || l === 'warn'
}

/** 告警级别是否严重（critical/error → rank 1.5 + danger；否则 rank 2 + warning）。 */
function isCriticalAlertLevel(level: string): boolean {
  const l = level.toLowerCase()
  return l === 'critical' || l === 'error'
}

/**
 * 组装「需要处理」条目并按紧急度排序。
 *
 * 三类来源各自都有明确的「要去修」指向，故每条都带跳转：
 * - 崩溃实例：最紧迫（已在损失可用性），跳实例详情；
 * - 失败任务：跳任务中心并定位该任务；
 * - 告警：实例维度（有 instanceName 且 targetId 有效）直达该实例详情，否则跳告警页。
 */
export function buildAttentionEntries({ crashedItems, failedTasks, alertEvents, crashEvents, nodeNames, t }: AttentionSource): AttentionEntry[] {
  /*
    【崩溃实例的「持续多久」从哪来】
    实例契约上没有状态变更时刻（`InstanceInfo` 只有 createdAt），但 `instance_crash` 告警事件
    是在「转入 CRASHED」那一刻触发的，且事件未 resolved 即崩溃仍未恢复——其 firedAt 就是
    崩溃起始时刻的可靠近似。匹配条件刻意从严（triggerType 精确等于 instance_crash 且
    targetId 等于实例行 id）：metric/log_keyword 类告警虽也挂在实例上，但触发时刻与崩溃
    时刻没有必然关系，拿来近似就是编造数据。匹配不到时 at 留空，前端不显示时间。
    多条匹配（多条崩溃规则）取最早一条的 firedAt：第一次崩溃时刻比最近一次更接近
    「已经崩了多久」。
  */
  const crashAtByInstanceId = new Map<number, string>()
  // 匹配源优先用专项 crashEvents（完整崩溃事件流），缺省才回落到展示窗口 alertEvents。
  for (const evt of crashEvents ?? alertEvents) {
    if (evt.triggerType !== 'instance_crash' || evt.targetId <= 0) continue
    const fired = evt.firedAt
    if (!fired) continue
    const prev = crashAtByInstanceId.get(evt.targetId)
    if (!prev || fired < prev) crashAtByInstanceId.set(evt.targetId, fired)
  }

  const entries: AttentionEntry[] = [
    ...crashedItems.map((i) => ({
      key: `inst:${i.id}`,
      rank: 0,
      kind: 'instance' as const,
      title: i.name,
      detail: [nodeNames.get(i.nodeId), i.statusReason ?? i.status].filter(Boolean).join(' · '),
      statusLabel: i.status,
      statusLevel: 'danger' as const,
      href: `/instances/${i.id}`,
      // 见上方说明：仅经同实例未解决的 instance_crash 告警近似，匹配不到不编造。
      at: crashAtByInstanceId.get(i.id),
    })),
    ...failedTasks.map((tk) => ({
      key: `task:${tk.taskId}`,
      rank: 1,
      kind: 'task' as const,
      title: tk.title,
      detail: tk.error ?? undefined,
      statusLabel: t('tasks.state.failed', '失败'),
      statusLevel: 'danger' as const,
      href: `/tasks?task=${encodeURIComponent(tk.taskId)}`,
      at: tk.updatedAt || undefined,
    })),
    ...alertEvents.filter((f) => isAttentionAlertLevel(f.level)).map((f) => {
      const critical = isCriticalAlertLevel(f.level)
      // 实例维度告警（后端按规则维度回填 instanceName，且 targetId 为实例行 id）直达实例详情；
      // 节点/全局维度没有可用的详情定位，跳告警页处理。
      const instanceHref = f.instanceName && f.targetId > 0 ? `/instances/${f.targetId}` : '/alerts'
      return {
        key: `alert:${f.id}`,
        rank: critical ? 1.5 : 2,
        kind: 'alert' as const,
        title: f.instanceName ? `${f.instanceName} · ${f.message}` : f.message,
        detail: f.rule?.name ? f.rule.name : undefined,
        statusLabel: critical ? t('alerts.level_critical', '严重') : t('alerts.level_warn', '警告'),
        statusLevel: (critical ? 'danger' : 'warning') as 'danger' | 'warning',
        href: instanceHref,
        at: f.lastFiredAt ?? f.firedAt,
      }
    }),
  ]
  /*
    同 rank 内的次序：崩溃实例（rank 0）按「已持续时长」降序排——崩溃时刻越早越靠前。
    设计注释里写明的原则就是「持续越久越该先修」；若同 rank 内放任数据源顺序，批量崩溃时
    进清单的 5 个名额等于随机抽签，匹配到崩溃时刻（能讲「持续 X」）的条目未必进得来。
    无 at（匹配不到崩溃事件）的排最后：它们既无法判断持续多久，也不该挤掉能判断的。
    任务/告警不动：告警本身按服务端 firedAt 倒序进来（最近触发在前，已合理），任务是点状事件没有持续语义。
    Array.sort 在 V8 是稳定排序，未被动到的分组保持原序。
  */
  return entries.sort((a, b) => {
    if (a.rank !== b.rank) return a.rank - b.rank
    if (a.rank !== 0) return 0
    if (a.at && b.at) return a.at < b.at ? -1 : 1 // RFC3339 字符串序即时间序；越早越靠前
    if (a.at) return -1
    if (b.at) return 1
    return 0
  })
}

/**
 * 相对时间格式化（如「3 分钟前」），基于 `Intl.RelativeTimeFormat`。
 *
 * 首页点名清单的增值点：页眉下拉无时间列，首页补上「什么时候出的事」让紧急度判断更准。
 * 无 at 的条目（如匹配不到崩溃告警的崩溃实例）不调用本函数；
 * 无效/未来时间回退为空串（不显示），而非输出「0 秒前」这类噪声。
 */
export function formatRelativeTime(iso: string | undefined, locale: string): string {
  if (!iso) return ''
  const then = new Date(iso).getTime()
  if (Number.isNaN(then)) return ''
  const diffSec = Math.round((then - Date.now()) / 1000)
  // 未来时间（时钟漂移）按「刚刚」处理，不出现负文案。
  const abs = Math.abs(diffSec)
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
  if (abs < 60) return rtf.format(Math.trunc(diffSec / 1) >= 0 ? 0 : Math.trunc(diffSec), 'second')
  if (abs < 3600) return rtf.format(Math.trunc(diffSec / 60), 'minute')
  if (abs < 86400) return rtf.format(Math.trunc(diffSec / 3600), 'hour')
  return rtf.format(Math.trunc(diffSec / 86400), 'day')
}

/**
 * 持续时长格式化（如「3 分钟」），只输出**量级**、不带方向词。
 *
 * 【为什么不复用 `formatRelativeTime`】`Intl.RelativeTimeFormat` 的输出自带方向
 * （「3 分钟前」/「in 3 minutes」），再拼「持续」就成了「持续 3 分钟前」这类病句。
 * 故用 `Intl.NumberFormat` 的 unit 风格另出一条只含量级的文案，
 * 由调用方决定包什么语义（「持续 X」用于进行中的异常）。
 * 与 `formatRelativeTime` 同口径：<60s 按秒、<1h 按分、<1d 按时、否则按天；无效输入回空串。
 */
export function formatDurationMagnitude(iso: string | undefined, locale: string): string {
  if (!iso) return ''
  const then = new Date(iso).getTime()
  if (Number.isNaN(then)) return ''
  // 未来时间（时钟漂移）按 0 处理：显示「持续 0 秒」总比显示负时长或编造时间好。
  const elapsed = Math.max(0, Math.round((Date.now() - then) / 1000))
  if (elapsed < 60) return formatUnit(locale, elapsed, 'second')
  if (elapsed < 3600) return formatUnit(locale, Math.floor(elapsed / 60), 'minute')
  if (elapsed < 86400) return formatUnit(locale, Math.floor(elapsed / 3600), 'hour')
  return formatUnit(locale, Math.floor(elapsed / 86400), 'day')
}

/** `Intl.NumberFormat` 的 unit 实例按单位创建；抽小函数避免四行重复。 */
function formatUnit(locale: string, value: number, unit: 'second' | 'minute' | 'hour' | 'day'): string {
  return new Intl.NumberFormat(locale, { style: 'unit', unit, unitDisplay: 'short' }).format(value)
}
