import api from '@/api/client'
import type { BotInfo } from '@/api/bots'
import { managed, requestError } from '@/lib/bots/bot-control'

export interface GameItem { slot: number; itemId: number; count: number }
export interface GameWindow { id: number; stateId: number; size: number; slots: GameItem[]; cursor?: GameItem }
export interface Point { x: number; y: number; z: number }
export interface GameEntity extends Point { id: number; name: string; type: string; player: boolean; distance: number }
export interface GameSnapshot extends Point {
  behavior: string
  connection: string
  spawnRound: number
  ready: boolean
  physics: boolean
  dimension: string
  yaw: number
  pitch: number
  healthKnown: boolean
  health: number
  foodKnown: boolean
  food: number
  onGround: boolean
  selectedSlot: number
  inventory?: GameWindow
  window?: GameWindow
  entities: GameEntity[]
  messages: Array<{ cursor: number; text: string }>
  side: number
  ground: number[]
}

export const actions = ['move_to', 'look', 'jump', 'stop', 'switch_item', 'use_item', 'interact', 'dig', 'place', 'interact_entity', 'attack', 'click_slot', 'close_window', 'respawn', 'chat', 'command'] as const
export const tests = ['connect', 'wait_ready', 'switch_server', 'wait_server', 'wait', 'wait_message', 'wait_window', 'assert_position', 'assert_health', 'assert_item', 'log', 'disconnect'] as const
export type GameKind = typeof actions[number]
export type StepKind = GameKind | typeof tests[number]
export interface GameAction extends Partial<Point> {
  action: GameKind
  yaw?: number
  pitch?: number
  durationMs?: number
  radius?: number
  hand?: number
  slot?: number
  button?: number
  windowId?: number
  stateId?: number
  entityId?: number
  face?: number
  text?: string
  sprint?: boolean
}
export interface GameStep {
  kind: StepKind
  container?: boolean
  timeoutMs?: number
  durationMs?: number
  text?: string
  count?: number
  minimum?: number
  serverId?: number
  itemId?: number
  params?: GameAction
}
export interface TestReport {
  id?: string
  botId?: number
  state: string
  startedAt?: string
  endedAt?: string
  cleanup?: string
  steps: Array<{ kind: StepKind; state: string; detail?: string; elapsedMs: number }>
}

export async function readGame(id: number, signal?: AbortSignal) {
  const { data } = await api.get<GameSnapshot>('/bots/' + id + '/game', { signal, timeout: 5000 })
  if (!data?.connection) throw new Error('BOT_GAME_UNAVAILABLE')
  return data
}

export async function act(id: number, state: GameSnapshot, params: GameAction) {
  const { data } = await api.post<{ accepted: boolean }>('/bots/' + id + '/game/actions', {
    ...params, connection: state.connection, spawnRound: state.spawnRound,
  }, { timeout: 6000 })
  if (!data.accepted) throw new Error('BOT_ACTION_REJECTED')
}

export async function report(id: number, signal?: AbortSignal) {
  const { data } = await api.get<TestReport>('/bots/' + id + '/automation', { signal })
  if (!data?.state) throw new Error('BOT_GAME_UNAVAILABLE')
  return data
}

export async function start(id: number, steps: GameStep[], cleanup: boolean) {
  const { data } = await api.post<TestReport>('/bots/' + id + '/automation', { steps, cleanup })
  if (!data.id || data.botId !== id) throw new Error('BOT_GAME_UNAVAILABLE')
  return data
}

export async function cancel(id: number, runId: string) {
  await api.post('/bots/' + id + '/automation/' + encodeURIComponent(runId) + '/cancel')
}

/** 独立 ID 快照为唯一目标。每项有独立回执，客户端不重发失败的有副作用操作。 */
export async function forSelection(bots: BotInfo[], operation: (bot: BotInfo) => Promise<void>, fallback: string) {
  if (bots.some(managed) || !bots.length || new Set(bots.map(b => b.id)).size !== bots.length) throw new Error('Invalid bot selection')
  const errors: string[] = []
  for (let i = 0; i < bots.length; i += 4) {
    await Promise.all(bots.slice(i, i + 4).map(async bot => {
      try { await operation(bot) }
      catch (err) { errors.push(bot.name + ' · ' + requestError(err, fallback)) }
    }))
  }
  return errors
}
