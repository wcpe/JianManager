import type { Behavior } from '../behavior/base.js'
import { createScenarioAction } from '../scenario/actions.js'
import { ScenarioRunner } from '../scenario/runner.js'
import type { ScenarioAction, ScenarioBotCapabilities, ScenarioStep } from '../scenario/types.js'
import type {
  ActionEvent,
  ActionSignal,
  BotConfig,
  BotItemResult,
  BotStateSnapshot,
  CreateBotsCommand,
  FleetHeartbeatEvent,
  GetFleetSnapshotCommand,
  IpcCommand,
  SignalActionsCommand,
  SignalItemResult,
  StopBotsCommand,
  WorkerReadyEvent,
} from './types.js'

const MAX_BATCH_SIZE = 50
const MAX_SIGNAL_BATCH_SIZE = 100
const DEFAULT_IDEMPOTENCY_TTL_MS = 60 * 60 * 1000
const DEFAULT_IDEMPOTENCY_CACHE_SIZE = 1000
/** 
 * 大舰队默认客户端视距：2 是协议允许的最小值。
 *
 * 实测（30 Bot 稳态，同机同服）：视距从 'tiny'(6) 降到 2，
 * 每 Bot 内存 31.7MB → 16.6MB（-47.6%）、下行流量 137.8MB → 60.1MB（-56%），
 * CPU 持平——区块解析开销在收到时已付清，常驻的是区块数据本身。
 */
const DEFAULT_VIEW_DISTANCE = process.env.JM_BOT_WORKER_VIEW_DISTANCE || 2
/** 
 * 无需本地物理模拟的行为集合：这些行为不让 Bot 自行移动。
 * Mineflayer 给每个 Bot 挂一个 50ms 物理 timer（碰撞/重力/区块查询），
 * 数百 Bot 时是单线程事件循环的最大开销，会导致 keepalive 滞后被服务器
 * 判 Timed out 集体踢下线；站立不动的 Bot 关掉它可显著降低稳态占用。
 */
const PHYSICS_FREE_BEHAVIORS = new Set(['idle'])
/** 
 * 大舰队默认禁用的 Mineflayer 内建插件。
 *
 * Mineflayer 无条件加载 39 个插件，其中多数只服务于「真实玩法」（挖矿、合成、
 * 附魔、床、钓鱼、告示牌…）。压测舰队用不到它们，而每个插件都会注册收包监听器
 * 与状态机。实测禁用后每 Bot CPU 0.713% → 0.537%（-24.7%）。
 *
 * 必须保留的插件（被 pathfinder / 本项目代码依赖）：
 *   - blocks     : blockAt（pathfinder + ray_trace 依赖）
 *   - entities   : attack / nearestEntity / 实体追踪
 *   - physics    : setControlState / lookAt（移动与视线）
 *   - game       : 游戏状态机（登录、维度、时间基准）
 *   - settings   : 客户端设置（视距上报，禁掉会直接报错）
 *   - chat       : bot.chat（本项目 5 处调用）
 *   - health     : 血量/食物状态（状态上报）
 *   - inventory  : pathfinder 依赖 bot.inventory 判断手持物品
 *   - simple_inventory : inventory.js 的收包处理会直接调用 bot.setQuickBarSlot，禁用即崩
 *   - digging    : 经 block.digTime 注入挖掘耗时，pathfinder/movements 计算通行代价时调用
 *   - plugin_channels / time / tablist / team 等由 mineflayer 内部或状态采集使用
 */
export const DISABLED_MELEE_PLUGINS = [
  'anvil',
  'bed',
  'block_actions',
  'book',
  'boss_bar',
  'chest',
  'command_block',
  'craft',
  'creative',
  'enchantment_table',
  'experience',
  'explosion',
  'fishing',
  'furnace',
  'generic_place',
  'particle',
  'place_block',
  'place_entity',
  'rain',
  'resource_pack',
  'scoreboard',
  'sound',
  'spawn_point',
  'title',
] as const

/** 构造 Mineflayer 插件开关表；JM_BOT_WORKER_KEEP_PLUGINS=all 可整体关闭裁剪。 */
export function resolvePluginOptions(
  env: NodeJS.ProcessEnv = process.env,
): Record<string, boolean> {
  if ((env.JM_BOT_WORKER_KEEP_PLUGINS || '').toLowerCase() === 'all') return {}
  const opts: Record<string, boolean> = {}
  for (const name of DISABLED_MELEE_PLUGINS) opts[name] = false
  return opts
}

/** 供回归测试断言：pathfinder 与本项目代码依赖的插件绝不允许出现在禁用清单里。 */
export const REQUIRED_PLUGINS = [
  'blocks',
  'entities',
  'physics',
  'game',
  'settings',
  'chat',
  'health',
  'inventory',
  'simple_inventory',
  'digging',
] as const

/** 解析该 Bot 是否启用客户端物理；显式配置优先，其次按行为判定。 */
function resolvePhysicsEnabled(config: BotConfig): boolean {
  if (config.disablePhysics !== undefined) return config.disablePhysics !== true
  const behavior = (config.behavior || 'idle').toLowerCase()
  return !PHYSICS_FREE_BEHAVIORS.has(behavior)
}
/** 自动重连：base=1s、max=60s、jitter=20%；连续失败 ≥10 次后固定 max delay。 */
const RECONNECT_BASE_MS = 1_000
const RECONNECT_MAX_MS = 60_000
const RECONNECT_JITTER_RATIO = 0.2
const RECONNECT_DEGRADED_ATTEMPTS = 10
/**
 * 自动重连累计次数硬上限（方案 C 兜底）。
 *
 * 压测 Bot 使用确定性用户名，重连必然顶掉同名旧会话；若旧会话因 TCP 注销延迟
 * 反过来把新连接顶掉，就形成「顶号乒乓」——每次成功 spawn 都会清零 consecutiveFailures，
 * 使纯退避永不饱和。reconnectCount 只增不清，超限后放弃重连把 Bot 置为终态，
 * 等待 CP 显式处置（retry-failed 或会话停止），打破无限循环。
 */
const RECONNECT_COUNT_HARD_LIMIT = 10
/**
 * 同名会话顶号踢出特征：离线/在线模式服务端文案均含其中一段。
 * 被顶号说明同名会话仍在线（或服务端尚未完成旧会话注销），继续重连只会反向顶号乒乓。
 */
const DUPLICATE_LOGIN_KICK_PATTERN = /logged in from another location|duplicate/i

/** Mineflayer 新旧版本的 kicked reason 可能是字符串、Chat/NBT 对象或原始值；统一序列化后再匹配。 */
function normalizeKickReason(reason: unknown): string {
  if (typeof reason === 'string') return reason
  try {
    return JSON.stringify(reason) ?? String(reason)
  } catch {
    return String(reason)
  }
}

/**
 * 聊天通道尚未就绪的专用错误码。
 *
 * mineflayer 的 client.chat 在连接进入 PLAY 状态时才由 minecraft-protocol 赋值；
 * 在那之前调用 bot.chat 会抛裸 TypeError（"bot._client.chat is not a function"）。
 * 用可识别错误码区分「时序未就绪」与真正的内部错误：错误对象以 ChatNotReadyError
 * 类型携带，runner 捕获后按 errorCode 原样透传（而非一概包装成 ACTION_INTERNAL_ERROR），
 * CP 与重试逻辑便可把它归类为可重试的时序错误。
 */
export const CHAT_NOT_READY = 'CHAT_NOT_READY'

/** 携带结构化错误码的聊天未就绪错误。 */
export class ChatNotReadyError extends Error {
  readonly errorCode = CHAT_NOT_READY

  constructor(message: string) {
    super(message)
    this.name = 'ChatNotReadyError'
  }
}

interface McEntityLike {
  id: string | number
  type?: string
  kind?: string
  name?: string
  mobType?: string
  username?: string
  health?: number
  isValid?: boolean
  position?: { x: number; y: number; z: number }
}

