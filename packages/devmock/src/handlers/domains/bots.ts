import { HttpResponse } from 'msw'
import { domainRoute } from '@jianmanager/devmock/inject'
import { requireAuth } from '@jianmanager/devmock/auth-middleware'
import { db } from '@jianmanager/devmock/db'

/** 
 * Bot 与终端域 mock handler。照 spec §7 范式：用 domainRoute 注册本域全部 endpoint，
 * 读写 db('bots') 集合，受保护端点首行 requireAuth。
 *
 * 注意：终端 token（GET /instances/:id/terminal-token）与终端 WS 由地基 realtime/terminal-ws.ts
 * 提供，本文件不重定义；terminal.ts 仅取该 token，归地基。本域只负责 /bots* REST。
 */

/** 
 * 假后端 Bot 行。字段严格匹配 api/bots.ts 的 BotInfo：
 * config 以 JSON 字符串存储（后端契约，前端解析；见全局记忆「JSON 字符串字段前端解析」）。
 */
export interface BotRow {
  loadBatchId?: number
  target?: string
  id: number
  uuid: string
  instanceId: number
  /** 
   * 实例展示名（真后端 `/bots` 已回填）。前端优先用它，不必为了显示名字而拉全量实例列表。
   * 可选：实例被删时后端留空，前端回退显示 #id。
   */
  instanceName?: string
  stressSessionId?: number
  /** 所属节点 ID，供 GET /bots/summary?groupBy=node 聚合（BotInfo 不含此字段，仅 mock 内部用于分组）。 */
  nodeId: number
  name: string
  status: string
  config: string
  behavior: string
  workerId: string
  createdAt: string
  updatedAt: string
}

interface BotStressSessionRow {
  id: number
  uuid: string
  instanceId: number
  count: number
  behavior: string
  namePrefix: string
  name?: string
  config?: Record<string, unknown>
  orchestrationYaml?: string
  orchestrationSummary?: OrchestrationSummary
  status: string
  startedAt?: string | null
  stoppedAt?: string | null
  endedAt?: string | null
  createdAt: string
  updatedAt: string
  /** 372：1=legacy，2=命令压测 V2 */
  schemaVersion?: number
  runState?: string
  verdict?: string
  currentStage?: number
  targetBots?: number
  maxStableBots?: number
  templateId?: number
  loadProfile?: Record<string, unknown>
  thresholds?: Record<string, unknown>
  loadCounts?: Record<string, number>
  commandCounts?: Record<string, Record<string, number>>
  barrier?: Record<string, number>
  failureSummary?: Record<string, number>
  verdictReasons?: Array<Record<string, unknown>>
  allocations?: Array<Record<string, unknown>>
  commandSchedule?: Record<string, unknown>
  instanceName?: string
}

interface OrchestrationSummary {
  enabled: boolean
  loop: boolean
  staggerMs: number
  phaseCount: number
  durationSec: number
  behaviors: string[]
}

/** 压测模板行。 */
interface BotLoadTemplateRow {
  id: number
  uuid: string
  name: string
  description: string
  commandSchedule: {
    commands: Array<{ id: string; atMs: number; command: string; repeat?: { intervalMs: number; count: number } }>
    durationMs: number
    jitterMs?: number
  }
  loadProfile: Record<string, unknown>
  thresholds: Record<string, unknown>
  tags: string[]
  createdBy: number
  createdAt: string
  updatedAt: string
  /** 软删标记。 */
  deleted?: boolean
}

/** 运行预检计划（mock 内存）。 */
interface PreflightPlan {
  allocations: Array<Record<string, unknown>>
  planToken: string
  expiresAt: string
  runId: number
  targetBots: number
  executorNodeIds: number[]
}

const NOW = '2026-06-28T00:00:00Z'
const DEFAULT_SCHEDULE = {
  commands: [
    { id: 'cmd-hello', atMs: 0, command: 'hello {{botName}}' },
    { id: 'cmd-status', atMs: 5000, command: 'status {{botOrdinal}}', repeat: { intervalMs: 10000, count: 3 } },
    { id: 'cmd-ping', atMs: 15000, command: 'ping' },
  ],
  durationMs: 60000,
  jitterMs: 0,
}
const DEFAULT_PROFILE = { type: 'stable', targetBots: 50, rampUpSeconds: 30, durationSeconds: 300 }
const DEFAULT_THRESHOLDS = {
  minOnlineRate: 0.95,
  minCommandSentRate: 0.9,
  minScheduleCompletionRate: 0.9,
  minWorkerHealthRate: 0.99,
  minBarrierArrivalRate: 0.95,
  maxScheduleLagP95Ms: 5000,
  maxProcessCrashes: 0,
}

/** mock 预检计划：runId → plan。 */
const preflightPlans = new Map<number, PreflightPlan>()
const encoder = new TextEncoder()
const botEventControllers = new Map<number, Set<ReadableStreamDefaultController<Uint8Array>>>()

/** 实例 ID → 可读名映射，仅供 summary 分组 label 渲染（不跨域读 db('instances')，保持本域自洽）。 */
const INSTANCE_LABELS: Record<number, string> = { 1: '生存服', 2: '空岛服' }
/** 节点 ID → 可读名映射，同上，仅供 groupBy=node 的 label。 */
const NODE_LABELS: Record<number, string> = { 1: '主节点', 2: '边缘节点' }

function bot(row: Omit<BotRow, 'uuid' | 'config' | 'workerId' | 'createdAt' | 'updatedAt'> & { config: Record<string, unknown>; workerId?: string }): BotRow {
  return {
    uuid: `bot-${row.id}`,
    workerId: row.workerId ?? `node-${row.nodeId}`,
    createdAt: NOW,
    updatedAt: NOW,
    ...row,
    config: JSON.stringify(row.config),
  }
}

// 集合在所属域 handler 模块顶层带 seedFn 唯一声明（import 即播种，resetDb 重播）。
const bots = db<BotRow>('bots', () => [
  bot({ id: 1, instanceId: 1, nodeId: 1, name: 'GuardBot', status: 'connected', behavior: 'guard', config: { server: '127.0.0.1', port: 25565, auth: 'offline' } }),
  bot({ id: 2, instanceId: 1, nodeId: 1, name: 'FollowBot', status: 'connecting', behavior: 'follow', config: { server: '127.0.0.1', port: 25565, auth: 'offline' } }),
  bot({ id: 3, instanceId: 2, nodeId: 2, name: 'PatrolBot', status: 'error', behavior: 'patrol', config: { server: '127.0.0.1', port: 25566, auth: 'offline' } }),
])

const DISCLAIMER =
  '命令发送成功仅表示 Bot Worker 调用 bot.chat 时未同步抛错，不证明服务器接受、权限校验通过或产生预期业务效果。'

