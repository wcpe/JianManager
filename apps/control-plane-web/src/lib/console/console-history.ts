import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import api from '@/api/client'
import { LOGS_FEDERATION_PATH } from '@/api/logFederation'
import { type LogEntry } from '@/api/logs'
import { createLogLineParser, type LogLine, type LogStream } from './console-log-line'

/**
 * 控制台历史日志回溯（spec §4.3）。
 *
 * 数据源分层（spec §4.1）：内存环形缓冲覆盖最新输出，数据库活日志覆盖更早，归档 NDJSON
 * 本批不做。未溢出时接缝是会话开始；溢出后接缝推进到最早保留行的浏览器接收时刻，故被挤掉
 * 的会话内日志也会被数据库回溯补上。DB/WS 的极短写入时差由 mergeHistoryAndLive 去重。
 *
 * **接缝冻结**（spec §4.3 修订）：接缝只在实例切换时重置；同一实例内接缝随缓冲溢出
 * 前移不重置——DB 行不会消失，重置只会把已加载历史整体作废重拉。
 */

/** 单页行数。比页码分页默认的 50 大：回溯是「一屏一屏往上翻」，页太小会把滚动切碎成一串请求。 */
export const HISTORY_PAGE_SIZE = 200

/**
 * 历史上溯数据源适配（2026-10-29）。
 *
 * 背景：CP `logs` 表与其游标接口 `/logs` 已删除，实例日志的权威副本在 Worker 的 VL 里。
 * 本函数把联邦查询（`GET /logs/federation`）包装回历史回溯需要的「游标页」形状，
 * 使 `fetchPage` / `findStartupTime` 两处调用点只需换数据源、不必改翻页逻辑。
 *
 * 语义对应：
 *   - 原 `to`（冻结接缝）→ 联邦 `to`，仍是「只取接缝之前」，保证已加载历史连续无洞；
 *   - 原 `cursor`（上一页 nextCursor）→ 联邦 `nextCursor`，同样是“更早一页”的边界；
 *   - 联邦返回按时间倒序（最新在前），与原游标接口一致，调用侧的反转逻辑不变。
 *
 * 行字段映射：联邦事件是扁平结构（`_msg`/`level`/`stream`），这里转回 `LogEntry`，
 * 使下游解析器（`historyRowsToLines`）不必区分数据源。
 */
async function fetchHistoryCursorPage(params: {
  instanceId: number
  to?: string
  keyword?: string
  cursor?: string
  limit: number
}, signal?: AbortSignal): Promise<{
  items: LogEntry[]
  nextCursor: string | null
  /** 服务端明确未到最早，却因覆盖/范围边界未下发游标：需要调用方用时间窗口或重试继续。 */
  retryRequired: boolean
  exhausted: boolean
}> {
  const query: Record<string, unknown> = {
    instanceId: params.instanceId,
    limit: params.limit,
  }
  if (params.to) query.to = params.to
  if (params.keyword) query.keyword = params.keyword
  if (params.cursor) query.cursor = params.cursor

  const { data } = await api.get<{
    items?: unknown[]
    next_cursor?: string | null
    nextCursor?: string | null
    exhausted?: boolean
    notes?: string[]
    coverage?: { complete?: boolean; partial_reasons?: string[]; pending?: boolean }
  }>(LOGS_FEDERATION_PATH, {
    params: query,
    signal,
    // 联邦查询是重活（多目标逐目标覆盖解析，实测 6–13s），给与 LogsPage 同口径的 60s 预算。
    timeout: 60_000,
  })

  const items = Array.isArray(data?.items) ? data.items : []
  // 后端信封体是 **snake_case**（`next_cursor`，见 router/log_federation.go）。
  //
  // 2026-10-29 修：这里曾只读 `nextCursor`，于是**永远读到 undefined ⇒ 游标永为 null**，
  // 控制台「向上滚动加载更早日志」只能翻到第一页就停，且不报错——静默断头。
  // 两种写法都接受，但以真实 wire 的 snake_case 为准。
  const rawCursor = data?.next_cursor ?? data?.nextCursor
  const nextCursor = typeof rawCursor === 'string' && rawCursor.length > 0 ? rawCursor : null
  const partialReasons = [
    ...(Array.isArray(data?.coverage?.partial_reasons) ? data.coverage.partial_reasons : []),
    ...(Array.isArray(data?.notes) ? data.notes : []),
  ] as unknown[]
  const retryRequired =
    nextCursor === null &&
    data?.exhausted !== true &&
    (data?.coverage?.complete === false || partialReasons.some((reason) => reason === 'PAGE_RETRY_REQUIRED' || reason === 'RANGE_UNAVAILABLE'))
  const exhausted = data?.exhausted === true || (nextCursor === null && !retryRequired)
  return {
    items: items.map((raw, index) => {
      const o = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
      return {
        id: typeof o.id === 'number' ? o.id : -(index + 1),
        eventId: typeof o.event_id === 'string' ? o.event_id : undefined,
        source: 'instance',
        level: typeof o.level === 'string' ? o.level.toLowerCase() : 'info',
        instanceId: params.instanceId,
        instanceUuid: typeof o.instance_uuid === 'string' ? o.instance_uuid : '',
        nodeId: typeof o.node_id === 'number' ? o.node_id : 0,
        stream: typeof o.stream === 'string' ? o.stream : undefined,
        message: typeof o.message === 'string' ? o.message : typeof o._msg === 'string' ? o._msg : '',
        time: typeof o.event_time_utc === 'string'
          ? o.event_time_utc
          : typeof o.time === 'string'
            ? o.time
            : '',
      } satisfies LogEntry
    }),
    // 空字符串不是有效游标：部分联邦响应会把它当作“暂无下一页”，但后续查询若携带
    // 空 cursor 会被网关拒绝/视为重复页。统一归一为 null，避免把空游标原样传回。
    nextCursor,
    retryRequired,
    exhausted,
  }
}