interface McBotLike {
  username: string
  health: number
  food: number
  entity?: McEntityLike
  entities?: Record<string, McEntityLike>
  pathfinder?: { setGoal(goal: unknown): void }
  loadPlugin?(plugin: unknown): void
  attack?(entity: McEntityLike): void
  respawn?(): void
  on(event: string, listener: (...args: never[]) => void): unknown
  off?(event: string, listener: (...args: never[]) => void): unknown
  removeListener?(event: string, listener: (...args: never[]) => void): unknown
  quit(): void
  chat(message: string): void
  /** mineflayer 内部协议客户端：chat 函数仅在连接进入 PLAY 状态后才赋值。 */
  _client?: { chat?: unknown }
}

interface ScenarioCapabilityState {
  spawned: boolean
  dead: boolean
  spawnEventSeq: number
  endReason?: string
  mcBot: McBotLike | null
  pathfinderEvents: { goalReached: number; pathFailed: number }
  pathfinderInit: Promise<boolean> | null
  pathfinderGoals: typeof import('mineflayer-pathfinder').goals | null
  capabilities: ScenarioBotCapabilities
}

interface BotInstance {
  config: BotConfig
  fleetManaged: boolean
  /** desired running 时断线自动重连；stop 后为 false，禁止复活。 */
  desiredRunning: boolean
  behavior: Behavior | null
  scenarioRunner: ScenarioRunner | null
  scenarioState: ScenarioCapabilityState | null
  status: string
  mcBot: McBotLike | null
  connectTimer: unknown | null
  reconnectTimer: unknown | null
  reconnectCount: number
  consecutiveFailures: number
  /**
   * 终态停机标记：Scenario 已自然终态、重连次数耗尽或被同名顶号时置 true。
   * 置位后实例保留在 bots 表中（快照持续上报，CP 不会把它当缺口重新武装），
   * 但一切自动重连路径都不再放行；只有 CP 显式 stop/retry（新 assignment）能改变它。
   */
  terminalStop: boolean
  /** 终态错误码与说明：随每次快照持续上报，保证 CP last_error 不被周期快照清空。 */
  terminalErrorCode?: string
  terminalError?: string
  /** 持有进程级连接信号量时为 true，释放时必须归还。 */
  holdingConnectSlot: boolean
  eventCleanup: (() => void) | null
}

interface CachedBatchResult {
  fingerprint: string
  expiresAt: number
  batchId?: string
  idempotencyKey?: string
  results: BotItemResult[]
}

interface StopDiagnostic {
  botId: string
  generation?: number
  reason?: string
}

/** Fleet 控制器依赖，Mineflayer 和时钟均可替换以避免单元测试真实联网。 */
export interface FleetControllerOptions {
  maxBots: number
  workerEpoch: string
  workerEpochGeneration: number
  sendEvent: (event: object) => void
  createBot: (options: Record<string, unknown>) => McBotLike
  createBehavior: (botId: string, behavior: string, config?: unknown) => Behavior
  now?: () => number
  setTimeout?: (callback: () => void, delayMs: number) => unknown
  clearTimeout?: (timer: unknown) => void
  setInterval?: (callback: () => void, intervalMs: number) => unknown
  clearInterval?: (timer: unknown) => void
  idempotencyTtlMs?: number
  idempotencyCacheSize?: number
  /** 进程级同时 connecting 上限；默认 min(10, maxBots/5)，至少 1。 */
  maxConcurrentConnecting?: number
  /** 可注入抖动 [0,1)，测试可固定为 0。 */
  random?: () => number
  /** 单 Bot 自动重连累计上限；默认 10，运维可按节点网络/维护窗口调宽。 */
  reconnectHardLimit?: number
  signalRouter?: (signal: ActionSignal, config: BotConfig) => SignalItemResult
  onBotStopped?: (diagnostic: StopDiagnostic) => void
}

/** 管理 Fleet IPC 的批量准入、连接门控、自动重连、快照与通用信号回执。 */
export class FleetController {
  private readonly bots = new Map<string, BotInstance>()
  private readonly idempotencyCache = new Map<string, CachedBatchResult>()
  private readonly maxBots: number
  private readonly workerEpoch: string
  private readonly workerEpochGeneration: number
  private readonly sendEvent: FleetControllerOptions['sendEvent']
  private readonly createBot: FleetControllerOptions['createBot']
  private readonly createBehavior: FleetControllerOptions['createBehavior']
  private readonly now: () => number
  private readonly schedule: NonNullable<FleetControllerOptions['setTimeout']>
  private readonly cancelSchedule: NonNullable<FleetControllerOptions['clearTimeout']>
  private readonly scheduleTick: NonNullable<FleetControllerOptions['setInterval']>
  private readonly cancelTick: NonNullable<FleetControllerOptions['clearInterval']>
  private readonly idempotencyTtlMs: number
  private readonly idempotencyCacheSize: number
  private readonly maxConcurrentConnecting: number
  private readonly random: () => number
  private readonly reconnectHardLimit: number
  private readonly signalRouter?: FleetControllerOptions['signalRouter']
  private readonly onBotStopped?: FleetControllerOptions['onBotStopped']
  private eventSeq = 0
  private tickTimer: unknown | null = null
  private tickInFlight = false
  private stopped = false
  /** 当前占用的 connecting 信号量。 */
  private connectingSlots = 0
  /** 等待信号量的重连队列（FIFO）。 */
  private readonly connectWaiters: string[] = []

  constructor(options: FleetControllerOptions) {
    this.maxBots = options.maxBots
    this.workerEpoch = options.workerEpoch
    this.workerEpochGeneration = options.workerEpochGeneration
    this.sendEvent = options.sendEvent
    this.createBot = options.createBot
    this.createBehavior = options.createBehavior
    this.now = options.now ?? Date.now
    this.schedule = options.setTimeout ?? ((callback, delayMs) => setTimeout(callback, delayMs))
    this.cancelSchedule = options.clearTimeout ?? ((timer) => clearTimeout(timer as ReturnType<typeof setTimeout>))
    this.scheduleTick = options.setInterval ?? ((callback, intervalMs) => setInterval(callback, intervalMs))
    this.cancelTick = options.clearInterval ?? ((timer) => clearInterval(timer as ReturnType<typeof setInterval>))
    this.idempotencyTtlMs = options.idempotencyTtlMs ?? DEFAULT_IDEMPOTENCY_TTL_MS
    this.idempotencyCacheSize = options.idempotencyCacheSize ?? DEFAULT_IDEMPOTENCY_CACHE_SIZE
    this.maxConcurrentConnecting = options.maxConcurrentConnecting
      ?? Math.max(1, Math.min(10, Math.floor(options.maxBots / 5) || 1))
    this.random = options.random ?? Math.random
    this.reconnectHardLimit = Math.max(1, Math.floor(options.reconnectHardLimit ?? RECONNECT_COUNT_HARD_LIMIT))
    this.signalRouter = options.signalRouter
    this.onBotStopped = options.onBotStopped
  }

  /** 处理 Fleet 命令；返回 false 表示应交给旧 IPC 分支。 */
  handleCommand(command: IpcCommand | { cmd: string }): boolean {
    switch (command.cmd) {
      case 'create-bots': {
        this.createBots(command as CreateBotsCommand)
        return true
      }
      case 'stop-bots': {
        this.stopBots(command as StopBotsCommand)
        return true
      }
      case 'signal-actions': {
        const signal = command as SignalActionsCommand
        this.signalActions(signal.requestId, signal.signals)
        return true
      }
      case 'run-script':
        return this.rejectScenarioScript(command as { botIds?: string[] })
      case 'get-fleet-snapshot': {
        const snapshot = command as GetFleetSnapshotCommand
        this.sendEvent({
          evt: 'fleet-snapshot-result',
          requestId: snapshot.requestId,
          bots: this.snapshots(),
        })
        return true
      }
      default:
        return false
    }
  }