/** 演示用 V2 运行中会话（mock 可演示详情 + SSE）。 */
function seedV2RunningSession(): BotStressSessionRow {
  const targetBots = 100
  return {
    id: 100,
    uuid: 'stress-demo-v2-100',
    instanceId: 1,
    instanceName: '生存服',
    count: targetBots,
    behavior: 'command',
    namePrefix: 'load',
    name: '演示压测·stable·100',
    config: { server: '127.0.0.1', port: 25565, auth: 'offline' },
    status: 'running',
    schemaVersion: 2,
    runState: 'running',
    verdict: 'pending',
    currentStage: 0,
    targetBots,
    maxStableBots: 0,
    templateId: 1,
    startedAt: NOW,
    stoppedAt: null,
    endedAt: null,
    createdAt: NOW,
    updatedAt: NOW,
    loadProfile: { type: 'stable', targetBots, rampUpSeconds: 30, durationSeconds: 300 },
    thresholds: {
      minOnlineRate: 0.99,
      minCommandSentRate: 0.99,
      minScheduleCompletionRate: 0.99,
      minWorkerHealthRate: 0.99,
      minBarrierArrivalRate: 0.99,
      maxScheduleLagP95Ms: 1000,
      maxProcessCrashes: 0,
    },
    loadCounts: {
      planned: targetBots,
      accepted: 98,
      connecting: 5,
      connected: 90,
      disconnected: 2,
      failed: 3,
      stopped: 0,
    },
    commandCounts: {
      cmd_welcome: { planned: 100, sent: 88, failed: 2, timedOut: 0, cancelled: 0 },
      cmd_ping: { planned: 200, sent: 120, failed: 5, timedOut: 1, cancelled: 0 },
    },
    barrier: { waiting: 0, arrived: 0, released: 0, timedOut: 0 },
    failureSummary: { target: 1, executor: 0, network: 1, scenario: 3, internal: 0 },
    verdictReasons: [
      { key: 'online_rate', state: 'pending', expected: 0.99, actual: 0.9, unit: 'ratio', message: '采样中' },
      { key: 'command_sent_rate', state: 'pending', expected: 0.99, actual: 0.88, unit: 'ratio', message: '采样中' },
      { key: 'schedule_completion_rate', state: 'pending', expected: 0.99, unit: 'ratio', message: '采样中' },
      { key: 'worker_health_rate', state: 'pass', expected: 0.99, actual: 1, unit: 'ratio', message: '健康' },
      { key: 'barrier_arrival_rate', state: 'not_applicable', message: '未配置屏障' },
      { key: 'schedule_lag_p95_ms', state: 'pending', expected: 1000, actual: 120, unit: 'ms', message: '采样中' },
      { key: 'process_crashes', state: 'pass', expected: 0, actual: 0, unit: 'count', message: '无崩溃' },
      { key: 'sample_coverage_rate', state: 'pending', unit: 'ratio', message: '采样中' },
      { key: 'consecutive_sample_gap_seconds', state: 'pass', expected: 30, actual: 0, unit: 'seconds', message: '正常' },
    ],
    allocations: [
      {
        batchId: 'batch-1',
        ordinal: 0,
        executorNodeId: 1,
        executorNodeUuid: 'node-uuid-1',
        executorNodeName: '主节点',
        plannedCount: 60,
        connectStartAt: NOW,
        connectIntervalMs: 50,
        idempotencyKey: 'idem-1',
      },
      {
        batchId: 'batch-2',
        ordinal: 1,
        executorNodeId: 2,
        executorNodeUuid: 'node-uuid-2',
        executorNodeName: '边缘节点',
        plannedCount: 40,
        connectStartAt: NOW,
        connectIntervalMs: 50,
        idempotencyKey: 'idem-2',
      },
    ],
    commandSchedule: {
      durationMs: 300000,
      jitterMs: 0,
      commands: [
        { id: 'cmd_welcome', atMs: 0, command: '/say hello {{botName}}' },
        { id: 'cmd_ping', atMs: 1000, command: '/ping', repeat: { intervalMs: 5000, count: 2 } },
      ],
    },
  }
}

const stressSessions = db<BotStressSessionRow>('botStressSessions', () => [seedV2RunningSession()])

const loadTemplates = db<BotLoadTemplateRow>('botLoadTemplates', () => [
  {
    id: 1,
    uuid: 'tpl-cmd-orch-v1',
    name: 'command-orchestration-v1',
    description: '通用命令编排预设：有序命令、间隔与重复',
    commandSchedule: DEFAULT_SCHEDULE,
    loadProfile: DEFAULT_PROFILE,
    thresholds: DEFAULT_THRESHOLDS,
    tags: ['preset', 'command'],
    createdBy: 1,
    createdAt: NOW,
    updatedAt: NOW,
  },
  {
    id: 2,
    uuid: 'tpl-spike-demo',
    name: 'Spike 100 示例',
    description: '尖峰连接演示模板',
    commandSchedule: DEFAULT_SCHEDULE,
    loadProfile: {
      type: 'spike',
      targetBots: 100,
      connectWindowSeconds: 30,
      holdSeconds: 120,
      barrier: { key: 'wave-1', releaseWindowMs: 5000 },
    },
    thresholds: DEFAULT_THRESHOLDS,
    tags: ['spike', 'demo'],
    createdBy: 1,
    createdAt: NOW,
    updatedAt: NOW,
  },
])

/** 12 个发压节点：ready / legacy / offline / 容量不足 混合。 */
function seedLoadNodes(instanceId: number) {
  const items = []
  for (let i = 1; i <= 12; i++) {
    const legacy = i === 10
    const offline = i === 11
    const lowCap = i === 12
    const maxBots = lowCap ? 5 : legacy ? 20 : 80
    const activeBots = offline ? 0 : i % 3
    const reservedBots = offline ? 0 : 2
    const availableBots = offline || legacy ? 0 : Math.max(0, maxBots - activeBots - reservedBots)
    items.push({
      nodeId: i,
      nodeUuid: `ln-${i}`,
      nodeName: `发压节点-${i}`,
      online: !offline,
      tunnelConnected: !offline && i !== 9,
      botWorkerReady: !offline && !legacy,
      legacy,
      maxBots,
      activeBots,
      reservedBots,
      availableBots,
      capacityGeneration: 1 + (instanceId % 3),
      botWorkerVersion: legacy ? '0.9.0' : '1.2.0',
      lastHeartbeatAt: offline ? undefined : NOW,
      unavailableReason: offline ? 'offline' : legacy ? 'legacy_worker' : lowCap ? undefined : undefined,
    })
  }
  return items
}

export function seed(): void {
  bots.seed()
  stressSessions.seed()
  loadTemplates.seed()
  preflightPlans.clear()
}

/** 序列化为前端 BotLoadRun（V2 完整 / V1 兼容）。 */
export function serializeStressSession(row: BotStressSessionRow, counts: { total: number; byStatus: Record<string, number> }) {
  if (row.schemaVersion === 2) {
    const loadCounts = row.loadCounts ?? {
      planned: row.targetBots ?? row.count,
      accepted: counts.total,
      connecting: counts.byStatus.connecting ?? 0,
      connected: counts.byStatus.connected ?? 0,
      disconnected: 0,
      failed: counts.byStatus.error ?? counts.byStatus.failed ?? 0,
      stopped: counts.byStatus.stopped ?? 0,
    }
    return {
      ...row,
      schemaVersion: 2 as const,
      name: row.name ?? row.namePrefix,
      loadCounts,
      counts: {
        total: counts.total || loadCounts.accepted,
        byStatus: {
          ...counts.byStatus,
          connected: loadCounts.connected,
          connecting: loadCounts.connecting,
          failed: loadCounts.failed,
          stopped: loadCounts.stopped,
          disconnected: loadCounts.disconnected,
        },
      },
      batches: (row.allocations ?? []).map((a, i) => ({
        id: i + 1,
        uuid: String(a.batchId ?? `b-${i}`),
        executorNodeId: a.executorNodeId,
        ordinal: a.ordinal ?? i,
        plannedCount: a.plannedCount ?? 0,
        acceptedCount: Math.floor(Number(a.plannedCount ?? 0) * 0.98),
        connectedCount: Math.floor(Number(a.plannedCount ?? 0) * 0.9),
        failedCount: 1,
        state: row.runState === 'running' ? 'running' : row.status,
        startedAt: row.startedAt ?? undefined,
      })),
      disclaimer: DISCLAIMER,
    }
  }
  return { ...row, schemaVersion: 1 as const, counts }
}

export { stressSessions, DISCLAIMER }