/** 把请求异常整理为可展示的诊断文本（优先取服务端 message，保留 HTTP 状态）。 */
function historyErrorMessage(err: unknown): string {
  if (err && typeof err === 'object') {
    const candidate = err as {
      message?: unknown
      response?: { status?: unknown; data?: { message?: unknown; error?: unknown } }
    }
    const status = typeof candidate.response?.status === 'number' ? candidate.response.status : undefined
    const serverMsg =
      typeof candidate.response?.data?.message === 'string'
        ? candidate.response.data.message
        : typeof candidate.response?.data?.error === 'string'
          ? candidate.response.data.error
          : undefined
    if (serverMsg && status) return `HTTP ${status}: ${serverMsg}`
    if (serverMsg) return serverMsg
    if (status && typeof candidate.message === 'string') return `HTTP ${status}: ${candidate.message}`
    if (status) return `HTTP ${status}`
    if (typeof candidate.message === 'string') return candidate.message
  }
  return String(err)
}

/**
 * 一次「跳到时间点」最多连续回溯多少页。
 *
 * 跳转实现为「一直往更早翻直到覆盖目标时刻」，以保证已加载历史始终是**连续无洞**的一段
 * （挖洞式跳转会让用户以为中间那段日志不存在）。代价是目标很久远时请求数线性增长，
 * 故设上限，到顶就明确告知而不是无声地一直打后端。
 */
export const HISTORY_JUMP_MAX_PAGES = 30

/**
 * 启动完成标记（spec §4.3「跳到本次启动」）。
 *
 * 只认 MC/Paper 服务端启动完成那一行的稳定特征 `Done (12.345s)!`；
 * 宁可找不到也不误判——把随便一行认成「本次启动」比找不到更糟。
 */
const STARTUP_DONE = /\bDone\s*\([^)]*\)!/

/**
 * 去库里定位启动行时用的 LIKE 关键字。
 *
 * DB 侧只有 `message LIKE %kw%`（无正则），故用标记的稳定前缀粗筛，
 * 拿到时间后仍由 {@link findStartupSeq} 的正则做精判——粗筛只用来决定「往前翻到哪」。
 */
export const STARTUP_KEYWORD = 'Done ('

/**
 * 历史行的 seq 一律为**负数**：`-1` 是最新的历史行，越早越负。
 *
 * 环形缓冲的 seq 从 0 起单调递增，负号使两段天然不冲突且排序即时间序
 * （选区与定位一律用 seq，见 spec §1.1）。增量 prepend 时旧行 seq 不变：
 * 新页插在更负的一侧，`-1` 永远是「紧邻内存缓冲边界的那一行」。
 */