  /** 返回 worker-ready 的冻结能力字段。 */
  workerReady(botWorkerVersion: string): WorkerReadyEvent {
    return {
      evt: 'worker-ready',
      workerEpoch: this.workerEpoch,
      workerEpochGeneration: this.workerEpochGeneration,
      botWorkerVersion,
      maxBots: this.maxBots,
      features: ['fleet-v1'],
      capacityGeneration: 1,
    }
  }

  /** 路由场景引擎产生的冻结动作事件，并沿用 Fleet 统一事件序列。 */
  emitActionEvent(action: ActionEvent['action']): void {
    this.eventSeq++
    this.sendEvent({ evt: 'action-event', action })
  }

  /** 返回 heartbeat 的 Fleet 容量与进程指标。 */
  heartbeat(eventLoopP95Ms: number): FleetHeartbeatEvent {
    const metrics = this.metrics()
    return {
      evt: 'heartbeat',
      activeBots: metrics.activeBots,
      connectingBots: metrics.connectingBots,
      rssBytes: process.memoryUsage().rss,
      eventLoopP95Ms,
      droppedEvents: 0,
      capacityGeneration: 1,
    }
  }

  /** 返回当前利用率。 */
  metrics(): { activeBots: number; connectingBots: number; maxBots: number } {
    let connectingBots = 0
    for (const instance of this.bots.values()) {
      if (instance.status === 'connecting') connectingBots++
    }
    return { activeBots: this.bots.size, connectingBots, maxBots: this.maxBots }
  }

  /** 由单一集中 scheduler 驱动全部旧行为与 ScenarioRunner。 */
  async tick(now = this.now()): Promise<void> {
    if (this.tickInFlight || this.stopped) return
    this.tickInFlight = true
    try {
      for (const [botId, instance] of this.bots) {
        // 快速跳过无实际工作的 Bot。
        //
        // 必要性：本 tick 每 250ms 跑一次全量 Bot。若对每个 Bot 都 await 一次
        // （即使 IdleBehavior.tick 是空函数），500 Bot 会产生 2000 次/秒的微任务
        // 让出与恢复，与 mineflayer 的收包处理争抢事件循环调度，实测把 p95 推到
        // 十几秒（心跳/keepalive 随之停发）。这里把「不需要 tick」的判定提到 await 之前，
        // 让纯 idle 的 Bot 完全不产生微任务。
        if (!this.needsTick(instance)) continue
        await this.tickInstance(botId, instance, now)
      }
    } finally {
      this.tickInFlight = false
    }
  }

  /** 
   * 该实例本轮是否需要执行行为 tick。
   *
   * 只有「有场景脚本」或「行为确实需要周期性推进」的实例才需要；
   * 站桩类行为（idle）不推进任何状态，跳过它们可显著降低大舰队的空转开销。
   */
  private needsTick(instance: BotInstance): boolean {
    if (instance.scenarioRunner) return true
    if (instance.status !== 'connected') return false
    const behavior = instance.behavior
    if (!behavior) return false
    // 站桩行为无需周期推进：其 tick 不做任何事，await 只为让出事件循环。
    // 复用 PHYSICS_FREE_BEHAVIORS（同一组「不让 Bot 自行移动」的行为）。
    return !PHYSICS_FREE_BEHAVIORS.has(behavior.name)
  }

  /** 返回当前全部 Bot 的完整运行快照。 */
  snapshots(): BotStateSnapshot[] {
    return [...this.bots.entries()]
      .sort(([left], [right]) => left.localeCompare(right))
      .map(([botId, instance]) => this.snapshot(botId, instance))
  }

  /** 切换旧单 Bot 行为。 */
  setBehavior(botId: string, behaviorType: string, target?: string, config?: unknown): 'changed' | 'missing' | 'fleet_managed' {
    const instance = this.bots.get(botId)
    if (!instance) return 'missing'
    if (instance.fleetManaged && hasScenario(instance.config.scenario)) return 'fleet_managed'
    instance.behavior?.stop()
    const next = this.createBehavior(botId, behaviorType, config ?? target)
    if (instance.mcBot) next.setMcBot(instance.mcBot as never)
    next.start()
    instance.behavior = next
    return 'changed'
  }

  private rejectScenarioScript(command: { botIds?: string[] }): boolean {
    const blocked = command.botIds?.find((botId) => {
      const instance = this.bots.get(botId)
      return instance?.fleetManaged === true && hasScenario(instance.config.scenario)
    })
    if (!blocked) return false
    this.sendEvent({
      evt: 'bot-error', botId: blocked, errorCode: 'fleet_managed',
      error: 'Fleet 场景 Bot 不接受旧 run-script，请使用 Scenario 动作入口',
    })
    return true
  }

  /** 仅通过 mcBot.chat 发送聊天，不驱动或修改 ScenarioRunner。 */
  sendBotCommand(botId: string, command: string): 'sent' | 'missing' | 'disconnected' {
    const instance = this.bots.get(botId)
    if (!instance) return 'missing'
    if (!instance.mcBot) return 'disconnected'
    instance.mcBot.chat(command)
    return 'sent'
  }

  /** 获取脚本执行所需的 Mineflayer Bot。 */
  getBot(botId: string): McBotLike | null {
    return this.bots.get(botId)?.mcBot ?? null
  }

/** 通过 Bot UUID 查找 Mineflayer 实例（命令编排使用）。 */
  getBotByUuid(botUuid: string): McBotLike | null {
    for (const instance of this.bots.values()) {
      if (instance.config.id === botUuid || instance.config.id.toLowerCase() === botUuid.toLowerCase()) {
        return instance.mcBot ?? null
      }
    }
    return null
  }

  /** 停止全部连接并取消尚未触发的连接/重连定时器。 */

  shutdown(): void {
    this.stopped = true
    this.connectWaiters.length = 0
    for (const [botId, instance] of [...this.bots]) {
      this.disposeInstance(botId, instance, 'Bot Worker 关闭')
    }
    this.connectingSlots = 0
    this.stopTickLoop()
    this.idempotencyCache.clear()
  }

  /** 测试/诊断：当前 connecting 信号量占用与上限。 */
  connectSemaphore(): { used: number; max: number; waiting: number } {
    return {
      used: this.connectingSlots,
      max: this.maxConcurrentConnecting,
      waiting: this.connectWaiters.length,
    }
  }

  private createBots(command: CreateBotsCommand): void {
    if (command.idempotencyKey) {
      const replayed = this.replayBatch(command)
      if (replayed) return
    }

    const fleetManaged = isFleetCreateCommand(command)
    const results = command.bots.length > MAX_BATCH_SIZE
      ? command.bots.map((config) => this.rejected(config.id, 'batch_limit_exceeded', '单批最多 50 个 Bot'))
      : command.bots.map((config) => this.admit(config, fleetManaged))

    if (command.requestId) {
      this.sendBatchResult(command, results)
    } else if (results.some((item) => !item.accepted)) {
      const conflict = results.find((item) => item.errorCode === 'fleet_managed')
      this.sendEvent({ evt: 'bot-error', error: conflict?.error ?? '部分 Bot 未通过准入，请检查容量或批量大小' })
    }
    if (command.idempotencyKey && results.every(isStableBatchResult)) {
      this.rememberBatch(command, results)
    }
  }

  private replayBatch(command: CreateBotsCommand): boolean {
    this.pruneIdempotencyCache()
    const cached = this.idempotencyCache.get(command.idempotencyKey ?? '')
    if (!cached) return false
    if (cached.fingerprint !== batchFingerprint(command)) {
      const results = command.bots.map((config) => this.rejected(
        config.id,
        'idempotency_conflict',
        '相同 idempotencyKey 对应不同载荷',
        'conflict'
      ))
      this.sendBatchResult(command, results)
      return true
    }
    this.sendEvent({
      evt: 'batch-result',
      requestId: command.requestId,
      batchId: cached.batchId,
      idempotencyKey: cached.idempotencyKey,
      results: cached.results.map((item) => ({ ...item })),
    })
    return true
  }

