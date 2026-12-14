/** 
 * IPC 消息类型定义。
 * Bot Worker 通过 stdin/stdout JSON 行协议与 Worker Node 通信。
 */

import type { CustomBehaviorConfig } from '../behavior/custom.js'
import type { OrchestratedBehaviorConfig } from '../behavior/orchestrated.js'

/** 行为配置载荷。 */
export type BehaviorConfig = CustomBehaviorConfig | OrchestratedBehaviorConfig

/** Worker Node → Bot Worker 的命令。 */
export type IpcCommand =
  | CreateBotsCommand
  | StopBotsCommand
  | SignalActionsCommand
  | GetFleetSnapshotCommand
  | SetBehaviorCommand
  | SendBotCommand
  | RunScriptCommand
  | StopScriptCommand
  | CommandScheduleCommand
  | CommandScheduleReleaseCommand
  | CommandScheduleCancelCommand

/** 批量创建 Bot；requestId 缺省时兼容旧单 Bot 调用。 */
export interface CreateBotsCommand {
  cmd: 'create-bots'
  requestId?: string
  batchId?: string
  idempotencyKey?: string
  bots: BotConfig[]
}

/** 批量停止 Bot；generation/reason 由新 Fleet 调用携带。 */
export interface StopBotsCommand {
  cmd: 'stop-bots'
  requestId?: string
  botIds: string[]
  generation?: number
  reason?: string
}

/** 通用动作信号批量投递，具体场景语义由后续 FR 实现。 */
export interface SignalActionsCommand {
  cmd: 'signal-actions'
  requestId: string
  signals: ActionSignal[]
}

/** 请求当前 Bot Fleet 完整快照。 */
export interface GetFleetSnapshotCommand {
  cmd: 'get-fleet-snapshot'
  requestId: string
}

/** 切换行为模式命令。 */
export interface SetBehaviorCommand {
  cmd: 'set-behavior'
  botId: string
  behavior: string
  target?: string
  config?: BehaviorConfig
}

/** 向 Bot 发送命令。 */
export interface SendBotCommand {
  cmd: 'send-command'
  botId: string
  command: string
}

/** 执行脚本命令。 */
export interface RunScriptCommand {
  cmd: 'run-script'
  scriptId: string
  steps: Array<{
    action: 'chat' | 'move' | 'wait' | 'command' | 'log'
    message?: string
    pos?: { x: number; y: number; z: number }
    duration?: number
    command?: string
    text?: string
  }>
  botIds: string[]
}

/** 停止脚本命令。 */
export interface StopScriptCommand {
  cmd: 'stop-script'
  scriptId: string
}

/**
 * BungeeCord IP 转发的注入参数。
 *
 * 代理开启 ip_forward 后，后端服要求握手时携带转发数据；缺少它会被立即断开。
 * 本结构描述「伪造哪一份转发数据」，由 bot-worker 在握手前写入 nmp 的 client.tagHost。
 */
export interface BungeeForwardConfig {
  /**
   * 在代理里要落地到的后端服名（BC config.yml 的 servers 键，如 example-hub）。
   * BC 用它选路，写错会被代理直接踢。
   */
  server: string
  /** 伪造的客户端真实地址（host 部分），通常 127.0.0.1；缺省 127.0.0.1。 */
  address?: string
  /** 伪造的客户端真实端口；缺省随机高端口。 */
  port?: number
}