export function historySeqAt(index: number, total: number): number {
  return index - total
}

/**
 * DB 行 → 渲染行。
 *
 * 走与实时输出**同一个解析器**（spec §1.2）：同一条日志无论来自 WS 还是数据库，拆出的
 * 时间/级别/来源与堆栈归属都必须一致，否则用户滚过接缝会看到同格式的行长得不一样。
 * 级别：优先解析行内（MC 前缀 / 结构化 level=）；都没有时用 DB 的 stream 列兜底
 * （stdout→INFO、stderr→ERROR），与 log_ingest 的推断同源。
 *
 * 必须整段重解析而非只解析新页：堆栈帧的 `stackOf` 依赖前一行，新加载的更早页里可能正是
 * 某个异常头，只解析新页会让接缝处的堆栈挂错头。
 */
export function historyRowsToLines(rows: readonly LogEntry[]): LogLine[] {
  const parser = createLogLineParser()
  return rows.map((row, index) =>
    parser.parse(row.message, {
      seq: historySeqAt(index, rows.length),
      stream: (row.stream === 'stderr' ? 'stderr' : 'stdout') as LogStream,
    }),
  )
}

/**
 * 合并数据库历史与内存缓冲。
 *
 * 缓冲溢出后，回溯接缝取浏览器收到的最早保留行，而 DB 的写入时间可能早几个毫秒；
 * 因此最后几条 DB 行可能与内存首段重复。只消掉**至少两条连续原文**的重叠：单条高频
 * 文案（如 Can't keep up）可能恰好重复，宁可留一个重复也不能把真实日志误删。
 */
export function mergeHistoryAndLive(history: readonly LogLine[], live: readonly LogLine[]): readonly LogLine[] {
  const comparableLive = live.filter((line) => line.kind !== 'command' && line.kind !== 'system')
  const maxOverlap = Math.min(history.length, comparableLive.length)
  for (let size = maxOverlap; size >= 2; size--) {
    const historyTail = history.slice(-size)
    const liveHead = comparableLive.slice(0, size)
    // 两侧切片长度同为 size，索引必在范围内；`?.` 只为满足 noUncheckedIndexedAccess。
    if (historyTail.every((line, index) => line.raw === liveHead[index]?.raw)) {
      return [...history.slice(0, -size), ...live]
    }
  }
  return history.length > 0 ? [...history, ...live] : live
}

/** 在给定行集中找最近一次启动完成行的 seq；找不到返回 null。 */
export function findStartupSeq(lines: readonly LogLine[]): number | null {
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i]
    if (line && STARTUP_DONE.test(line.raw)) return line.seq
  }
  return null
}

/** 「跳到时间点」的结果：到达 / 已回溯到最早仍未覆盖 / 撞单次页数上限 / 请求失败。 */
export type HistoryJumpOutcome = 'reached' | 'exhausted' | 'capped' | 'failed'

export interface UseConsoleHistoryOptions {
  instanceId: number
  /**
   * 内存缓冲历史接缝 ISO；会话尚未建立时可为 undefined，首次请求前兜底为「现在」。
   *
   * **冻结语义**：本 hook 只在实例切换时跟随该 prop 更新内部接缝，同一实例内
   * 接缝随缓冲溢出前移**不会**作废已加载历史——DB 行不会消失，本就无需重置；
   * 若每次前移都换数据 key，用户翻着历史时日志一涌、已加载的页会整体蒸发。
   */
  anchorTime?: string
}