  private rememberBatch(command: CreateBotsCommand, results: BotItemResult[]): void {
    const key = command.idempotencyKey
    if (!key) return
    this.pruneIdempotencyCache()
    while (this.idempotencyCache.size >= this.idempotencyCacheSize) {
      const oldest = this.idempotencyCache.keys().next().value as string | undefined
      if (oldest === undefined) break
      this.idempotencyCache.delete(oldest)
    }
    this.idempotencyCache.set(key, {
      fingerprint: batchFingerprint(command),
      expiresAt: this.now() + this.idempotencyTtlMs,
      batchId: command.batchId,
      idempotencyKey: key,
      results: results.map((item) => ({ ...item })),
    })
  }

  private pruneIdempotencyCache(): void {
    const now = this.now()
    for (const [key, entry] of this.idempotencyCache) {
      if (entry.expiresAt <= now) this.idempotencyCache.delete(key)
    }
  }

  private admit(config: BotConfig, fleetManaged: boolean): BotItemResult {
    const existing = this.bots.get(config.id)
    if (existing) {
      if (!fleetManaged && existing.fleetManaged) {
        return this.rejected(config.id, 'fleet_managed', 'Bot 由 Fleet 管理，请使用 Fleet RPC 操作', 'conflict')
      }
      const decision = this.generationDecision(existing.config, config)
      if (decision) return decision
    }
    if (!existing && this.bots.size >= this.maxBots) {
      return this.rejected(config.id, 'capacity_insufficient', 'Bot Worker 容量不足', 'capacity_insufficient')
    }
    if (existing) this.disposeInstance(config.id, existing, 'Bot assignment 已替换')
    try {
      this.installInstance(config, fleetManaged)
      return { botId: config.id, accepted: true, skipped: false, status: 'accepted' }
    } catch (error) {
      return this.rejected(config.id, 'ephemeral_unavailable', String(error), 'ephemeral_unavailable')
    }
  }

  private generationDecision(current: BotConfig, incoming: BotConfig): BotItemResult | null {
    if (current.generation === undefined || incoming.generation === undefined) return null
    if (incoming.generation < current.generation) {
      return this.rejected(incoming.id, 'stale_generation', 'Bot generation 已过期', 'stale')
    }
    if (incoming.generation > current.generation) return null
    if (incoming.configHash === current.configHash) {
      return { botId: incoming.id, accepted: true, skipped: true, status: 'accepted' }
    }
    return this.rejected(
      incoming.id,
      'config_hash_conflict',
      '相同 generation 的 configHash 不一致',
      'conflict'
    )
  }

  private installInstance(config: BotConfig, fleetManaged: boolean): void {
    const scenarioState = hasScenario(config.scenario) ? createScenarioCapabilityState(this.now) : null
    const behavior = scenarioState ? null : this.createBehavior(
      config.id,
      config.behavior || 'idle',
      config.behaviorConfig
    )
    behavior?.start()
    const instance: BotInstance = {
      config, fleetManaged, desiredRunning: true, behavior, scenarioRunner: null, scenarioState,
      status: 'connecting', mcBot: null, connectTimer: null, reconnectTimer: null,
      reconnectCount: 0, consecutiveFailures: 0, terminalStop: false, holdingConnectSlot: false, eventCleanup: null,
    }
    if (scenarioState) instance.scenarioRunner = this.createScenarioRunner(config, scenarioState, instance)
    this.bots.set(config.id, instance)
    this.ensureTickLoop()
    this.emitBotState(config.id, instance)
    if (instance.scenarioRunner) {
      void instance.scenarioRunner.start().catch((error) => this.sendEvent({ evt: 'bot-error', botId: config.id, error: String(error) }))
    }
    const connectAt = config.connectNotBeforeUnixMs ?? config.connectNotBefore ?? this.now()
    this.scheduleConnection(config.id, instance, connectAt)
  }

  private scheduleConnection(botId: string, instance: BotInstance, connectAt: number): void {
    const remaining = connectAt - this.now()
    if (remaining <= 0) {
      this.tryAcquireConnectAndSpawn(botId, instance)
      return
    }
    const delay = Math.min(remaining, 2_147_483_647)
    instance.connectTimer = this.schedule(() => {
      instance.connectTimer = null
      if (this.stopped || this.bots.get(botId) !== instance || !instance.desiredRunning) return
      this.scheduleConnection(botId, instance, connectAt)
    }, delay)
  }

  /** 进程级 semaphore：限制同时 connecting，默认 min(10, maxBots/5)。 */
  private tryAcquireConnectAndSpawn(botId: string, instance: BotInstance): void {
    if (this.stopped || this.bots.get(botId) !== instance || !instance.desiredRunning) return
    if (instance.mcBot || instance.status === 'connected') return
    if (instance.holdingConnectSlot) {
      this.connectBot(botId, instance)
      return
    }
    if (this.connectingSlots >= this.maxConcurrentConnecting) {
      if (!this.connectWaiters.includes(botId)) this.connectWaiters.push(botId)
      return
    }
    this.connectingSlots++
    instance.holdingConnectSlot = true
    instance.status = 'connecting'
    this.emitBotState(botId, instance)
    this.connectBot(botId, instance)
  }

  private releaseConnectSlot(instance: BotInstance): void {
    if (!instance.holdingConnectSlot) return
    instance.holdingConnectSlot = false
    this.connectingSlots = Math.max(0, this.connectingSlots - 1)
    this.drainConnectWaiters()
  }

  private drainConnectWaiters(): void {
    while (this.connectingSlots < this.maxConcurrentConnecting && this.connectWaiters.length > 0) {
      const botId = this.connectWaiters.shift()
      if (!botId) break
      const instance = this.bots.get(botId)
      if (!instance || !instance.desiredRunning || instance.mcBot || instance.status === 'connected') continue
      this.tryAcquireConnectAndSpawn(botId, instance)
    }
  }

  private removeConnectWaiter(botId: string): void {
    const index = this.connectWaiters.indexOf(botId)
    if (index >= 0) this.connectWaiters.splice(index, 1)
  }

  private connectBot(botId: string, instance: BotInstance): void {
    try {
      const config = instance.config
      const mcBot = this.createBot({
        host: config.host,
        port: config.port || 25565,
        username: config.username || `Bot_${botId.slice(0, 6)}`,
        version: config.version,
        auth: config.auth,
        hideErrors: true,
        // 大舰队常驻场景关闭客户端物理：Mineflayer 为每个 Bot 起一个 50ms 物理
        // timer，数百 Bot 会打爆单线程事件循环，keepalive 滞后后服务器集体判
        // Timed out 踢人。仅 idle/custom 等不依赖本地碰撞的行为可关闭；需要自行
        // 走路（follow/patrol/guard）的行为保持开启，否则 Bot 无法移动。
        physicsEnabled: resolvePhysicsEnabled(config),
        // 视距越小，服务端下发的区块数据越少（压测 Bot 不看世界）。
        viewDistance: config.viewDistance ?? DEFAULT_VIEW_DISTANCE,
          // 裁剪只服务于真实玩法的内建插件，降低每 Bot 收包监听与状态机开销。
          plugins: resolvePluginOptions(),
          // 经 BungeeCord 代理接入时由 handler 的 createBotWithBungee 消费：
          // 它据此在握手前写入 ip_forward 转发数据。直连场景为 undefined，行为不变。
          bungee: config.bungee,
        })
      if (this.bots.get(botId) !== instance || !instance.desiredRunning) {
        try { mcBot.quit() } catch { /* 已取消 */ }
        this.releaseConnectSlot(instance)
        return
      }
      instance.mcBot = mcBot
      // createBot 返回即表示登录已发起：释放信号量允许下一批，避免卡在 await spawn。
      this.releaseConnectSlot(instance)
      if (instance.scenarioState) {
        instance.scenarioState.mcBot = mcBot
        instance.scenarioState.pathfinderInit = null
        instance.scenarioState.pathfinderGoals = null
      }
      instance.behavior?.setMcBot(mcBot as never)
      this.bindBotEvents(botId, instance, mcBot)
    } catch (error) {
      this.releaseConnectSlot(instance)
      instance.status = 'error'
      this.emitBotState(botId, instance, { lastError: String(error), errorCode: 'connect_failed' })
      this.sendEvent({ evt: 'bot-error', botId, error: String(error) })
      this.scheduleReconnect(botId, instance, 'connect_failed')
    }
  }