/** Bot assignment 配置；Fleet 字段均可选以保持旧调用兼容。 */
export interface BotConfig {
  id: string
  name: string
  host: string
  port: number
  username?: string
  version?: string
  auth?: 'offline' | 'microsoft'
  behavior?: string
  behaviorConfig?: BehaviorConfig
  server?: string
  /**
   * BungeeCord 的 IP 转发（ip_forward）支持。
   *
   * 背景：代理侧开启 ip_forward 后，后端服只接受「登录名/host 里带转发数据」的连接，
   * 否则立刻以 "If you wish to use IP forwarding, please enable it in your BungeeCord
   * config as well!" 断开——而 mineflayer / node-minecraft-protocol 默认不做这一步，
   * 于是 Bot 连上代理后会被静默踢掉（表现为 connected 后立即 disconnected）。
   *
   * 实现走 nmp 已预留的 `client.tagHost`：它会被拼在 set_protocol 的 serverHost 之后，
   * 正好是 BC 期望的 `host\0realAddress\0uuid\0properties` 位置。
   */
  bungee?: BungeeForwardConfig
  sessionId?: string
  generation?: number
  configHash?: string
  cohortKey?: string
  scenario?: unknown
  resumeStepId?: string
  connectNotBefore?: number
  connectNotBeforeUnixMs?: number
  correlationSeed?: string
  /** 
   * 关闭 Mineflayer 客户端物理模拟（默认 true=关闭）。
   *
   * 压测 Bot 只做登录/聊天/统计，不需要本地碰撞与重力模拟；
   * 而 Mineflayer 为每个 Bot 起一个 50ms 物理 timer，数百 Bot 会把
   * 单线程事件循环打爆（实测 500 容量下 p95 达 5s），keepalive 跟不上
   * 导致服务器集体判 Timed out 踢人。默认关闭以保证大规模常驻稳定。
   */
  disablePhysics?: boolean
  /** 客户端上报的视距（'tiny'|'short'|'normal'|'far' 或 2..32 数值）；越小下行区块越少。 */
  viewDistance?: number | string
}

/** probe/barrier/cancel 等外部动作信号的冻结信封。 */
export interface ActionSignal {
  signalId: string
  botId: string
  sessionId: string
  generation: number
  actionRunId: string
  stepId: string
  type: string
  correlationToken?: string
  payload?: unknown
  observedAt?: number
}

/** create-bots/stop-bots 的逐 Bot 同步回执。 */
export interface BotItemResult {
  botId: string
  accepted: boolean
  skipped: boolean
  status?: string
  errorCode?: string
  error?: string
}

/** signal-actions 的逐信号同步回执。 */
export interface SignalItemResult {
  signalId: string
  accepted: boolean
  skipped: boolean
  status?: string
  errorCode?: string
  error?: string
}

/** Bot runtime 快照及 bot-state 冻结字段。 */
export interface BotStateSnapshot {
  id: string
  status: string
  name?: string
  health?: number
  food?: number
  position?: { x: number; y: number; z: number }
  dimension?: string
  behavior?: string
  sessionId?: string
  generation?: number
  configHash?: string
  workerEpoch: string
  workerEpochGeneration: number
  eventSeq: number
  currentStepId?: string
  reconnectCount: number
  errorCode?: string
  lastError?: string
  observedAt: number
}

/** worker-ready 的 Fleet capability 事件。 */
export interface WorkerReadyEvent {
  evt: 'worker-ready'
  workerEpoch: string
  workerEpochGeneration: number
  botWorkerVersion: string
  maxBots: number
  features: string[]
  capacityGeneration: number
}

/** heartbeat 的 Fleet 容量与资源字段。 */
export interface FleetHeartbeatEvent {
  evt: 'heartbeat'
  activeBots: number
  connectingBots: number
  rssBytes: number
  eventLoopP95Ms: number
  droppedEvents: number
  capacityGeneration: number
}

/** batch-result 同步回执。 */
export interface BatchResultEvent {
  evt: 'batch-result'
  requestId?: string
  batchId?: string
  idempotencyKey?: string
  results: BotItemResult[]
}

/** signal-result 同步回执。 */
export interface SignalResultEvent {
  evt: 'signal-result'
  requestId: string
  signalResults: SignalItemResult[]
}

/** fleet-snapshot-result 同步回执。 */
export interface FleetSnapshotResultEvent {
  evt: 'fleet-snapshot-result'
  requestId: string
  bots: BotStateSnapshot[]
}

/** 异步 bot-state 事件。 */
export interface BotStateEvent {
  evt: 'bot-state'
  bots: BotStateSnapshot[]
}