export interface ConsoleHistoryState {
  /** 已加载的历史行（时间正序，seq 为负）。 */
  lines: readonly LogLine[]
  /** 已回溯的行数。 */
  rowCount: number
  /** 已加载历史中最早一行的时间（ISO），供横幅标明「回溯到哪儿了」。 */
  oldestTime?: string
  loading: boolean
  /** 已到数据库最早一条（后端 nextCursor 为 null 且覆盖完整）。 */
  exhausted: boolean
  /** 服务端未到最早但暂不下发游标（PAGE_RETRY_REQUIRED / 范围边界）：可重试继续回溯。 */
  retryRequired?: boolean
  error: string | null
  /** 取更早一页；正在加载 / 已到最早时空转。 */
  loadEarlier: () => void
  /** 一直回溯到覆盖目标时刻（或到最早 / 撞页数上限 / 失败）。 */
  loadUntil: (targetIso: string) => Promise<HistoryJumpOutcome>
  /**
   * 去库里问「最近一次启动完成行在什么时候」（spec §4.3：缓冲内找不到则按时间条件查库）。
   * 返回 null 表示库里也没有。
   */
  findStartupTime: () => Promise<string | null>
  /**
   * 已加载历史里**第一条不早于**目标时刻的行的 seq；目标晚于全部历史则返回 null
   * （落点在内存缓冲里，由调用方决定怎么定位）。
   *
   * 放在控制器里而不是让调用方自己算：绝对时间只在 DB 行上有（渲染行模型里只有 `HH:MM:SS`
   * 甚至没有），且必须读**刚加载完那一刻**的行——调用方闭包里的 lines 要等 React 提交才更新。
   */
  seqAtTime: (targetIso: string) => number | null
}

/** 一次取页的结果，供 loadUntil 判断是否继续。 */
interface FetchPageResult {
  added: number
  exhausted: boolean
  ok: boolean
  retryRequired?: boolean
}

/**
 * 已加载历史 + 它所属的实例与回溯接缝。
 *
 * `key` 与状态绑在一起，使「实例或接缝变了 → 已加载的行作废」可以**派生**出来，
 * 不必在渲染期改 ref、也不必用 effect 事后重置（两者都会开出一段旧游标仍生效的窗口）。
 */
interface HistoryData {
  key: string
  rows: readonly LogEntry[]
  exhausted: boolean
  retryRequired: boolean
  error: string | null
}

const EMPTY_DATA = { rows: [] as readonly LogEntry[], exhausted: false, retryRequired: false, error: null as string | null }

function dataKey(instanceId: number, anchorTime: string | undefined): string {
  return `${instanceId}|${anchorTime ?? ''}`
}

/**
 * 历史回溯控制器。
 *
 * 串行保证：`cursor` 是「翻到哪了」的唯一状态，所有取页都经内部 fetchPage 走同一把在途锁。
 * 并发触发（滚动抖动连发、跳转循环与滚动触发撞上）只产生一个真请求，不会出现两个请求
 * 拿同一个 cursor 而把同一页 prepend 两次。
 */