  private bindBotEvents(botId: string, instance: BotInstance, mcBot: McBotLike): void {
    const listeners: Array<{ event: string; listener: (...args: never[]) => void }> = []
    const bind = (event: string, listener: (...args: never[]) => void): void => {
      mcBot.on(event, listener)
      listeners.push({ event, listener })
    }
    instance.eventCleanup = () => {
      for (const item of listeners) {
        if (mcBot.off) mcBot.off(item.event, item.listener)
        else mcBot.removeListener?.(item.event, item.listener)
      }
      listeners.length = 0
      instance.eventCleanup = null
    }
    bind('spawn', (() => {
      if (this.bots.get(botId) !== instance) return
      instance.status = 'connected'
      // 成功 spawn 清连续失败计数，累计 reconnectCount 保留。
      instance.consecutiveFailures = 0
      if (instance.scenarioState) {
        instance.scenarioState.spawned = true
        instance.scenarioState.dead = false
        instance.scenarioState.spawnEventSeq++
        instance.scenarioState.endReason = undefined
      }
      this.emitBotState(botId, instance)
      this.sendEvent({ evt: 'bot-event', botId, type: 'spawn', data: {} })
      if (instance.scenarioRunner) void instance.scenarioRunner.tick(this.now())
    }) as (...args: never[]) => void)
    bind('death', (() => {
      if (this.bots.get(botId) !== instance || !instance.scenarioState) return
      instance.scenarioState.dead = true
      instance.scenarioState.spawned = false
    }) as (...args: never[]) => void)
    bind('goal_reached', (() => {
      if (this.bots.get(botId) !== instance || !instance.scenarioState) return
      instance.scenarioState.pathfinderEvents.goalReached++
      if (instance.scenarioRunner) void instance.scenarioRunner.tick(this.now())
    }) as (...args: never[]) => void)
    bind('path_update', ((result: { status?: string }) => {
      if (this.bots.get(botId) !== instance || !instance.scenarioState) return
      if (result?.status !== 'noPath' && result?.status !== 'timeout') return
      instance.scenarioState.pathfinderEvents.pathFailed++
      if (instance.scenarioRunner) void instance.scenarioRunner.tick(this.now())
    }) as (...args: never[]) => void)
    bind('chat', ((username: string, message: string) => {
      if (username === mcBot.username || this.bots.get(botId) !== instance) return
      this.sendEvent({ evt: 'bot-event', botId, type: 'chat', data: { username, message } })
    }) as (...args: never[]) => void)
    bind('kicked', ((rawReason: unknown) => {
      if (this.bots.get(botId) !== instance) return
      const reason = normalizeKickReason(rawReason)
      // end/error 先至并已判终态时，迟到的 kicked 不得覆盖终态状态；踢出事件仍上报供审计。
      if (instance.terminalStop) {
        this.sendEvent({ evt: 'bot-event', botId, type: 'kicked', data: { reason } })
        return
      }
      instance.status = 'disconnected'
      if (instance.scenarioState) instance.scenarioState.endReason = `kicked: ${reason}`
      this.emitBotState(botId, instance)
      this.sendEvent({ evt: 'bot-event', botId, type: 'kicked', data: { reason } })
      // 携带归一化踢出文案：重连决策需要识别「同名会话顶号」直接放弃重连。
      this.releaseDisconnectedResources(botId, instance, mcBot, 'kicked', reason)
    }) as (...args: never[]) => void)
    bind('error', ((error: Error) => {
      if (this.bots.get(botId) !== instance) return
      // 终态判决已下达后，迟到的 error 不得覆盖终态状态（如 scenario_completed）。
      if (instance.terminalStop) return
      instance.status = 'error'
      this.emitBotState(botId, instance, { lastError: error.message, errorCode: 'connection_error' })
      this.sendEvent({ evt: 'bot-error', botId, error: error.message })
      // error 后通常会 end；若仅 error 无 end，也触发重连路径。
      if (instance.mcBot === mcBot) {
        this.releaseDisconnectedResources(botId, instance, mcBot, 'error')
      }
    }) as (...args: never[]) => void)
    bind('end', (() => {
      if (this.bots.get(botId) !== instance) return
      // kicked → end 常成对触发：若 kicked 已把实例判为终态（terminalStop），
      // end 不得再用裸 disconnected 覆盖终态状态与错误码。
      if (instance.terminalStop) return
      instance.status = 'disconnected'
      if (instance.scenarioState) instance.scenarioState.endReason = 'end'
      this.emitBotState(botId, instance)
      this.releaseDisconnectedResources(botId, instance, mcBot, 'end')
    }) as (...args: never[]) => void)
  }

  private releaseDisconnectedResources(
    botId: string,
    instance: BotInstance,
    mcBot: McBotLike,
    reason: string,
    kickDetail?: string
  ): void {
    if (this.bots.get(botId) !== instance || instance.mcBot !== mcBot) return
    instance.eventCleanup?.()
    instance.eventCleanup = null
    instance.scenarioState?.capabilities.clearPathfinderGoal()
    const runner = instance.scenarioRunner
    // 方案 A 关键时序：必须在 connectionEnded/dispose 之前捕获 runner 的终态。
    // connectionEnded 会把「进行中」的 runner 取消成终态（wait_spawn 有容忍除外），
    // 之后再读 isTerminal 会把「被踢的进行中 Scenario」误判为「已自然终态的 Scenario」，
    // 从而错误地跳过意外掉线本应进行的自动重连。
    const scenarioTerminalBeforeDisconnect = runner?.isTerminal === true
    const scenarioOutcome = runner?.terminalOutcome
    instance.scenarioRunner = null
    instance.mcBot = null
    this.releaseConnectSlot(instance)
    if (instance.scenarioState) {
      instance.scenarioState.mcBot = null
      instance.scenarioState.pathfinderInit = null
      instance.scenarioState.pathfinderGoals = null
      // 根因修复：连接周期结束必须把 spawned/dead 复位。否则重连后重建的 runner
      // 会看到跨连接残留的 spawned=true，wait_spawn 被瞬间跳过、send_command 在
      // 新连接尚未进入 PLAY 状态时就执行 chat，撞上 client.chat 未赋值的时序窗。
      // 对终态（terminalStop）实例无副作用：它们本就留表不重连，spawned 不再被读取。
      instance.scenarioState.spawned = false
      instance.scenarioState.dead = false
    }
    if (runner) {
      void runner.connectionEnded(reason, this.now())
        .then(() => runner.dispose())
        .catch((error) => this.sendEvent({ evt: 'bot-error', botId, error: String(error) }))
    } else {
      this.releaseBehavior(instance)
    }
    // 方案 A：断开前 Scenario 已自然终态（全部步骤完成或失败/超时耗尽）——不再自动重连。
    // 压测语义下终态即结束，重试是 CP retry-failed 的显式职责；worker 擅自重连会让
    // Scenario 从头重跑（resumeStepId worker 侧不推进）、Bot 重新进房战斗，叠加确定性
    // 用户名顶号形成无限重连循环。实例保留在 bots 表中持续上报快照，CP 侧 refill/
    // reconcile/僵尸回收均以「Worker 实存中存在」为不干预依据，因此不会被当缺口复活。
    if (scenarioTerminalBeforeDisconnect) {
      const succeeded = scenarioOutcome === 'succeeded'
      this.markTerminalStop(botId, instance, {
        status: succeeded ? 'disconnected' : 'error',
        errorCode: succeeded ? 'scenario_completed' : 'scenario_failed',
        lastError: succeeded ? undefined : `Scenario 已终态（${scenarioOutcome ?? 'unknown'}），不再自动重连`,
      })
      return
    }
    // 非人工 stop 且 desired running：指数退避自动重连。
    this.scheduleReconnect(botId, instance, reason, kickDetail)
  }

