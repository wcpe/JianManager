import { actions, tests, type GameAction, type GameSnapshot, type GameStep, type StepKind } from '@/api/botGame'

export const kinds: StepKind[] = [...tests.slice(0, 4), ...actions, ...tests.slice(4)]
export const isBlock = (kind: StepKind) => ['interact', 'dig', 'place'].includes(kind)
export const needsPoint = (kind: StepKind) => isBlock(kind) || kind === 'assert_position' || kind === 'move_to'
export const sensitive = (kind: StepKind) => ['attack', 'place', 'dig', 'interact', 'interact_entity', 'click_slot', 'use_item', 'respawn', 'close_window'].includes(kind)

export function defaultStep(kind: StepKind): GameStep {
  const timeoutMs = kind === 'wait' ? 6000 : 15000
  if (kind === 'wait') return { kind, timeoutMs, durationMs: 1000 }
  if (kind === 'assert_health') return { kind, timeoutMs, minimum: 1 }
  if (kind === 'assert_item') return { kind, timeoutMs, itemId: 1, count: 1 }
  if (kind === 'switch_server' || kind === 'wait_server') return { kind, timeoutMs }
  if (kind === 'log' || kind === 'wait_message') return { kind, timeoutMs, text: '' }
  if (kind === 'connect' || kind === 'disconnect' || kind === 'wait_ready' || kind === 'wait_window') return { kind, timeoutMs }
  const action = kind === 'assert_position' ? 'move_to' : kind
  const params: GameAction = { action }
  if (needsPoint(kind)) Object.assign(params, { x: 0, y: 64, z: 0, ...(isBlock(kind) ? { face: 1 } : { radius: 1 }) })
  if (kind === 'dig') params.durationMs = 400
  if (kind === 'look') Object.assign(params, { yaw: 0, pitch: 0 })
  if (kind === 'switch_item' || kind === 'click_slot') params.slot = 0
  if (kind === 'click_slot') return { kind, timeoutMs, container: false, params: { ...params, button: 0 } }
  if (kind === 'use_item') params.hand = 0
  if (kind === 'chat' || kind === 'command') params.text = ''
  if (kind === 'attack' || kind === 'interact_entity') params.entityId = 1
  return { kind, timeoutMs, params }
}