/** 列表 / summary 共用的多维筛选（与 BotListParams 维度一致）。 */
function filtered(url: URL): BotRow[] {
  const q = url.searchParams.get('q')?.toLowerCase()
  const instanceId = url.searchParams.get('instanceId')
  const nodeId = url.searchParams.get('nodeId')
  const status = url.searchParams.get('status')
  const behavior = url.searchParams.get('behavior')
  const kind = url.searchParams.get('kind')
  return bots.list((b) => {
    if (kind && kind !== (b.stressSessionId || b.loadBatchId ? 'temporary' : 'persistent')) return false
    if (instanceId && String(b.instanceId) !== instanceId) return false
    if (nodeId && String(b.nodeId) !== nodeId) return false
    if (status && b.status !== status) return false
    if (behavior && b.behavior !== behavior) return false
    if (q && !b.name.toLowerCase().includes(q) && !b.uuid.toLowerCase().includes(q)) return false
    return true
  })
}

/** 按状态聚合计数（connected/connecting/error/...）。 */
function countByStatus(rows: BotRow[]): Record<string, number> {
  const by: Record<string, number> = {}
  for (const b of rows) by[b.status] = (by[b.status] ?? 0) + 1
  return by
}

interface SummaryGroup {
  key: string
  label: string
  total: number
  online: number
}

/** 按指定维度把行分组为 summary.groups（key/label/total/online=connected 数）。 */
function groupRows(rows: BotRow[], dim: string): SummaryGroup[] {
  const buckets = new Map<string, BotRow[]>()
  for (const b of rows) {
    const key =
      dim === 'instance' ? String(b.instanceId)
      : dim === 'node' ? String(b.nodeId)
      : dim === 'status' ? b.status
      : b.behavior
    const arr = buckets.get(key) ?? []
    arr.push(b)
    buckets.set(key, arr)
  }
  return [...buckets.entries()].map(([key, arr]) => ({
    key,
    label:
      dim === 'instance' ? (INSTANCE_LABELS[Number(key)] ?? key)
      : dim === 'node' ? (NODE_LABELS[Number(key)] ?? key)
      : key,
    total: arr.length,
    online: arr.filter((b) => b.status === 'connected').length,
  }))
}

const GROUP_DIMS = new Set(['instance', 'node', 'status', 'behavior'])

function pushBotEvent(botId: number, type: string, data: Record<string, unknown>): void {
  const row = bots.get(botId)
  if (!row) return
  const payload = {
    botId,
    botUuid: row.uuid,
    type,
    data,
    timestamp: Date.now(),
  }
  const bytes = encoder.encode(`event: bot\ndata: ${JSON.stringify(payload)}\n\n`)
  for (const c of botEventControllers.get(botId) ?? []) {
    try {
      c.enqueue(bytes)
    } catch {
      botEventControllers.get(botId)?.delete(c)
    }
  }
}

function stressCounts(sessionId: number): { total: number; byStatus: Record<string, number> } {
  const rows = bots.list((b) => b.stressSessionId === sessionId)
  return { total: rows.length, byStatus: countByStatus(rows) }
}