/** 异步动作开始或终态事件。 */
export interface ActionEvent {
  evt: 'action-event'
  action: {
    botId: string
    sessionId: string
    generation: number
    actionRunId: string
    stepId: string
    attempt: number
    status: 'running' | 'succeeded' | 'failed' | 'timed_out' | 'cancelled'
    errorCode?: string
    message?: string
    correlationToken?: string
    result?: unknown
    durationMs?: number
    observedAt: number
  }
}

/** 单 occurrence 计划。 */
export interface CommandScheduleOccurrence {
  commandId: string
  occurrence: number
  commandDeclarationIndex: number
  baseAtMs: number
  jitterOffsetMs: number
  actionRunId: string
  command: string
}

/** occurrence 跳过/取消引用键。 */
export interface CommandOccurrenceKey {
  commandId: string
  occurrence: number
}

/** 冻结的命令计划。 */
export interface CommandSchedulePlan {
  durationMs: number
  jitterMs: number
  occurrences: CommandScheduleOccurrence[]
}

/** Worker → Bot Worker：下发计划。 */
export interface CommandScheduleCommand {
  cmd: 'command-schedule'
  requestId: string
  runId: string
  runUuid: string
  botUuid: string
  generation: number
  stepId: string
  scheduleRunId: string
  correlationToken: string
  startMode: 'absolute' | 'barrier'
  scheduleStartAtUnixMs?: number
  barrierKey?: string
  runDeadlineUnixMs: number
  jitterSeed: string
  plan: CommandSchedulePlan
  skipOccurrences: CommandOccurrenceKey[]
}

/** Worker → Bot Worker：barrier 释放。 */
export interface CommandScheduleReleaseCommand {
  cmd: 'command-schedule-release'
  requestId: string
  runUuid: string
  botUuid: string
  generation: number
  stepId: string
  scheduleRunId: string
  barrierKey: string
  releaseAtUnixMs: number
}

/** Worker → Bot Worker：取消计划。 */
export interface CommandScheduleCancelCommand {
  cmd: 'command-schedule-cancel'
  requestId: string
  runUuid: string
  botUuid: string
  generation: number
  stepId: string
  scheduleRunId: string
  reason: string
  correlationToken?: string
}

/** command-schedule-accepted 同步回执。 */
export interface CommandScheduleAcceptedEvent {
  evt: 'command-schedule-accepted'
  requestId: string
  scheduleRunId: string
  accepted: boolean
  errorCode?: string
  error?: string
}

/** command-schedule-release-result 同步回执。 */
export interface CommandScheduleReleaseResultEvent {
  evt: 'command-schedule-release-result'
  requestId: string
  scheduleRunId: string
  accepted: boolean
  alreadyReleased?: boolean
  errorCode?: string
  error?: string
}

/** command-schedule-cancel-result 同步回执。 */
export interface CommandScheduleCancelResultEvent {
  evt: 'command-schedule-cancel-result'
  requestId: string
  scheduleRunId: string
  accepted: boolean
  alreadyCancelled?: boolean
  errorCode?: string
  error?: string
}

/** command-schedule-result 异步 occurrence 终态。 */
export interface CommandAttemptError {
  attempt: number
  errorCode: string
  message: string
  observedAtUnixMs: number
}

export type CommandScheduleResultStatus = 'sent' | 'failed' | 'timed_out' | 'cancelled'

export interface CommandScheduleResultEvent {
  evt: 'command-schedule-result'
  runId: string
  runUuid: string
  botUuid: string
  generation: number
  stepId: string
  scheduleRunId: string
  actionRunId: string
  correlationToken: string
  commandId: string
  occurrence: number
  attempt: number
  durationMs: number
  observedAtUnixMs: number
  status: CommandScheduleResultStatus
  plannedAtUnixMs: number | null
  sentAtUnixMs: number | null
  errorCode?: string
  message?: string
  attemptErrors: CommandAttemptError[]
}