  /**
   * 把实例置为终态停机：取消任何 pending 连接/重连，状态上报后保留在 bots 表中。
   *
   * 不删除实例是刻意的——CP refill 的缺口判定以「Worker 实存快照中是否存在该 Bot」
   * 为准（不看快照内 status），删除实例会让 CP 把它当缺口重新武装复活。
   */
  private markTerminalStop(
    botId: string,
    instance: BotInstance,
    overrides: { status: string; errorCode: string; lastError?: string }
  ): void {
    instance.terminalStop = true
    instance.terminalErrorCode = overrides.errorCode
    instance.terminalError = overrides.lastError
    this.cancelReconnect(instance, botId)
    instance.status = overrides.status
    this.emitBotState(botId, instance, { lastError: overrides.lastError, errorCode: overrides.errorCode })
    this.sendEvent({
      evt: 'bot-event', botId, type: 'terminal-stop',
      data: { errorCode: overrides.errorCode, reason: overrides.lastError ?? overrides.errorCode },
    })
  }

  /**
   * ReconnectController：kicked/end/error 且 desiredRunning 时调度重连。
   * delay = min(base*2^attempt, max) + jitter；≥10 次后固定 max delay。
   *
   * 三条放弃路径（方案 A/C）：
   *  - terminalStop 已置位（Scenario 终态/上限/顶号已判决）：任何调用路径都不再放行；
   *  - reconnectCount 累计达到硬上限：顶号乒乓下 consecutiveFailures 会被成功 spawn
   *    反复清零，纯退避永不饱和，必须看只增不清的 reconnectCount；
   *  - 踢出文案含「logged in from another location / duplicate」：同名会话仍在线，
   *    继续重连只会反向顶号，直接判终态。
   */
  private scheduleReconnect(botId: string, instance: BotInstance, reason: string, kickDetail?: string): void {
    if (this.stopped || !instance.desiredRunning || this.bots.get(botId) !== instance) return
    if (instance.terminalStop) return
    if (instance.reconnectTimer !== null || instance.connectTimer !== null) return
    if (instance.mcBot) return
    if (reason === 'kicked' && kickDetail !== undefined && DUPLICATE_LOGIN_KICK_PATTERN.test(kickDetail)) {
      this.markTerminalStop(botId, instance, {
        status: 'error',
        errorCode: 'duplicate_login',
        lastError: `检测到同名会话在线（${kickDetail}），放弃自动重连`,
      })
      return
    }
    if (instance.reconnectCount + 1 > this.reconnectHardLimit) {
      this.markTerminalStop(botId, instance, {
        status: 'error',
        errorCode: 'reconnect_exhausted',
        lastError: `自动重连次数达到上限 ${this.reconnectHardLimit}，放弃重连`,
      })
      return
    }
    instance.consecutiveFailures++
    instance.reconnectCount++
    const delay = this.reconnectDelayMs(instance.consecutiveFailures)
    instance.status = 'disconnected'
    this.emitBotState(botId, instance, {
      lastError: `重连排队: ${reason}`,
      errorCode: 'reconnecting',
    })
    instance.reconnectTimer = this.schedule(() => {
      instance.reconnectTimer = null
      if (this.stopped || this.bots.get(botId) !== instance || !instance.desiredRunning) return
      if (instance.terminalStop) return
      this.resumeAfterReconnect(botId, instance)
    }, delay)
  }

  private reconnectDelayMs(consecutiveFailures: number): number {
    const attempt = Math.max(0, consecutiveFailures - 1)
    const base = consecutiveFailures >= RECONNECT_DEGRADED_ATTEMPTS
      ? RECONNECT_MAX_MS
      : Math.min(RECONNECT_BASE_MS * (2 ** attempt), RECONNECT_MAX_MS)
    const jitter = base * RECONNECT_JITTER_RATIO * this.random()
    return Math.floor(base + jitter)
  }

  /** 重连前按 resumeStepId 重建 ScenarioRunner，再走连接 semaphore。 */
  private resumeAfterReconnect(botId: string, instance: BotInstance): void {
    if (hasScenario(instance.config.scenario) && !instance.scenarioRunner) {
      const state = instance.scenarioState ?? createScenarioCapabilityState(this.now)
      instance.scenarioState = state
      // endReason 是「上一连接周期」的结束原因，对新 runner 而言是残留：
      // 若不清零，重跑 wait_spawn 的 start 会把上一周期的 end/kicked 误读成
      // 本周期 spawn 失败的证据（CONNECT_ENDED），在新连接还没来得及 spawn 时
      // 就把 Scenario 判死。spawned 已在掉线时复位，这里同步清掉 endReason——
      // 新连接周期结束后事件处理器会重新写入本周期的值。
      state.endReason = undefined
      // CP 下发的 resumeStepId 优先；否则沿用 config 内既有值。
      instance.scenarioRunner = this.createScenarioRunner(instance.config, state, instance)
      void instance.scenarioRunner.start().catch((error) => {
        this.sendEvent({ evt: 'bot-error', botId, error: String(error) })
      })
    }
    instance.status = 'connecting'
    this.emitBotState(botId, instance)
    this.tryAcquireConnectAndSpawn(botId, instance)
  }

  private cancelReconnect(instance: BotInstance, botId: string): void {
    if (instance.reconnectTimer !== null) {
      this.cancelSchedule(instance.reconnectTimer)
      instance.reconnectTimer = null
    }
    this.removeConnectWaiter(botId)
    this.releaseConnectSlot(instance)
  }

  private async tickInstance(botId: string, instance: BotInstance, now: number): Promise<void> {
    if (this.bots.get(botId) !== instance) return
    if (instance.scenarioRunner) {
      await instance.scenarioRunner.tick(now)
      return
    }
    if (instance.status !== 'connected') return
    try {
      await instance.behavior?.tick()
    } catch (error) {
      this.sendEvent({ evt: 'bot-error', botId, error: String(error) })
    }
  }

  private createScenarioRunner(
    config: BotConfig,
    state: ScenarioCapabilityState,
    instance: BotInstance
  ): ScenarioRunner {
    return new ScenarioRunner({
      botId: config.id, botName: config.name || config.id, username: config.username || config.name || config.id,
      runId: config.sessionId ?? '', generation: config.generation ?? 0, cohortKey: config.cohortKey ?? '',
      scenario: config.scenario, resumeStepId: config.resumeStepId,
      correlationSeed: config.correlationSeed, capabilities: state.capabilities,
      actionFactory: (step) => step.type === 'legacy_behavior'
        ? createLegacyBehaviorAction(
          step,
          () => this.activateLegacyBehavior(config.id, step, instance),
          (behavior) => { if (instance.behavior === behavior) instance.behavior = null },
        )
        : createScenarioAction(step),
      emitActionEvent: (action) => this.emitActionEvent(action),
    })
  }

  private activateLegacyBehavior(botId: string, step: ScenarioStep, instance: BotInstance): Behavior {
    const spec = legacyBehaviorSpec(step)
    const behavior = this.createBehavior(botId, spec.behavior, spec.config ?? spec.target)
    if (instance.mcBot) behavior.setMcBot(instance.mcBot as never)
    instance.behavior = behavior
    return behavior
  }


  private ensureTickLoop(): void {
    if (this.tickTimer !== null || this.stopped) return
    this.tickTimer = this.scheduleTick(() => { void this.tick(this.now()) }, 250)
    ;(this.tickTimer as { unref?: () => void }).unref?.()
  }

