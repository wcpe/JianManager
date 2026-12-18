/** 
 * IPC 命令分发器。
 * FleetController 负责批量准入和连接生命周期，本文件保留旧行为、命令与脚本入口。
 */

import { randomUUID } from 'node:crypto'
import { createBot } from 'mineflayer'
import { createClient } from 'minecraft-protocol'
import { sendEvent } from '../index.js'
import { applyBungeeForward, offlineUuidOf } from './bungee-forward.js'
import type { BungeeForwardConfig } from './types.js'
import { createBehavior } from '../behavior/index.js'
import { ScriptRunner } from '../script/index.js'
import { CommandScheduler } from '../scheduler/command-schedule.js'
import { PrewarmPool } from '../state/prewarm.js'
import { StateReporter } from '../state/index.js'
import { HealthCheck } from '../health/index.js'
import { FleetController } from './fleet.js'
import type {
  BehaviorConfig,
  CommandScheduleCancelCommand,
  CommandScheduleCommand,
  CommandScheduleReleaseCommand,
  IpcCommand,
} from './types.js'

const MAX_BOTS = Number.parseInt(process.env.JM_BOT_WORKER_MAX_BOTS || '50', 10) || 50
const RECONNECT_HARD_LIMIT = Number.parseInt(process.env.JM_BOT_RECONNECT_HARD_LIMIT || '10', 10) || 10
const BOT_WORKER_VERSION = '0.4.0'

const prewarmPool = new PrewarmPool({ count: 0, maxPoolSize: MAX_BOTS })
const scriptRunner = new ScriptRunner()
/** 
 * Bot 状态快照上报周期（毫秒）。
 *
 * 每次上都会遍历全部 Bot 生成完整快照对象（含排序），是随舰队规模线性增长的固定开销；
 * 数百 Bot 时 3s 一次会与收包处理争抢事件循环。默认放宽到 10s——状态面板对实时性的
 * 要求远低于 keepalive，可用环境变量在需要更细粒度观测时调回。
 */
  const stateReportIntervalMs = Number.parseInt(process.env.JM_BOT_WORKER_STATE_INTERVAL_MS || '10000', 10) || 10000
  const stateReporter = new StateReporter({ intervalMs: stateReportIntervalMs })
  const workerEpochGeneration = parseWorkerEpochGeneration()

  /**
   * 按需注入 BungeeCord IP 转发后再建 Bot。
   *
   * 未配置 `bungee` 时逐字走原来的 createBot，行为零变化（旧的直连压测不受影响）。
   * 配置了就先把 client 以 `wait_connect` 建出来、写好 tagHost，再交给 mineflayer 复用
   * ——这样转发数据一定早于 set_protocol 发包，且不需要 fork 依赖。
   */
  function createBotWithBungee(options: Record<string, unknown>) {
    const bungee = options.bungee as BungeeForwardConfig | undefined
    if (!bungee || !bungee.server) {
      return createBot(options as unknown as Parameters<typeof createBot>[0])
    }
    const username = (options.username as string) || ''
    const client = createClient({
      host: options.host as string,
      port: options.port as number,
      username,
      version: options.version as string | undefined,
      auth: options.auth as 'offline' | 'microsoft' | undefined,
      // 握手延后到我们设好 tagHost 并显式放行，见 bungee-forward.ts 的时序说明。
      // wait_connect 是 nmp 的运行时开关（setProtocol 直接读 client.wait_connect），
      // 但未写进 ClientOptions 类型，故用断言补上——升级 nmp 时若它进了类型可删掉这层断言。
      wait_connect: true,
    } as unknown as Parameters<typeof createClient>[0])
    const allowConnect = applyBungeeForward(
      client as unknown as {
        tagHost?: string
        wait_connect?: boolean
        emit: (event: string) => void
      },
      bungee,
      username,
      // 离线模式的 UUID 由服务端按名称派生；BC 只把它透传给后端服做身份，
      // 这里给名称派生值即可与 mineflayer 的登录名保持一致。
      offlineUuidOf(username),
      '[]'
    )
    const bot = createBot({ ...options, client } as unknown as Parameters<typeof createBot>[0])
    // mineflayer 已挂好监听，此刻放行握手。
    allowConnect()
    return bot
  }


const fleet = new FleetController({
  maxBots: MAX_BOTS,
  reconnectHardLimit: RECONNECT_HARD_LIMIT,
  workerEpoch: randomUUID(),
  workerEpochGeneration,
  sendEvent,
    createBot: (options) => createBotWithBungee(options),
  createBehavior: (botId, behavior, config) => createBehavior(
    botId,
    behavior,
    config as BehaviorConfig | string | undefined
  ),
  onBotStopped: () => prewarmPool.add(),
})

const healthCheck = new HealthCheck({
  intervalMs: 10000,
  fleetHeartbeat: (eventLoopP95Ms) => fleet.heartbeat(eventLoopP95Ms),
})

// 通用命令编排：集中 scheduler；bot.chat 经 fleet 已连接实例派发。
const commandScheduler = new CommandScheduler({
  getBot: (botUuid) => fleet.getBotByUuid(botUuid) ?? fleet.getBot(botUuid),
  chat: (bot, command) => {
    bot.chat(command)
  },
  sendEvent: (event) => sendEvent(event),
  logger: {
    warn(message, context) {
      sendEvent({ evt: 'bot-error', error: message, data: context })
    },
  },
})

/** 初始化周期状态与心跳上报。 */
export function init(): void {
  stateReporter.setSnapshotProvider(() => fleet.snapshots())
  stateReporter.start()
  healthCheck.start()
}