function summarizeOrchestration(raw?: string): OrchestrationSummary | undefined {
  if (!raw?.includes('phases:')) return undefined
  const behaviorMatches = [...raw.matchAll(/^\s*behavior:\s*"?([^"\s#]+)"?/gm)]
  const durationMatches = [...raw.matchAll(/^\s*durationSec:\s*(\d+)/gm)]
  const behaviors = [...new Set(behaviorMatches.flatMap((m) => m[1] ? [m[1]] : []))]
  const durations = durationMatches.map((m) => Number(m[1]))
  const stagger = raw.match(/^\s*staggerMs:\s*(\d+)/m)
  return {
    enabled: true,
    loop: /^\s*loop:\s*true\s*$/m.test(raw),
    staggerMs: stagger ? Number(stagger[1]) : 0,
    phaseCount: Math.max(durations.length, behaviors.length),
    durationSec: durations.reduce((sum, value) => sum + value, 0),
    behaviors,
  }
}

export const handlers = [
  // GET /bots/summary：注册在 /bots 之前，避免 :id 通配吞掉 "summary"（MSW 按顺序匹配）。
  domainRoute('get', '/bots/summary', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const rows = filtered(url)
    const groupBy = url.searchParams.get('groupBy')
    const base = { total: rows.length, byStatus: countByStatus(rows) }
    if (groupBy && GROUP_DIMS.has(groupBy)) {
      return HttpResponse.json({ ...base, groupBy, groups: groupRows(rows, groupBy) })
    }
    if (groupBy) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: 'groupBy 非法值' }, { status: 400 })
    }
    return HttpResponse.json(base)
  }),

  domainRoute('get', '/bots', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const rows = filtered(url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 20) || 20))
    const start = (page - 1) * pageSize
    // 回填实例名（对齐真后端 BotListItem.instanceName）：一次建 Map，避免逐行 O(n) 查找。
    const names = new Map<number, string>()
    for (const inst of db<{ id: number; name: string }>('instances').list()) names.set(inst.id, inst.name)
    const items = rows.slice(start, start + pageSize).map((b) => ({ ...b, instanceName: names.get(b.instanceId) }))
    return HttpResponse.json({ items, total: rows.length, page, pageSize })
  }),

  domainRoute('post', '/bots', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    // 前端在 useCreateBot 里已 JSON.stringify(config)，故请求体 config 是字符串。
    const body = (await info.request.json()) as { instanceId: number; name: string; config: string; behavior: string; target?: string }
    const created = bots.insert({
      uuid: `bot-${Date.now()}`,
      instanceId: body.instanceId,
      nodeId: 1,
      name: body.name,
      status: 'pending',
      config: typeof body.config === 'string' ? body.config : JSON.stringify(body.config),
      behavior: body.behavior,
      target: body.target,
      workerId: 'node-1',
      createdAt: NOW,
      updatedAt: NOW,
    })
    return HttpResponse.json(created, { status: 201 })
  }),

  domainRoute('get', '/bots/stress-sessions', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 20) || 20))
    const names = new Map(db<{ id: number; name: string }>('instances').list().map((i) => [i.id, i.name]))
    const query = (url.searchParams.get('q') ?? '').trim().toLowerCase()
    const target = url.searchParams.get('instanceId')
    const state = url.searchParams.get('runState')
    const states: Record<string, string[]> = {
      active: ['starting', 'running', 'degraded', 'stopping', 'cancelling'],
      waiting: ['pending', 'preflighting', 'ready'],
      ended: ['completed', 'failed', 'cancelled', 'stopped', 'error'],
      failed: ['failed', 'error'],
    }
    const rows = stressSessions.list().map(row => ({ ...row, instanceName: names.get(row.instanceId) ?? row.instanceName }))
      .filter(row => (!target || row.instanceId === Number(target))
        && (!state || states[state]?.includes(row.runState || row.status))
        && (!query || row.id === Number(query.replace(/^#/, ''))
          || [row.name, row.namePrefix, row.instanceName].some(name => name?.toLowerCase().includes(query))))
      .sort((a, b) => b.id - a.id)
    const start = (page - 1) * pageSize
    return HttpResponse.json({
      items: rows.slice(start, start + pageSize).map((row) => {
        const counts = stressCounts(row.id)
        const full = serializeStressSession(row, counts)
        // 列表摘要：去掉大字段
        const { thresholds, allocations, verdictReasons, ...summary } = full as Record<string, unknown> & {
          commandSchedule?: unknown
          thresholds?: unknown
          allocations?: unknown
          verdictReasons?: unknown
        }
        return {
          ...summary,
          snapshotKind: row.schemaVersion === 2 ? 'commandSchedule' : 'legacy',
          profileType: row.loadProfile && typeof row.loadProfile === 'object' ? (row.loadProfile as { type?: string }).type : undefined,
        }
      }),
      total: rows.length,
      page,
      pageSize,
    })
  }),

  domainRoute('post', '/bots/stress-sessions', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as {
      instanceId: number
      count: number
      name?: string
      behavior?: string
      namePrefix: string
      config?: Record<string, unknown>
      orchestrationYaml?: string
      commandSchedule?: BotLoadTemplateRow['commandSchedule']
      loadProfile?: Record<string, unknown>
      thresholds?: Record<string, unknown>
      executorNodeIds?: number[]
    }
    const orchestrationSummary = summarizeOrchestration(body.orchestrationYaml)
    const hasCommandSchedule = !!body.commandSchedule?.commands?.length
    if (!body.instanceId || body.count < 1 || (!body.behavior && !orchestrationSummary && !hasCommandSchedule) || !body.namePrefix) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '参数错误' }, { status: 400 })
    }
    const cmdSummary: OrchestrationSummary | undefined = hasCommandSchedule
      ? {
          enabled: true,
          loop: false,
          staggerMs: 0,
          phaseCount: body.commandSchedule!.commands.length,
          durationSec: Math.ceil(body.commandSchedule!.durationMs / 1000),
          behaviors: ['command'],
        }
      : orchestrationSummary
    const row = stressSessions.insert({
      id: stressSessions.list().reduce((max, session) => Math.max(max, session.id), 0) + 1,
      uuid: `stress-${Date.now()}`,
      instanceId: body.instanceId,
      count: body.count,
      name: body.name?.trim() || body.namePrefix,
      ...(hasCommandSchedule || body.loadProfile ? {
        schemaVersion: 2,
        runState: 'pending',
        loadProfile: body.loadProfile,
        commandSchedule: body.commandSchedule,
        thresholds: body.thresholds,
        verdict: 'pending',
        verdictReasons: [],
        targetBots: body.count,
        currentStage: 0,
        commandCounts: {},
        failureSummary: {},
        allocations: [],
        barrier: { waiting: 0, arrived: 0, released: 0, timedOut: 0 },
      } : { schemaVersion: 1 }),
      behavior: body.behavior || cmdSummary?.behaviors[0] || 'idle',
      namePrefix: body.namePrefix,
      config: body.config,
      orchestrationYaml: body.orchestrationYaml,
      orchestrationSummary: cmdSummary,
      status: 'pending',
      startedAt: null,
      stoppedAt: null,
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
    })
    return HttpResponse.json(serializeStressSession(row, stressCounts(row.id)), { status: 201 })
  }),

  domainRoute('get', '/bots/stress-sessions/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    return HttpResponse.json(serializeStressSession(row, stressCounts(id)))
  }),

  domainRoute('post', '/bots/stress-sessions/:id/start', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })

    // 若带 planToken 则校验预检计划；旧 V1 空 body 仍兼容直接启动。
    let body: { planToken?: string } = {}
    try {
      body = (await info.request.json()) as { planToken?: string }
    } catch {
      body = {}
    }
    if (row.schemaVersion === 2 && !body.planToken) {
      return HttpResponse.json({ error: 'BOT_LOAD_INVALID_STATE', message: '请先预检' }, { status: 409 })
    }
    if (body.planToken) {
      const plan = preflightPlans.get(id)
      if (!plan || plan.planToken !== body.planToken) {
        return HttpResponse.json(
          { error: 'BOT_LOAD_INVALID_STATE', message: 'planToken 无效或已过期，请重新预检' },
          { status: 409 },
        )
      }
      if (Date.parse(plan.expiresAt) <= Date.now()) {
        return HttpResponse.json(
          { error: 'BOT_LOAD_INVALID_STATE', message: 'planToken 已过期，请重新预检' },
          { status: 409 },
        )
      }
    }

    const existing = bots.list((b) => b.stressSessionId === id)
    if (existing.length === 0) {
      for (let i = 1; i <= row.count; i++) {
        bots.insert({
          uuid: `stress-bot-${Date.now()}-${i}`,
          instanceId: row.instanceId,
          stressSessionId: id,
          nodeId: 1,
          name: `${row.namePrefix}-${String(i).padStart(3, '0')}`,
          status: 'pending',
          config: JSON.stringify(row.config ?? {}),
          behavior: row.orchestrationSummary?.enabled ? 'orchestrated' : row.behavior,
          workerId: 'node-1',
          createdAt: NOW,
          updatedAt: NOW,
        })
      }
    } else {
      for (const b of existing) bots.update(b.id, { status: 'connecting' })
    }
    const updated = stressSessions.update(id, {
      status: 'running',
      ...(row.schemaVersion === 2 ? { runState: 'running', allocations: preflightPlans.get(id)?.allocations } : {}),
      startedAt: new Date().toISOString(),
      stoppedAt: null,
    })!
    preflightPlans.delete(id)
    return HttpResponse.json({ ...updated, counts: stressCounts(id) }, { status: body.planToken ? 202 : 200 })
  }),

  // ───load-nodes / load-templates / preflight ───

  domainRoute('get', '/bots/route-check', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const params = new URL(info.request.url).searchParams
    const instanceId = Number(params.get('instanceId'))
    const proxyId = Number(params.get('proxyId'))
    const reg = db<{ id: number; backendId: number; proxyId: number; alias: string; enabled: boolean; restricted: boolean }>('registrations')
      .find(r => r.backendId === instanceId && r.proxyId === proxyId)
    if (!reg) return HttpResponse.json({ message: '未找到代理注册' }, { status: 404 })
    const instances = db<{ id: number; name: string; serverPort: number; status: string }>('instances')
    const proxy = instances.get(proxyId)
    const backend = instances.get(instanceId)
    const blockers = []
    if (!reg.enabled || reg.restricted) blockers.push('disabled')
    if (proxy && proxy.status !== 'RUNNING') blockers.push('proxyDown')
    if (backend?.status !== 'RUNNING') blockers.push('backendDown')
    return HttpResponse.json({
      instanceId, proxyId, proxyName: proxy?.name ?? 'BC', instanceName: backend?.name, alias: reg.alias,
      server: 'mc.example.com', port: proxy?.serverPort || 25565, kind: 'BungeeCord',
      defaultAlias: 'lobby', ready: !blockers.length, blockers,
      warnings: reg.alias === 'lobby' ? [] : ['differentDefault'],
    })
  }),

  domainRoute('get', '/bots/load-nodes', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const instanceId = Number(url.searchParams.get('instanceId'))
    if (!instanceId) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: 'instanceId 必填' }, { status: 400 })
    }
    const items = seedLoadNodes(instanceId)
    const totalCapacity = items.reduce((s, n) => s + n.maxBots, 0)
    const availableCapacity = items.reduce((s, n) => s + n.availableBots, 0)
    return HttpResponse.json({
      items,
      totalCapacity,
      availableCapacity,
      updatedAt: new Date().toISOString(),
    })
  }),

  domainRoute('get', '/bots/load-templates', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const url = new URL(info.request.url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 20) || 20))
    const q = url.searchParams.get('q')?.toLowerCase()
    const tag = url.searchParams.get('tag')
    let rows = loadTemplates.list((t) => !t.deleted)
    if (q) {
      rows = rows.filter(
        (t) => t.name.toLowerCase().includes(q) || t.description.toLowerCase().includes(q),
      )
    }
    if (tag) rows = rows.filter((t) => t.tags.includes(tag))
    const start = (page - 1) * pageSize
    return HttpResponse.json({
      items: rows.slice(start, start + pageSize),
      total: rows.length,
      page,
      pageSize,
    })
  }),

  domainRoute('post', '/bots/load-templates', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as Omit<BotLoadTemplateRow, 'id' | 'uuid' | 'createdBy' | 'createdAt' | 'updatedAt' | 'deleted'>
    if (!body.name?.trim()) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: 'name 必填' }, { status: 400 })
    }
    const name = body.name.trim()
    if (loadTemplates.find((t) => !t.deleted && t.name === name && t.createdBy === 1)) {
      return HttpResponse.json(
        { error: 'BOT_LOAD_TEMPLATE_NAME_CONFLICT', message: '模板名称冲突' },
        { status: 409 },
      )
    }
    if (!body.commandSchedule?.commands?.length) {
      return HttpResponse.json(
        { error: 'BOT_LOAD_SCENARIO_INVALID', message: '命令计划不能为空', details: { path: 'commandSchedule.commands', message: '至少 1 条' } },
        { status: 422 },
      )
    }
    const row = loadTemplates.insert({
      uuid: `tpl-${Date.now()}`,
      name,
      description: body.description ?? '',
      commandSchedule: body.commandSchedule,
      loadProfile: body.loadProfile ?? DEFAULT_PROFILE,
      thresholds: body.thresholds ?? DEFAULT_THRESHOLDS,
      tags: body.tags ?? [],
      createdBy: 1,
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
    })
    return HttpResponse.json(row, { status: 201 })
  }),

  domainRoute('get', '/bots/load-templates/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const row = loadTemplates.get(Number(info.params.id))
    if (!row || row.deleted) return HttpResponse.json({ error: 'NOT_FOUND', message: '模板不存在' }, { status: 404 })
    return HttpResponse.json(row)
  }),

  domainRoute('put', '/bots/load-templates/:id', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const existing = loadTemplates.get(id)
    if (!existing || existing.deleted) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '模板不存在' }, { status: 404 })
    }
    const body = (await info.request.json()) as Partial<BotLoadTemplateRow>
    const name = (body.name ?? existing.name).trim()
    if (
      loadTemplates.find((t) => !t.deleted && t.id !== id && t.name === name && t.createdBy === existing.createdBy)
    ) {
      return HttpResponse.json(
        { error: 'BOT_LOAD_TEMPLATE_NAME_CONFLICT', message: '模板名称冲突' },
        { status: 409 },
      )
    }
    const updated = loadTemplates.update(id, {
      name,
      description: body.description ?? existing.description,
      commandSchedule: body.commandSchedule ?? existing.commandSchedule,
      loadProfile: body.loadProfile ?? existing.loadProfile,
      thresholds: body.thresholds ?? existing.thresholds,
      tags: body.tags ?? existing.tags,
      updatedAt: new Date().toISOString(),
    })!
    return HttpResponse.json(updated)
  }),

  domainRoute('delete', '/bots/load-templates/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const existing = loadTemplates.get(id)
    if (!existing || existing.deleted) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '模板不存在' }, { status: 404 })
    }
    loadTemplates.update(id, { deleted: true, updatedAt: new Date().toISOString() })
    return new HttpResponse(null, { status: 204 })
  }),

  domainRoute('post', '/bots/load-templates/:id/runs', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const tpl = loadTemplates.get(Number(info.params.id))
    if (!tpl || tpl.deleted) {
      return HttpResponse.json({ error: 'NOT_FOUND', message: '模板不存在' }, { status: 404 })
    }
    const body = (await info.request.json()) as {
      instanceId: number
      name: string
      namePrefix: string
      config?: Record<string, unknown>
      executorNodeIds?: number[]
      commandScheduleOverride?: BotLoadTemplateRow['commandSchedule'] | null
      loadProfileOverride?: Record<string, unknown> | null
      thresholdsOverride?: Record<string, unknown> | null
    }
    if (!body.instanceId || !body.namePrefix) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '参数错误' }, { status: 400 })
    }
    const profile = (body.loadProfileOverride ?? tpl.loadProfile) as { type?: string; targetBots?: number; stages?: Array<{ targetBots: number }> }
    const count =
      profile.type === 'step' && profile.stages?.length
        ? Math.max(...profile.stages.map((s) => s.targetBots))
        : Number(profile.targetBots) || 50
    const row = stressSessions.insert({
      id: stressSessions.list().reduce((max, session) => Math.max(max, session.id), 0) + 1,
      uuid: `stress-${Date.now()}`,
      instanceId: body.instanceId,
      count,
      schemaVersion: 2,
      name: body.name || tpl.name,
      targetBots: count,
      runState: 'pending',
      templateId: tpl.id,
      commandSchedule: body.commandScheduleOverride ?? tpl.commandSchedule,
      loadProfile: body.loadProfileOverride ?? tpl.loadProfile,
      thresholds: body.thresholdsOverride ?? tpl.thresholds,
      behavior: 'orchestrated',
      verdict: 'pending',
      verdictReasons: [],
      currentStage: 0,
      allocations: [],
      commandCounts: {},
      failureSummary: {},
      barrier: { waiting: 0, arrived: 0, released: 0, timedOut: 0 },
      namePrefix: body.namePrefix,
      config: body.config,
      orchestrationYaml: undefined,
      orchestrationSummary: {
        enabled: true,
        loop: false,
        staggerMs: 0,
        phaseCount: (body.commandScheduleOverride ?? tpl.commandSchedule).commands.length,
        durationSec: Math.ceil((body.commandScheduleOverride ?? tpl.commandSchedule).durationMs / 1000),
        behaviors: ['command'],
      },
      status: 'pending',
      startedAt: null,
      stoppedAt: null,
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
    })
    return HttpResponse.json(serializeStressSession(row, stressCounts(row.id)), { status: 201 })
  }),

  domainRoute('post', '/bots/stress-sessions/:id/preflight', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    if (row.status !== 'pending' && row.status !== 'ready') {
      return HttpResponse.json(
        { error: 'BOT_LOAD_INVALID_STATE', message: '当前状态不可预检' },
        { status: 409 },
      )
    }
    let body: { executorNodeIds?: number[]; connectRatePerSecondPerNode?: number } = {}
    try {
      body = (await info.request.json()) as typeof body
    } catch {
      body = {}
    }

    const nodes = seedLoadNodes(row.instanceId)
    const candidates = (body.executorNodeIds?.length
      ? nodes.filter((n) => body.executorNodeIds!.includes(n.nodeId))
      : nodes.filter((n) => n.online && n.botWorkerReady && !n.legacy && n.availableBots > 0))

    const totalAvailable = candidates.reduce((s, n) => s + n.availableBots, 0)
    const targetBots = row.count
    const blockers: Array<{ code: string; message: string; nodeId?: number }> = []
    const warnings: Array<{ code: string; message: string }> = []

    for (const n of nodes) {
      if (n.legacy) warnings.push({ code: 'LEGACY_NODE', message: `${n.nodeName} 为 legacy，不参与 500+ 预检` })
      if (!n.online) warnings.push({ code: 'NODE_OFFLINE', message: `${n.nodeName} 离线` })
    }
    if (totalAvailable < targetBots) {
      blockers.push({
        code: 'CAPACITY_INSUFFICIENT',
        message: `可用容量 ${totalAvailable} < 目标 ${targetBots}`,
      })
    }

    const ready = blockers.length === 0
    const planToken = ready ? `plan-${id}-${Date.now()}` : undefined
    const expiresAt = ready ? new Date(Date.now() + 60_000).toISOString() : undefined
    const allocations = []
    if (ready) {
      let remaining = targetBots
      let ordinal = 0
      for (const n of candidates) {
        if (remaining <= 0) break
        const planned = Math.min(n.availableBots, remaining)
        allocations.push({
          batchId: `batch-${id}-${ordinal}`,
          ordinal,
          executorNodeId: n.nodeId,
          executorNodeUuid: n.nodeUuid,
          executorNodeName: n.nodeName,
          plannedCount: planned,
          connectStartAt: new Date().toISOString(),
          connectIntervalMs: 50,
          idempotencyKey: `idem-${id}-${n.nodeId}`,
        })
        remaining -= planned
        ordinal++
      }
      preflightPlans.set(id, {
        allocations,
        planToken: planToken!,
        expiresAt: expiresAt!,
        runId: id,
        targetBots,
        executorNodeIds: allocations.map((a) => a.executorNodeId),
      })
      stressSessions.update(id, { runState: 'ready', updatedAt: new Date().toISOString() })
    }

    return HttpResponse.json({
      runId: id,
      runUuid: row.uuid,
      ready,
      planToken,
      expiresAt,
      targetBots,
      totalAvailable,
      allocations,
      nodeCapacities: nodes,
      probe: {
        required: false as const,
        connected: false,
        instanceId: row.instanceId,
        instanceUuid: `i-${row.instanceId}`,
        message: 'ServerProbe 非必需',
      },
      estimatedDurationSeconds: 330,
      warnings,
      blockers,
      instanceId: row.instanceId,
    })
  }),

  domainRoute('post', '/bots/stress-sessions/:id/stop', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    if (row.schemaVersion === 2) {
      const rs = row.runState ?? ''
      if (rs === 'stopping') {
        return HttpResponse.json(serializeStressSession(row, stressCounts(id)), { status: 202 })
      }
      if (!['starting', 'running', 'degraded'].includes(rs)) {
        return HttpResponse.json({ error: 'BOT_LOAD_INVALID_STATE', message: '当前状态不可停止' }, { status: 409 })
      }
      const updated = stressSessions.update(id, {
        runState: 'stopping',
        status: 'running',
        updatedAt: new Date().toISOString(),
      })!
      return HttpResponse.json(serializeStressSession(updated, stressCounts(id)), { status: 202 })
    }
    for (const b of bots.list((bot) => bot.stressSessionId === id)) {
      bots.update(b.id, { status: 'stopped' })
    }
    const updated = stressSessions.update(id, { status: 'stopped', stoppedAt: NOW })!
    return HttpResponse.json({ ...updated, counts: stressCounts(id) })
  }),

  // ──观测子资源（简化 mock，可演示详情页）──────────────────────────

  domainRoute('post', '/bots/stress-sessions/:id/cancel', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    if (row.schemaVersion === 2) {
      const rs = row.runState ?? ''
      if (rs === 'cancelling') {
        return HttpResponse.json(serializeStressSession(row, stressCounts(id)), { status: 202 })
      }
      if (['completed', 'failed', 'cancelled'].includes(rs)) {
        return HttpResponse.json({ error: 'BOT_LOAD_INVALID_STATE', message: '当前状态不可取消' }, { status: 409 })
      }
      const updated = stressSessions.update(id, {
        runState: 'cancelling',
        status: 'running',
        updatedAt: new Date().toISOString(),
      })!
      return HttpResponse.json(serializeStressSession(updated, stressCounts(id)), { status: 202 })
    }
    return HttpResponse.json({ error: 'BOT_LOAD_INVALID_STATE', message: '仅 V2 运行支持 cancel' }, { status: 409 })
  }),

  domainRoute('post', '/bots/stress-sessions/:id/retry-failed', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    const body = (await info.request.json().catch(() => ({}))) as {
      requestId?: string
      botUuids?: string[]
      errorCodes?: string[]
      fromStepId?: string
    }
    if (!body.requestId) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '缺 requestId' }, { status: 400 })
    }
    const rs = row.runState ?? row.status
    if (row.schemaVersion === 2 && !['running', 'degraded'].includes(rs)) {
      return HttpResponse.json({ error: 'BOT_LOAD_INVALID_STATE', message: '仅运行中可重试失败' }, { status: 409 })
    }
    const requested = body.botUuids?.length ?? 3
    return HttpResponse.json(
      {
        requested,
        accepted: Math.max(0, requested - 1),
        skipped: requested > 0 ? 1 : 0,
        errors: requested > 0 ? [{ botUuid: body.botUuids?.[0], errorCode: 'RETRY_SKIP', message: '演示跳过一项' }] : [],
      },
      { status: 202 },
    )
  }),

  domainRoute('get', '/bots/stress-sessions/:id/metrics', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    const url = new URL(info.request.url)
    const resolution = (url.searchParams.get('resolution') || '15s') as string
    const base = Date.parse(row.startedAt || NOW) || Date.parse(NOW)
    const items = Array.from({ length: 12 }, (_, i) => {
      const ts = new Date(base + i * 15_000).toISOString()
      const connected = Math.min(row.targetBots ?? row.count, 70 + i * 2)
      const planned = row.targetBots ?? row.count
      return {
        timestamp: ts,
        stageIndex: row.currentStage ?? 0,
        counts: { planned, accepted: planned - 2, connecting: 5, connected, failed: 3, onlineRate: connected / planned },
        command: { planned: 300, sent: 80 + i * 8, failed: 2 + (i % 2), timedOut: 0, cancelled: 0 },
        barrier: { waiting: 0, arrived: 0, released: 0, timedOut: 0 },
        executor: [
          { nodeId: 1, activeBots: Math.floor(connected * 0.6), rssBytes: 256 * 1024 * 1024 + i * 1024, eventLoopP95Ms: 8 + i, cpuPercent: 12 + i, health: 'ok' },
          { nodeId: 2, activeBots: Math.floor(connected * 0.4), rssBytes: 180 * 1024 * 1024, eventLoopP95Ms: 10, cpuPercent: 9, health: 'ok' },
        ],
        latency: {
          connectP50Ms: 40 + i,
          connectP95Ms: 120 + i * 2,
          connectP99Ms: 200 + i * 3,
          scheduleLagP50Ms: 20 + i,
          scheduleLagP95Ms: 80 + i,
          scheduleLagP99Ms: 150 + i * 2,
          barrierReleaseLagP50Ms: null,
          barrierReleaseLagP95Ms: null,
          barrierReleaseLagP99Ms: null,
        },
        errors: { scenario: 2, network: 1 },
      }
    })
    return HttpResponse.json({
      items,
      from: items[0]?.timestamp ?? NOW,
      to: items[items.length - 1]?.timestamp ?? NOW,
      resolution: ['raw', '15s', '1m', '5m'].includes(resolution) ? resolution : '15s',
    })
  }),

  domainRoute('get', '/bots/stress-sessions/:id/bots', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    const url = new URL(info.request.url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 50) || 50))
    const q = url.searchParams.get('q')?.toLowerCase()
    const status = url.searchParams.get('status') || undefined
    const node = url.searchParams.get('executorNodeId') || undefined
    if (row.uuid !== 'stress-demo-v2-100') {
      const data = bots.list(b => b.stressSessionId === id && (!status || b.status === status)
        && (!q || b.name.toLowerCase().includes(q) || b.uuid.includes(q)) && (!node || String(b.nodeId) === node))
      const start = (page - 1) * pageSize
      const items = data.slice(start, start + pageSize).map(b => ({
        id: b.id, uuid: b.uuid, name: b.name, status: b.status, executorNodeId: b.nodeId, reconnectCount: 0,
      }))
      return HttpResponse.json({ items, total: data.length, page, pageSize })
    }
    const total = Math.min(row.targetBots ?? row.count, 500)
    const all = Array.from({ length: total }, (_, i) => {
      const n = i + 1
      const st = n % 17 === 0 ? 'error' : n % 5 === 0 ? 'connecting' : 'connected'
      return {
        id: 10_000 + n,
        uuid: `run-${id}-bot-${String(n).padStart(4, '0')}`,
        name: `${row.namePrefix}-${String(n).padStart(3, '0')}`,
        status: st,
        executorNodeId: n % 2 === 0 ? 2 : 1,
        stepId: n % 3 === 0 ? 'cmd_ping' : 'cmd_welcome',
        commandId: n % 3 === 0 ? 'cmd_ping' : 'cmd_welcome',
        reconnectCount: n % 11 === 0 ? 1 : 0,
        lastSeenAt: NOW,
        lastError: st === 'error' ? 'CONN_RESET' : undefined,
      }
    }).filter((b) => {
      if (q && !b.name.toLowerCase().includes(q) && !b.uuid.includes(q)) return false
      if (status && b.status !== status) return false
      if (node && String(b.executorNodeId) !== String(node)) return false
      return true
    })
    const start = (page - 1) * pageSize
    return HttpResponse.json({ items: all.slice(start, start + pageSize), total: all.length, page, pageSize })
  }),

  domainRoute('get', '/bots/stress-sessions/:id/failures', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    const url = new URL(info.request.url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 50) || 50))
    const category = url.searchParams.get('category') || undefined
    const seed = [
      { id: `f-${id}-1`, category: 'scenario', errorCode: 'CMD_SEND_FAIL', botUuid: `run-${id}-bot-0017`, message: 'bot.chat 同步抛错', stepId: 'cmd_ping', commandId: 'cmd_ping', executorNodeId: 1, retryable: true },
      { id: `f-${id}-2`, category: 'network', errorCode: 'CONN_RESET', botUuid: `run-${id}-bot-0034`, message: '连接被重置', executorNodeId: 2, retryable: true },
      { id: `f-${id}-3`, category: 'target', errorCode: 'AUTH_DENIED', botUuid: `run-${id}-bot-0051`, message: '目标服拒绝登录', executorNodeId: 1, retryable: false },
      { id: `f-${id}-4`, category: 'executor', errorCode: 'WORKER_BUSY', botUuid: `run-${id}-bot-0068`, message: '执行端队列满', executorNodeId: 2, retryable: true },
      { id: `f-${id}-5`, category: 'internal', errorCode: 'COORD_BUG', message: '协调器内部错误（无 bot）', retryable: false },
    ]
    const items = seed
      .filter((f) => !category || f.category === category)
      .map((f) => ({
        ...f,
        runUuid: row.uuid,
        actionRunId: f.botUuid ? `act-${f.id}` : undefined,
        occurredAt: NOW,
      }))
    const start = (page - 1) * pageSize
    return HttpResponse.json({ items: items.slice(start, start + pageSize), total: items.length, page, pageSize })
  }),

  domainRoute('get', '/bots/stress-sessions/:id/events', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    const url = new URL(info.request.url)
    const page = Math.max(1, Number(url.searchParams.get('page') ?? 1) || 1)
    const pageSize = Math.min(100, Math.max(1, Number(url.searchParams.get('pageSize') ?? 50) || 50))
    const type = url.searchParams.get('type') || undefined
    const snapshotEventId = url.searchParams.get('snapshotEventId') || '100'
    const base = [
      { eventId: '100', type: 'run-state', payload: { runState: row.runState ?? 'running', previousRunState: 'starting' } },
      { eventId: '99', type: 'stage', payload: { stageIndex: row.currentStage ?? 0, targetBots: row.targetBots ?? row.count, state: 'holding' } },
      {
        eventId: '98',
        type: 'command-send',
        stepId: 'cmd_welcome',
        payload: { mode: 'aggregate', windowStart: NOW, windowEnd: NOW, planned: 100, sent: 88, failed: 2, timedOut: 0, cancelled: 0, lagP95Ms: 45 },
      },
      {
        eventId: '97',
        type: 'command-send',
        stepId: 'cmd_ping',
        actionRunId: 'act-f-1',
        botUuid: `run-${id}-bot-0017`,
        commandId: 'cmd_ping',
        payload: { mode: 'item', occurrence: 0, attempt: 1, status: 'failed', lagMs: 12, errorCode: 'CMD_SEND_FAIL', message: 'bot.chat 同步抛错' },
      },
      {
        eventId: '96',
        type: 'worker-health',
        executorNodeId: 1,
        payload: { health: 'ok', activeBots: 54, rssBytes: 260_000_000, eventLoopP95Ms: 9, cpuPercent: 14 },
      },
    ]
    const filtered = base
      .filter((e) => !type || e.type === type)
      .filter((e) => Number(e.eventId) <= Number(snapshotEventId || '100'))
      .map((e) => ({
        ...e,
        runId: id,
        runUuid: row.uuid,
        timestamp: NOW,
      }))
    const start = (page - 1) * pageSize
    return HttpResponse.json({
      items: filtered.slice(start, start + pageSize),
      total: filtered.length,
      page,
      pageSize,
      snapshotEventId: page === 1 ? '100' : snapshotEventId,
    })
  }),

  domainRoute('get', '/bots/stress-sessions/:id/report', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })
    const rs = row.runState ?? row.status
    if (row.schemaVersion === 2 && !['completed', 'failed', 'cancelled'].includes(rs)) {
      return HttpResponse.json({ error: 'BOT_LOAD_REPORT_NOT_READY', message: '运行未终态' }, { status: 409 })
    }
    const url = new URL(info.request.url)
    const format = url.searchParams.get('format')
    if (format !== 'json' && format !== 'csv') {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: 'format 须为 json|csv' }, { status: 400 })
    }
    const run = serializeStressSession(row, stressCounts(id))
    if (format === 'csv') {
      const bom = '\uFEFF'
      const header =
        'section,run_uuid,stage_index,key,id,node_id,node_uuid,bot_uuid,command_id,status,verdict,reason_state,expected,actual,unit,count,planned,sent,failed,timed_out,cancelled,p50_ms,p95_ms,p99_ms,started_at,ended_at,occurred_at,error_code,message,value_json\r\n'
      const body =
        `summary,${row.uuid},,run,,,,,,,${rs},${row.verdict ?? ''},,,,,${row.maxStableBots ?? 0},,,,,,,,,,,,,,\r\n` +
        `disclaimer,${row.uuid},,disclaimer,,,,,,,,,,,,,,,,,,,,,,,,${JSON.stringify(DISCLAIMER).replaceAll('"', '""')},\r\n`
      return new HttpResponse(bom + header + body, {
        headers: {
          'Content-Type': 'text/csv; charset=utf-8',
          'Content-Disposition': `attachment; filename="bot-load-${row.uuid}.csv"`,
        },
      })
    }
    const report = {
      run,
      stages: [{ stageIndex: 0, targetBots: row.targetBots ?? row.count, state: rs, verdict: row.verdict ?? 'pending', verdictReasons: row.verdictReasons ?? [] }],
      verdictReasons: row.verdictReasons ?? [],
      maxStableBots: row.maxStableBots ?? 0,
      latency: {
        connectP50Ms: 45,
        connectP95Ms: 120,
        connectP99Ms: 200,
        scheduleLagP50Ms: 25,
        scheduleLagP95Ms: 90,
        scheduleLagP99Ms: 160,
        barrierReleaseLagP50Ms: null,
        barrierReleaseLagP95Ms: null,
        barrierReleaseLagP99Ms: null,
      },
      failures: {
        summary: { target: 1, executor: 1, network: 1, scenario: 1, internal: 1 },
        items: [],
      },
      executors: [
        { nodeId: 1, nodeUuid: 'node-uuid-1', health: 'ok', peakActiveBots: 60 },
        { nodeId: 2, nodeUuid: 'node-uuid-2', health: 'ok', peakActiveBots: 40 },
      ],
      commands: row.commandCounts ?? {},
      barriers: {},
      disclaimer: DISCLAIMER,
    }
    return HttpResponse.json(report, {
      headers: { 'Content-Disposition': `attachment; filename="bot-load-${row.uuid}.json"` },
    })
  }),

  /** 简化会话 SSE：发 init + 少量增量后保持心跳；终态发 complete 并结束。 */
  domainRoute('get', '/bots/stress-sessions/:id/stream', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = stressSessions.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: '压测会话不存在' }, { status: 404 })

    let closed = false
    let tick = 0
    let timer: ReturnType<typeof setInterval> | null = null
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        const send = (event: string, data: unknown, eventId?: string) => {
          if (closed) return
          const idLine = eventId ? `id: ${eventId}\n` : ''
          controller.enqueue(
            encoder.encode(`${idLine}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`),
          )
        }
        const run = serializeStressSession(row, stressCounts(id))
        send('init', { run, lastEventId: '0' }, '0')
        if (['completed', 'failed', 'cancelled'].includes(row.runState ?? '')) {
          send(
            'complete',
            {
              runState: row.runState,
              verdict: row.verdict ?? 'pending',
              verdictReasons: row.verdictReasons ?? [],
              reportReady: true,
              disclaimer: DISCLAIMER,
              timestamp: new Date().toISOString(),
            },
            'done',
          )
          controller.close()
          return
        }
        // 轻量增量：每 2s 推 counts/metric；约 6 次后仅心跳注释。
        timer = setInterval(() => {
          if (closed) return
          tick += 1
          const latest = stressSessions.get(id) ?? row
          if (['completed', 'failed', 'cancelled'].includes(latest.runState ?? '')) {
            send(
              'complete',
              {
                runState: latest.runState,
                verdict: latest.verdict ?? 'pending',
                verdictReasons: latest.verdictReasons ?? [],
                reportReady: true,
                disclaimer: DISCLAIMER,
                timestamp: new Date().toISOString(),
              },
              `c-${tick}`,
            )
            if (timer) clearInterval(timer)
            controller.close()
            return
          }
          if (tick <= 6) {
            const lc = { ...(latest.loadCounts ?? {}), connected: Math.min((latest.targetBots ?? 100), 90 + tick) }
            send(
              'counts',
              {
                counts: lc,
                commandCounts: latest.commandCounts ?? {},
                barrier: latest.barrier ?? { waiting: 0, arrived: 0, released: 0, timedOut: 0 },
                timestamp: new Date().toISOString(),
              },
              `cnt-${tick}`,
            )
            send(
              'metric',
              {
                timestamp: new Date().toISOString(),
                stageIndex: latest.currentStage ?? 0,
                counts: lc,
                command: { planned: 300, sent: 120 + tick * 5, failed: 5, timedOut: 1, cancelled: 0 },
                barrier: latest.barrier ?? {},
                executor: [
                  { nodeId: 1, activeBots: 54 + tick, rssBytes: 260_000_000, eventLoopP95Ms: 9, cpuPercent: 14, health: 'ok' },
                  { nodeId: 2, activeBots: 36, rssBytes: 180_000_000, eventLoopP95Ms: 11, cpuPercent: 10, health: 'ok' },
                ],
                latency: {
                  connectP50Ms: 42,
                  connectP95Ms: 118,
                  connectP99Ms: 190,
                  scheduleLagP50Ms: 22,
                  scheduleLagP95Ms: 85,
                  scheduleLagP99Ms: 140,
                  barrierReleaseLagP50Ms: null,
                  barrierReleaseLagP95Ms: null,
                  barrierReleaseLagP99Ms: null,
                },
                errors: {},
              },
              `m-${tick}`,
            )
          } else {
            controller.enqueue(encoder.encode(`: heartbeat ${tick}\n\n`))
          }
        }, 2000)
      },
      cancel() {
        closed = true
        if (timer) clearInterval(timer)
      },
    })
    return new HttpResponse(stream, {
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' },
    })
  }),

  domainRoute('get', '/bots/:id/events', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = bots.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: 'Bot 不存在' }, { status: 404 })
    let ref: ReadableStreamDefaultController<Uint8Array>
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        ref = controller
        const set = botEventControllers.get(id) ?? new Set<ReadableStreamDefaultController<Uint8Array>>()
        set.add(controller)
        botEventControllers.set(id, set)
        const init = { botId: id, botUuid: row.uuid, type: 'state', data: { status: row.status, behavior: row.behavior, health: 20, food: 20 }, timestamp: Date.now() }
        controller.enqueue(encoder.encode(`event: bot\ndata: ${JSON.stringify(init)}\n\n`))
      },
      cancel() {
        botEventControllers.get(id)?.delete(ref)
      },
    })
    return new HttpResponse(stream, {
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' },
    })
  }),

  domainRoute('get', '/bots/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const row = bots.get(Number(info.params.id))
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: 'Bot 不存在' }, { status: 404 })
    return HttpResponse.json(row)
  }),

  domainRoute('delete', '/bots/:id', (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    if (!bots.get(id)) return HttpResponse.json({ error: 'NOT_FOUND', message: 'Bot 不存在' }, { status: 404 })
    if (bots.get(id)?.stressSessionId || bots.get(id)?.loadBatchId) return HttpResponse.json({ error: 'BOT_FLEET_MANAGED' }, { status: 409 })
    bots.remove(id)
    return new HttpResponse(null, { status: 204 })
  }),

  domainRoute('post', '/bots/:id/behavior', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    const row = bots.get(id)
    if (!row) return HttpResponse.json({ error: 'NOT_FOUND', message: 'Bot 不存在' }, { status: 404 })
    if (row.stressSessionId || row.loadBatchId) return HttpResponse.json({ error: 'BOT_FLEET_MANAGED' }, { status: 409 })
    const { behavior, target } = (await info.request.json()) as { behavior: string; target?: string }
    bots.update(id, { behavior, target: target ?? row.target })
    return HttpResponse.json({ message: '已切换' })
  }),

  domainRoute('post', '/bots/:id/command', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const id = Number(info.params.id)
    if (!bots.get(id)) return HttpResponse.json({ error: 'NOT_FOUND', message: 'Bot 不存在' }, { status: 404 })
    if (bots.get(id)?.stressSessionId || bots.get(id)?.loadBatchId) return HttpResponse.json({ error: 'BOT_FLEET_MANAGED' }, { status: 409 })
    const { command } = (await info.request.json()) as { command?: string }
    if (!command) return HttpResponse.json({ error: 'INVALID_REQUEST', message: '缺 command' }, { status: 400 })
    pushBotEvent(id, 'command-sent', { command })
    return HttpResponse.json({ message: '已发送' })
  }),

  domainRoute('post', '/bots/batch', async (info) => {
    const denied = requireAuth(info)
    if (denied) return denied
    const body = (await info.request.json()) as {
      action: 'set-behavior' | 'start' | 'stop' | 'delete'
      ids?: number[]
      filter?: { instanceId?: number; nodeId?: number; status?: string; behavior?: string; q?: string; kind?: string }
      target?: string
      behavior?: string
    }
    // 解析目标：ids 优先；否则按 filter 收敛（与 GET /bots 同维度）。
    let targets: BotRow[]
    if (body.ids && body.ids.length > 0) {
      targets = body.ids.map((id) => bots.get(id)).filter((b): b is BotRow => !!b)
    } else if (body.filter) {
      const f = body.filter
      targets = bots.list((b) => {
        if (f.kind === 'persistent' && (b.stressSessionId || b.loadBatchId)) return false
        if (f.instanceId != null && b.instanceId !== f.instanceId) return false
        if (f.nodeId != null && b.nodeId !== f.nodeId) return false
        if (f.status && b.status !== f.status) return false
        if (f.behavior && b.behavior !== f.behavior) return false
        if (f.q && !b.name.toLowerCase().includes(f.q.toLowerCase())) return false
        return true
      })
    } else {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: '目标为空' }, { status: 400 })
    }
    if (body.action === 'set-behavior' && !body.behavior) {
      return HttpResponse.json({ error: 'INVALID_REQUEST', message: 'set-behavior 缺 behavior' }, { status: 400 })
    }

    const requested = targets.length
    const errors: { botId: number; errorCode: string; error: string }[] = []
    for (const b of targets) {
      if (b.stressSessionId || b.loadBatchId) {
        errors.push({ botId: b.id, errorCode: 'BOT_FLEET_MANAGED', error: '压测托管' })
        continue
      }
      switch (body.action) {
        case 'set-behavior':
          bots.update(b.id, { behavior: body.behavior!, target: body.target ?? b.target })
          break
        case 'stop':
          bots.update(b.id, { status: 'stopped' })
          break
        case 'delete':
          bots.remove(b.id)
          break
        case 'start':
          bots.update(b.id, { status: 'connecting' })
          break
      }
    }
    return HttpResponse.json({ action: body.action, requested, succeeded: requested - errors.length, failed: errors.length, skipped: (body.ids?.length ?? requested) - requested, errors })
  }),
]