  private stopTickLoop(): void {
    if (this.tickTimer === null) return
    this.cancelTick(this.tickTimer)
    this.tickTimer = null
  }

  private stopBots(command: StopBotsCommand): void {
    const results = command.botIds.map((botId) => this.stopBot(botId, command))
    if (command.requestId) {
      this.sendEvent({ evt: 'batch-result', requestId: command.requestId, results })
    } else {
      const conflict = results.find((item) => item.errorCode === 'fleet_managed')
      if (conflict) this.sendEvent({ evt: 'bot-error', botId: conflict.botId, error: conflict.error })
    }
  }

  private stopBot(botId: string, command: StopBotsCommand): BotItemResult {
    const instance = this.bots.get(botId)
    if (!instance) {
      this.emitMissingState(botId)
      return { botId, accepted: true, skipped: true, status: 'accepted', errorCode: 'already_stopped' }
    }
    const incompleteFleetEnvelope = !command.requestId || command.generation === undefined
    if (incompleteFleetEnvelope && instance.fleetManaged) {
      return this.rejected(botId, 'fleet_managed', 'Bot 由 Fleet 管理，请使用 Fleet RPC 操作', 'conflict')
    }
    if (this.isStaleStop(instance.config, command.generation)) {
      return this.rejected(botId, 'stale_generation', '停止 generation 已过期', 'stale')
    }
    // 人工 stop：先清 desired，取消 pending reconnect，禁止复活。
    instance.desiredRunning = false
    this.cancelReconnect(instance, botId)
    this.stopInstanceResources(instance, command.reason ?? 'Bot 已停止')
    instance.status = 'stopped'
    this.emitBotState(botId, instance)
    this.bots.delete(botId)
    if (this.bots.size === 0) this.stopTickLoop()
    this.onBotStopped?.({
      botId,
      generation: command.generation,
      reason: sanitizeStopReason(command.reason),
    })
    return { botId, accepted: true, skipped: false, status: 'accepted' }
  }

  private isStaleStop(config: BotConfig, generation?: number): boolean {
    return generation !== undefined
      && config.generation !== undefined
      && config.generation > generation
  }

  private signalActions(requestId: string, signals: ActionSignal[]): void {
    if (signals.length > MAX_SIGNAL_BATCH_SIZE) {
      const signalResults = signals.map((signal) => this.rejectedSignal(
        signal.signalId, 'batch_limit_exceeded', '单批最多 100 条动作信号'
      ))
      this.sendEvent({ evt: 'signal-result', requestId, signalResults })
      return
    }
    const results = signals.map((signal) => this.routeSignal(signal))
    if (results.some(isSignalPromise)) {
      void Promise.all(results).then((signalResults) => {
        this.sendEvent({ evt: 'signal-result', requestId, signalResults })
      })
      return
    }
    this.sendEvent({ evt: 'signal-result', requestId, signalResults: results })
  }

  private routeSignal(signal: ActionSignal): SignalItemResult | Promise<SignalItemResult> {
    const instance = this.bots.get(signal.botId)
    if (!instance) return this.rejectedSignal(signal.signalId, 'ephemeral_unavailable', 'Bot 不存在')
    if (instance.scenarioRunner) return instance.scenarioRunner.signal(signal)
    if (signal.generation !== 0 && instance.config.generation !== undefined && signal.generation !== instance.config.generation) {
      return this.rejectedSignal(signal.signalId, 'generation_conflict', 'Bot generation 不匹配', 'conflict')
    }
    return this.signalRouter?.(signal, instance.config) ?? {
      signalId: signal.signalId, accepted: true, skipped: false, status: 'accepted',
    }
  }

  private disposeInstance(botId: string, instance: BotInstance, reason: string): void {
    instance.desiredRunning = false
    this.cancelReconnect(instance, botId)
    this.stopInstanceResources(instance, reason)
    this.bots.delete(botId)
    if (this.bots.size === 0) this.stopTickLoop()
  }

  private stopInstanceResources(instance: BotInstance, reason: string): void {
    if (instance.connectTimer !== null) {
      this.cancelSchedule(instance.connectTimer)
      instance.connectTimer = null
    }
    if (instance.reconnectTimer !== null) {
      this.cancelSchedule(instance.reconnectTimer)
      instance.reconnectTimer = null
    }
    this.releaseConnectSlot(instance)
    instance.eventCleanup?.()
    instance.eventCleanup = null
    const runner = instance.scenarioRunner
    instance.scenarioRunner = null
    if (runner) {
      instance.scenarioState?.capabilities.clearPathfinderGoal()
      void runner.cancel(reason).then(() => runner.dispose())
    } else {
      this.releaseBehavior(instance)
    }
    if (!instance.mcBot) return
    try {
      instance.mcBot.quit()
    } catch {
      // 连接已经关闭时 quit 可能抛错，清理仍需继续。
    }
    instance.mcBot = null
    if (instance.scenarioState) instance.scenarioState.mcBot = null
  }

  private releaseBehavior(instance: BotInstance): void {
    const behavior = instance.behavior
    instance.behavior = null
    if (!behavior) return
    if (behavior.releaseMcBot) behavior.releaseMcBot()
    else behavior.stop()
  }

  private snapshot(botId: string, instance: BotInstance): BotStateSnapshot {
    const snapshot: BotStateSnapshot = {
      id: botId,
      status: instance.status,
      name: instance.config.name,
      behavior: instance.behavior?.name ?? (instance.scenarioRunner ? 'scenario_v2' : instance.config.behavior || 'idle'),
      sessionId: instance.config.sessionId,
      generation: instance.config.generation,
      configHash: instance.config.configHash,
      workerEpoch: this.workerEpoch,
      workerEpochGeneration: this.workerEpochGeneration,
      eventSeq: ++this.eventSeq,
      currentStepId: instance.scenarioRunner?.currentStepId ?? instance.config.resumeStepId,
      reconnectCount: instance.reconnectCount,
      observedAt: this.now(),
    }
    // 终态实例随每次快照携带稳定错误码：CP retry-failed 的 errorCodes 筛选匹配 last_error，
    // 若只在置终态当次事件携带，后续周期快照会把它清空，导致按错误码重试失配。
    if (instance.terminalStop) {
      snapshot.errorCode = instance.terminalErrorCode
      snapshot.lastError = instance.terminalError
    }
    if (instance.mcBot && instance.status === 'connected') {
      snapshot.health = instance.mcBot.health
      snapshot.food = instance.mcBot.food
      const position = instance.mcBot.entity?.position
      if (position) snapshot.position = { x: position.x, y: position.y, z: position.z }
    }
    return snapshot
  }

  private emitBotState(
    botId: string,
    instance: BotInstance,
    overrides: Partial<BotStateSnapshot> = {}
  ): void {
    this.sendEvent({
      evt: 'bot-state',
      bots: [{ ...this.snapshot(botId, instance), ...overrides }],
    })
  }

  private emitMissingState(botId: string): void {
    this.sendEvent({
      evt: 'bot-state',
      bots: [{
        id: botId,
        status: 'not_found',
        workerEpoch: this.workerEpoch,
        workerEpochGeneration: this.workerEpochGeneration,
        eventSeq: ++this.eventSeq,
        reconnectCount: 0,
        observedAt: this.now(),
      }],
    })
  }

  private sendBatchResult(command: CreateBotsCommand, results: BotItemResult[]): void {
    this.sendEvent({
      evt: 'batch-result',
      requestId: command.requestId,
      batchId: command.batchId,
      idempotencyKey: command.idempotencyKey,
      results,
    })
  }

  private rejected(
    botId: string,
    errorCode: string,
    error: string,
    status = errorCode
  ): BotItemResult {
    return { botId, accepted: false, skipped: true, status, errorCode, error }
  }

  private rejectedSignal(
    signalId: string,
    errorCode: string,
    error: string,
    status = errorCode
  ): SignalItemResult {
    return { signalId, accepted: false, skipped: true, status, errorCode, error }
  }
}