export function validStep(step: GameStep, index: number, steps: GameStep[]) {
  if (!step || !kinds.includes(step.kind) || !Number.isInteger(step.timeoutMs) || !step.timeoutMs || step.timeoutMs < 1 || step.timeoutMs > 120000) return false
  const { kind, params } = step
  const keys = defaultStep(kind)
  // 拒绝未在编辑器中显示的动作、Bot 标识或运行时窗口编号。
  if (Object.keys(step).some(key => !(Object.hasOwn(keys, key) || key === 'serverId' && (kind === 'wait_server' || kind === 'switch_server')))) return false
  if (params && Object.keys(params).some(key => !Object.hasOwn(keys.params ?? {}, key))) return false
  const bounded = (n: number | undefined, max: number) => Number.isInteger(n) && n! >= 0 && n! <= max
  if (kind === 'click_slot') {
    if (typeof step.container !== 'boolean' || !bounded(params?.button, 1)) return false
    if (step.container && steps.slice(0, index).reverse().find(s => ['wait_window', 'close_window', 'switch_server'].includes(s.kind))?.kind !== 'wait_window') return false
  }
  if (kind === 'dig' && !bounded(params?.durationMs, 2500)) return false
  if (kind === 'use_item' && !bounded(params?.hand, 1)) return false
  if (isBlock(kind) && !bounded(params?.face, 5)) return false
  if ((kind === 'move_to' || kind === 'assert_position') && !(Number.isFinite(params?.radius) && params!.radius! >= .1 && params!.radius! <= 8)) return false
  if (kind === 'connect') return index === 0
  if (kind === 'disconnect') return index === steps.length - 1
  if (kind === 'wait') return !!step.durationMs && Number.isInteger(step.durationMs) && step.durationMs > 0 && step.durationMs <= 60000 && step.durationMs < step.timeoutMs
  if (kind === 'wait_message' || kind === 'log') return typeof step.text === 'string' && !!step.text.trim() && step.text.length <= 256
  if (kind === 'wait_server' || kind === 'switch_server') return !!step.serverId && step.serverId > 0 && Number.isSafeInteger(step.serverId)
  if (kind === 'assert_health') return Number.isFinite(step.minimum) && (step.minimum ?? -1) >= 0 && step.minimum! <= 2048
  if (kind === 'assert_item') return Number.isInteger(step.itemId) && (step.itemId ?? -1) >= 0 && Number.isInteger(step.count) && (step.count ?? 0) > 0
  if (kind === 'wait_ready' || kind === 'wait_window') return true
  if (!params || params.action !== (kind === 'assert_position' ? 'move_to' : kind)) return false
  if (kind === 'chat' || kind === 'command') return typeof params.text === 'string' && !!params.text.trim() && params.text.length <= 256 && !/[\r\n]/.test(params.text) && (kind !== 'chat' || !params.text.startsWith('/'))
  if (needsPoint(kind) && ![params.x, params.y, params.z].every(n => typeof n === 'number' && Number.isFinite(n) && Math.abs(n) <= 3e7 && (!isBlock(kind) || Number.isInteger(n)))) return false
  if (kind === 'look') return Number.isFinite(params.yaw) && Number.isFinite(params.pitch) && Math.abs(params.pitch ?? 91) <= 90
  if (kind === 'attack' || kind === 'interact_entity') return Number.isInteger(params.entityId) && (params.entityId ?? 0) > 0
  if (kind === 'switch_item' || kind === 'click_slot') return Number.isInteger(params.slot) && (params.slot ?? -1) >= 0 && (params.slot ?? 512) <= (kind === 'switch_item' ? 8 : 511)
  return true
}

export function walkInput(snapshot: GameSnapshot, direction: string): GameAction {
  const offset = ({ KeyW: 0, KeyS: 180, KeyA: -90, KeyD: 90 } as Record<string, number>)[direction]
  if (offset === undefined) return { action: 'stop' }
  const angle = (snapshot.yaw + offset) * Math.PI / 180
  return { action: 'move_to', x: snapshot.x - 3 * Math.sin(angle), z: snapshot.z + 3 * Math.cos(angle), y: snapshot.y, radius: 0.35 }
}

/** 确认时展示实际目标和动作参数，避免导入方案隐藏目标。 */
export function actionSummary(action: GameAction, label: (key: string) => string) {
  const values: string[] = []
  if (action.text) values.push(action.text)
  if (action.x != null) values.push('(' + [action.x, action.y, action.z].join(', ') + ')')
  if (action.face != null) values.push(label(['down', 'up', 'north', 'south', 'west', 'east'][action.face]!))
  if (action.hand != null) values.push(label(action.hand ? 'offhand' : 'mainhand'))
  if (action.button != null) values.push(label(action.button ? 'right' : 'left'))
  if (action.windowId != null) values.push(label('window') + ' #' + action.windowId)
  for (const k of ['slot', 'entityId', 'yaw', 'pitch', 'durationMs', 'radius'] as const) {
    if (action[k] != null) values.push(label(k) + ' ' + action[k])
  }
  return values.join(' · ')
}

/** 方向输入只保留一个在途脉冲。松手、失焦和跳跃排在该脉冲之后。 */
export function movementQueue() {
  let pending: Promise<void> | undefined
  return {
    busy: () => !!pending,
    send(operation: () => Promise<void>) {
      const next = (pending ?? Promise.resolve()).then(operation, operation)
      pending = next
      return next.finally(() => { if (pending === next) pending = undefined })
    },
  }
}