export function useConsoleHistory({ instanceId, anchorTime }: UseConsoleHistoryOptions): ConsoleHistoryState {
  // **接缝冻结**：内部接缝（frozen.anchorTime）只在实例切换时跟随 prop 更新，
  // 同一实例内接缝随缓冲溢出前移不变化——若直接用 prop 做 key，每丢一行前移一次
  // 就把已加载历史整体作废重拉（用户翻着历史时日志一涌、加载的页全部蒸发）。
  //
  // 重置用 React 官方的「渲染期调整 state」模式（条件式 setState during render）：
  // 不用 effect，避免「新实例已提交、effect 未跑」的窗口里拿着旧接缝发请求；
  // 同实例内 anchorTime 前移不进入条件，被有意忽略（冻结语义）。
  const [frozen, setFrozen] = useState(() => ({ instanceId, anchorTime }))
  const [frozenFor, setFrozenFor] = useState(instanceId)
  if (frozenFor !== instanceId) {
    setFrozenFor(instanceId)
    setFrozen({ instanceId, anchorTime })
  }

  // 已加载历史与其所属实例、接缝**打包成一份状态**。
  //
  // 把 key 放进状态里，是为了让「实例或接缝变了 → 已加载的行作废」成为**派生结论**而不是一次写操作：
  // 上面的渲染期 setState 只调整冻结接缝本身，**不直接清空历史数据**——若在渲染期比对并重置
  // 数据，就得在渲染里改 ref / setState 清空 rows；若用 effect 重置，则在提交前的
  // 那段窗口里 loadEarlier 会拿着旧游标发请求，新接缝的页被 prepend 到旧实例的行前面，
  // 屏上出现一段混合结果。派生方式下，清空发生在下一次取页时（见 fetchPage 的 base）。
  const [state, setState] = useState<HistoryData>(() => ({
    key: dataKey(frozen.instanceId, frozen.anchorTime),
    ...EMPTY_DATA,
  }))
  const [loading, setLoading] = useState(false)

  const key = dataKey(frozen.instanceId, frozen.anchorTime)
  // 实例或接缝不匹配即视为「什么都还没加载」：真正的清空发生在下一次取页时（见 fetchPage 的 base）。
  const data = state.key === key ? state : { key, ...EMPTY_DATA }

  // 游标 / 在途标志 / 状态镜像放 ref：它们决定「下一次请求打哪」，必须在同一 tick 内立即可见。
  // 等 React 提交才生效的话，连发两次滚动事件会用同一个游标各取一页（重复行），
  // 而 loadUntil 的多页循环也会因读到旧 rows 而永远判定「还没覆盖目标」。
  // 这些 ref 只在回调里读写，绝不在渲染期碰。
  const cursorRef = useRef<string | undefined>(undefined)
  /** 首次无游标查询实际使用的 `to` 上界（挂载时锚点未就绪的稳定基线）。 */
  const initialToRef = useRef<string | undefined>(undefined)
  /** 当前 cursor 所属联邦视图创建时的 `to`；带 cursor 翻页必须原样复用，否则后端视图校验 409。 */
  const cursorToRef = useRef<string | undefined>(undefined)
  /** 无游标时的第二个时间上界：部分联邦响应只给空游标，退回按时间窗继续取更早日志。 */
  const timeToRef = useRef<string | undefined>(undefined)
  const inFlightRef = useRef(false)
  const dataRef = useRef<HistoryData>(state)

  const fetchPage = useCallback(async (): Promise<FetchPageResult> => {
    // 实例或接缝变了：游标与已加载行一并作废，从最新一页重新开始。
    const base = dataRef.current.key === key ? dataRef.current : { key, ...EMPTY_DATA }
    if (base !== dataRef.current) {
      cursorRef.current = undefined
      cursorToRef.current = undefined
      initialToRef.current = undefined
      timeToRef.current = undefined
    }
    if (inFlightRef.current || base.exhausted) {
      return { added: 0, exhausted: base.exhausted, ok: true, retryRequired: base.retryRequired }
    }
    inFlightRef.current = true
    setLoading(true)
    const commit = (next: HistoryData) => {
      dataRef.current = next
      setState(next)
    }
    commit({ ...base, error: null })
    try {
      const nowIso = new Date().toISOString()
      // 无 cursor 的查询可以按时间窗回退；一旦拿回 cursor，后续翻页必须复用**产生该 cursor
      // 那次请求**的 to，后端才会命中同一 Query View。挂载时锚点未就绪则用首次 to 作基线。
      const baseTo = timeToRef.current ?? frozen.anchorTime ?? initialToRef.current ?? nowIso
      if (!initialToRef.current) initialToRef.current = baseTo
      const to = cursorRef.current
        ? (cursorToRef.current ?? frozen.anchorTime ?? baseTo)
        : baseTo
      const page = await fetchHistoryCursorPage({
        instanceId: frozen.instanceId,
        // to 是数据层接缝：只取内存缓冲最早保留行之前的日志（spec §4.1）。
        // 冻结接缝：多次取页共用同一上界，同实例内缓冲溢出前移不改变它。
        // 服务端没给游标但明确未截止时，改用更早的时间上界继续取（兼容空游标响应）。
        to,
        cursor: cursorRef.current,
        limit: HISTORY_PAGE_SIZE,
      })
      const nextCursor = page.nextCursor ?? undefined
      cursorRef.current = nextCursor
      cursorToRef.current = nextCursor ? to : undefined
      // 后端按 time DESC 返回（最新在前）；本地统一按时间正序存放，与输出区渲染顺序一致。
      const older = [...page.items].reverse()
      // 时间和文案都可能相同。只按稳定事件标识去重，旧响应没有标识时保留原始行。
      const known = new Set(base.rows.map((row) => row.eventId))
      const fresh = older.filter(({ eventId }) => {
        if (!eventId) return true
        if (known.has(eventId)) return false
        known.add(eventId)
        return true
      })
      const rows = fresh.length > 0 ? [...fresh, ...base.rows] : base.rows
      let retryRequired = page.retryRequired
      let timeTo = timeToRef.current
      if (page.retryRequired && fresh.length > 0) {
        // 游标缺失但拿到了更早行：把时间上界推进到当前最早一行之前，下一次继续拼接。
        const oldest = rows[0]
        const parsed = oldest ? Date.parse(oldest.time) : NaN
        timeTo = Number.isFinite(parsed) ? new Date(parsed - 1).toISOString() : undefined
        retryRequired = timeTo === undefined
      } else if (page.retryRequired && fresh.length === 0) {
        // 空游标且这一次没有新行：不把状态误报成「已最早」，保留重试入口避免静默卡死；
        // 已有行时把时间上界推进到更早一格，避免重试反复查询同一窗口。
        const oldest = base.rows[0]
        const parsed = oldest ? Date.parse(oldest.time) : NaN
        if (Number.isFinite(parsed)) timeTo = new Date(parsed - 1).toISOString()
        retryRequired = true
      } else if (page.exhausted) {
        timeTo = undefined
      }
      timeToRef.current = timeTo
      commit({
        key,
        rows,
        exhausted: page.exhausted,
        retryRequired,
        error: null,
      })
      return { added: fresh.length, exhausted: page.exhausted, ok: true, retryRequired }
    } catch (err) {
      commit({ ...dataRef.current, error: historyErrorMessage(err) })
      return { added: 0, exhausted: false, ok: false, retryRequired: dataRef.current.retryRequired }
    } finally {
      inFlightRef.current = false
      setLoading(false)
    }
  }, [frozen, key])

  const loadEarlier = useCallback(() => {
    void fetchPage()
  }, [fetchPage])

  // 首次挂载（以及实例切换后的新 key）自动加载最新一页，避免用户必须先滚动
  // 才能看到停机前输出。fetchPage 自带在途锁，StrictMode 的重复 effect 也只会发一个请求。
  useEffect(() => {
    void fetchPage()
  }, [fetchPage])

  const loadUntil = useCallback(
    async (targetIso: string): Promise<HistoryJumpOutcome> => {
      const target = Date.parse(targetIso)
      // 用毫秒数而非 ISO 字符串比较：DB 返回的时间可能带非 Z 时区偏移，字符串序不等于时间序。
      const covered = () => {
        const oldest = dataRef.current.key === key ? dataRef.current.rows[0] : undefined
        return oldest !== undefined && Date.parse(oldest.time) <= target
      }
      const visited = new Set<string>()
      for (let page = 0; page < HISTORY_JUMP_MAX_PAGES; page++) {
        if (covered()) return 'reached'
        if (cursorRef.current) visited.add(cursorRef.current)
        const result = await fetchPage()
        if (!result.ok) return 'failed'
        if (covered()) return 'reached'
        if (result.exhausted) return 'exhausted'
        // 即使整页都重叠，游标仍可能推进。停滞或循环时保留重试机会。
        const next = cursorRef.current
        if (next ? visited.has(next) : result.added === 0) return 'failed'
      }
      return covered() ? 'reached' : 'capped'
    },
    [fetchPage, key],
  )

  const findStartupTime = useCallback(async (): Promise<string | null> => {
    try {
      // limit=1 + 关键字：只要「最近一条」的时间，不拉整段——定位用不到内容。
      // 不带 to 上界：启动行可能位于会话起点之后（缓冲丢过行的那一段），先拿到时间再说。
      const page = await fetchHistoryCursorPage({
        instanceId: frozen.instanceId,
        keyword: STARTUP_KEYWORD,
        limit: 1,
      })
      return page.items[0]?.time ?? null
    } catch (err) {
      const message = historyErrorMessage(err)
      const next = { ...dataRef.current, error: message }
      dataRef.current = next
      setState(next)
      return null
    }
  }, [frozen.instanceId])

  const seqAtTime = useCallback(
    (targetIso: string): number | null => {
      const target = Date.parse(targetIso)
      const rows = dataRef.current.key === key ? dataRef.current.rows : []
      const index = rows.findIndex((row) => Date.parse(row.time) >= target)
      return index < 0 ? null : historySeqAt(index, rows.length)
    },
    [key],
  )

  const lines = useMemo(() => historyRowsToLines(data.rows), [data.rows])

  return {
    lines,
    rowCount: data.rows.length,
    oldestTime: data.rows[0]?.time,
    loading,
    exhausted: data.exhausted,
    retryRequired: data.retryRequired,
    error: data.error,
    loadEarlier,
    loadUntil,
    findStartupTime,
    seqAtTime,
  }
}