interface LegacyBehaviorSpec {
  behavior: string
  target?: string
  config?: unknown
}

function legacyBehaviorSpec(step: ScenarioStep): LegacyBehaviorSpec {
  const behavior = typeof step.behavior === 'string' ? step.behavior : 'idle'
  const target = typeof step.target === 'string' ? step.target : undefined
  const config = behavior === 'custom' && isRecord(step.step) ? { steps: [step.step] } : undefined
  return { behavior, target, config }
}

function createLegacyBehaviorAction(
  step: ScenarioStep,
  create: () => Behavior,
  release: (behavior: Behavior) => void
): ScenarioAction {
  let behavior: Behavior | null = null
  const dispose = (): void => {
    const current = behavior
    behavior = null
    if (!current) return
    if (current.releaseMcBot) current.releaseMcBot()
    else current.stop()
    release(current)
  }
  return {
    async start() {
      behavior = create()
      behavior.start()
      return { state: 'running' }
    },
    async tick(context, now) {
      if (!behavior) return { state: 'failed', errorCode: 'ACTION_INTERNAL_ERROR', message: 'legacy behavior 尚未启动' }
      await behavior.tick()
      const durationMs = typeof step.durationMs === 'number' ? step.durationMs : 0
      return now - context.startedAt >= durationMs
        ? { state: 'succeeded', result: { behavior: behavior.name } }
        : { state: 'running' }
    },
    async cancel() { dispose() },
    async dispose() { dispose() },
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function hasScenario(value: unknown): boolean {
  if (value === undefined || value === null) return false
  if (typeof value === 'string') return value.trim() !== ''
  return true
}

function createScenarioCapabilityState(now: () => number): ScenarioCapabilityState {
  const state = {
    spawned: false, dead: false, spawnEventSeq: 0, endReason: undefined, mcBot: null,
    pathfinderEvents: { goalReached: 0, pathFailed: 0 }, pathfinderInit: null, pathfinderGoals: null,
  } as ScenarioCapabilityState
  state.capabilities = {
    now,
    isSpawned: () => state.spawned,
    connectionEndReason: () => state.endReason,
    getPosition: () => scenarioPosition(state.mcBot?.entity?.position),
    setPathfinderGoal: (goal) => setScenarioPathfinderGoal(state, goal.position, goal.radius),
    clearPathfinderGoal: () => state.mcBot?.pathfinder?.setGoal(null),
    pathfinderEvents: () => ({ ...state.pathfinderEvents }),
    entities: () => scenarioEntities(state.mcBot),
    attack: (entityId) => attackScenarioEntity(state.mcBot, entityId),
    isDead: () => state.dead,
    respawn: () => state.mcBot?.respawn?.(),
    spawnEventSeq: () => state.spawnEventSeq,
    chat: (message) => {
      if (!state.mcBot) throw new ChatNotReadyError('Bot 尚未连接，无法发送命令')
      // 防御纵深：除「当前连接周期已 spawn」外，还必须确认 protocol 层的 chat 函数
      // 已赋值——spawn 事件与 PLAY 状态就绪之间存在极小窗口，且跨连接残留的
      // spawned 一旦被复位逻辑漏过，这里仍是最后一道闸。未就绪抛 ChatNotReadyError
      // 而非让 mineflayer 抛裸 TypeError，便于 CP 按错误码归类为可重试时序错误。
      if (!state.spawned || typeof state.mcBot._client?.chat !== 'function') {
        throw new ChatNotReadyError('聊天通道尚未就绪（连接未进入 PLAY 状态），无法发送命令')
      }
      state.mcBot.chat(message)
    },
  }
  return state
}

async function setScenarioPathfinderGoal(
  state: ScenarioCapabilityState,
  position: { x: number; y: number; z: number },
  radius: number
): Promise<{ status: 'set' | 'unavailable' | 'failed'; message?: string }> {
  const ready = await ensureScenarioPathfinder(state)
  if (!ready || !state.mcBot?.pathfinder || !state.pathfinderGoals) return { status: 'unavailable' }
  try {
    state.mcBot.pathfinder.setGoal(new state.pathfinderGoals.GoalNear(position.x, position.y, position.z, radius))
    return { status: 'set' }
  } catch (error) {
    return { status: 'failed', message: String(error) }
  }
}

async function ensureScenarioPathfinder(state: ScenarioCapabilityState): Promise<boolean> {
  if (state.mcBot?.pathfinder && state.pathfinderGoals) return true
  state.pathfinderInit ??= initializeScenarioPathfinder(state)
  return state.pathfinderInit
}

async function initializeScenarioPathfinder(state: ScenarioCapabilityState): Promise<boolean> {
  const mcBot = state.mcBot
  if (!mcBot) return false
  try {
    const module = await import('mineflayer-pathfinder')
    const commonJS = module.default as typeof import('mineflayer-pathfinder')
    const plugin = module.pathfinder ?? commonJS.pathfinder
    if (!mcBot.pathfinder) mcBot.loadPlugin?.(plugin)
    state.pathfinderGoals = module.goals ?? commonJS.goals
    return Boolean(mcBot.pathfinder && state.pathfinderGoals)
  } catch {
    return false
  }
}

function scenarioEntities(mcBot: McBotLike | null): import('../scenario/types.js').ScenarioEntity[] {
  if (!mcBot?.entities) return []
  return Object.values(mcBot.entities).flatMap((entity) => {
    const position = scenarioPosition(entity.position)
    if (!position || entity.id === mcBot.entity?.id) return []
    const type = entity.name ?? entity.type
    return [{
      id: entity.id,
      kind: scenarioEntityKind(entity),
      type: type?.toLowerCase(),
      name: entity.username ?? entity.name,
      health: entity.health,
      dead: entity.isValid === false || (entity.health !== undefined && entity.health <= 0),
      position,
    }]
  })
}

function scenarioEntityKind(entity: McEntityLike): string | undefined {
  const kind = entity.kind?.toLowerCase()
  if (kind?.includes('hostile')) return 'hostile'
  if (kind?.includes('passive')) return 'passive'
  return entity.kind ?? entity.type
}

function attackScenarioEntity(mcBot: McBotLike | null, entityId: string | number): boolean {
  const entity = mcBot?.entities && Object.values(mcBot.entities).find((candidate) => String(candidate.id) === String(entityId))
  if (!mcBot?.attack || !entity) return false
  mcBot.attack(entity)
  return true
}

function scenarioPosition(value?: { x: number; y: number; z: number }): { x: number; y: number; z: number } | undefined {
  if (!value || !Number.isFinite(value.x) || !Number.isFinite(value.y) || !Number.isFinite(value.z)) return undefined
  return { x: value.x, y: value.y, z: value.z }
}

function isSignalPromise(value: SignalItemResult | Promise<SignalItemResult>): value is Promise<SignalItemResult> {
  return value instanceof Promise
}

function sanitizeStopReason(reason?: string): string | undefined {
  if (!reason) return reason
  return reason
    .replace(/\b(token|password|secret|authorization)\s*=\s*\S+/gi, '$1=[已脱敏]')
    .replace(/\bBearer\s+\S+/gi, 'Bearer [已脱敏]')
}

function isFleetCreateCommand(command: CreateBotsCommand): boolean {
  return Boolean(command.requestId && command.batchId && command.idempotencyKey)
}

function isStableBatchResult(result: BotItemResult): boolean {
  return result.status !== 'ephemeral_unavailable' && result.status !== 'capacity_insufficient'
}

function batchFingerprint(command: CreateBotsCommand): string {
  return stableStringify({ batchId: command.batchId, bots: command.bots })
}

function stableStringify(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(stableStringify).join(',')}]`
  if (value && typeof value === 'object') {
    const record = value as Record<string, unknown>
    return `{${Object.keys(record).sort().map((key) => `${JSON.stringify(key)}:${stableStringify(record[key])}`).join(',')}}`
  }
  return JSON.stringify(value)
}