/** 初始化预热池。 */
export function initPrewarm(count: number): void {
  prewarmPool.init(count)
}

/** 处理来自 Worker Node 的命令。 */
export function handleCommand(command: IpcCommand): void {
  if (fleet.handleCommand(command)) return

  switch (command.cmd) {
    case 'set-behavior':
      setBehavior(command.botId, command.behavior, command.target, command.config)
      break
    case 'send-command':
      sendBotCommand(command.botId, command.command)
      break
    case 'run-script':
      scriptRunner.execute(
        command.scriptId,
        command.steps,
        command.botIds,
        (botId) => fleet.getBot(botId) as never
      )
      break
    case 'stop-script':
      scriptRunner.stop()
      break
    case 'command-schedule':
      handleCommandSchedule(command)
      break
    case 'command-schedule-release':
      handleCommandScheduleRelease(command)
      break
    case 'command-schedule-cancel':
      handleCommandScheduleCancel(command)
      break
    default:
      sendEvent({ evt: 'bot-error', error: `未知命令: ${(command as { cmd: string }).cmd}` })
  }
}

/** 返回进程启动能力事件。 */
export function getWorkerReadyEvent(): object {
  return fleet.workerReady(BOT_WORKER_VERSION)
}

/** 停止所有子系统并取消延迟连接。 */
export function shutdown(): void {
  stateReporter.stop()
  healthCheck.stop()
  scriptRunner.stop()
  commandScheduler.shutdown()
  fleet.shutdown()
}

/** 下发命令计划（同步回执 command-schedule-accepted）。 */
function handleCommandSchedule(command: CommandScheduleCommand): void {
  const result = commandScheduler.apply(command)
  if (result.ok) {
    sendEvent({
      evt: 'command-schedule-accepted',
      requestId: command.requestId,
      scheduleRunId: command.scheduleRunId,
      accepted: true,
      alreadyCancelled: result.alreadyCancelled,
    })
    return
  }
  sendEvent({
    evt: 'command-schedule-accepted',
    requestId: command.requestId,
    scheduleRunId: command.scheduleRunId,
    accepted: false,
    errorCode: result.errorCode,
    error: result.error,
  })
}

/** barrier release（同步回执 command-schedule-release-result）。 */
function handleCommandScheduleRelease(command: CommandScheduleReleaseCommand): void {
  const result = commandScheduler.release(command)
  if (result.ok) {
    sendEvent({
      evt: 'command-schedule-release-result',
      requestId: command.requestId,
      scheduleRunId: command.scheduleRunId,
      accepted: true,
      alreadyReleased: result.alreadyReleased,
    })
    return
  }
  sendEvent({
    evt: 'command-schedule-release-result',
    requestId: command.requestId,
    scheduleRunId: command.scheduleRunId,
    accepted: false,
    errorCode: result.errorCode,
    error: result.error,
  })
}

/** 取消计划（同步回执 command-schedule-cancel-result）。 */
function handleCommandScheduleCancel(command: CommandScheduleCancelCommand): void {
  const result = commandScheduler.cancel(command)
  if (result.ok) {
    sendEvent({
      evt: 'command-schedule-cancel-result',
      requestId: command.requestId,
      scheduleRunId: command.scheduleRunId,
      accepted: true,
      alreadyCancelled: result.alreadyCancelled,
    })
    return
  }
  sendEvent({
    evt: 'command-schedule-cancel-result',
    requestId: command.requestId,
    scheduleRunId: command.scheduleRunId,
    accepted: false,
    errorCode: result.errorCode,
    error: result.error,
  })
}

function setBehavior(
  botId: string,
  behaviorType: string,
  target?: string,
  config?: BehaviorConfig
): void {
  const result = fleet.setBehavior(botId, behaviorType, target, config)
  if (result === 'missing') {
    sendEvent({ evt: 'bot-error', botId, error: `Bot ${botId} 不存在` })
    return
  }
  if (result === 'fleet_managed') {
    sendEvent({ evt: 'bot-error', botId, errorCode: 'fleet_managed', error: `Bot ${botId} 由 Fleet 场景管理` })
    return
  }
  sendEvent({
    evt: 'bot-event',
    botId,
    type: 'behavior-changed',
    data: { behavior: behaviorType, target },
  })
}

function sendBotCommand(botId: string, command: string): void {
  const result = fleet.sendBotCommand(botId, command)
  if (result === 'missing') {
    sendEvent({ evt: 'bot-error', botId, error: `Bot ${botId} 不存在` })
    return
  }
  if (result === 'disconnected') {
    sendEvent({ evt: 'bot-error', botId, error: `Bot ${botId} 未连接到 MC 服务器` })
    return
  }
  sendEvent({ evt: 'bot-event', botId, type: 'command-sent', data: { command } })
}

/** 获取预热池状态。 */
export function getPrewarmStats() {
  return prewarmPool.stats()
}

/** 获取容量信息。 */
export function getCapacityInfo() {
  const metrics = fleet.metrics()
  return {
    current: metrics.activeBots,
    max: metrics.maxBots,
    remaining: Math.max(0, metrics.maxBots - metrics.activeBots),
  }
}

function parseWorkerEpochGeneration(): number {
  const argument = process.argv.find((item) => item.startsWith('--worker-epoch-generation='))
  if (!argument) return 1
  const value = Number.parseInt(argument.split('=')[1], 10)
  return Number.isFinite(value) && value > 0 ? value : 1
}
