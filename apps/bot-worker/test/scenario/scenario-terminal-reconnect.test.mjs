import assert from 'node:assert/strict'
import test from 'node:test'

import { FleetController } from '../../dist/ipc/fleet.js'
import { FakeMcBot, scenario, step } from './helpers.mjs'

/**
 * 方案 A/C 回归测试：
 *  - A：Scenario 断开前已自然终态（succeeded/failed）→ 不再自动重连，Bot 置终态留在快照；
 *  - A：进行中 Scenario 意外掉线（被踢/end）→ 仍按既有退避自动重连；
 *  - C：reconnectCount 累计到硬上限后放弃重连置终态；
 *  - C：踢出文案含「logged in from another location / duplicate」直接放弃重连。
 */
function createFleetHarness(overrides = {}) {
  const events = []
  const bots = []
  const intervals = []
  const timers = new Map()
  let timerSeq = 1
  let now = 1_000
  const advance = (ms) => {
    now += ms
    let due
    do {
      due = [...timers.entries()]
        .filter(([, timer]) => timer.at <= now)
        .sort((a, b) => a[1].at - b[1].at)
      for (const [id, timer] of due) {
        timers.delete(id)
        timer.callback()
      }
    } while (due.length > 0)
  }
  const fleet = new FleetController({
    maxBots: 50,
    workerEpoch: 'epoch-1',
    workerEpochGeneration: 7,
    random: () => 0,
    reconnectHardLimit: overrides.reconnectHardLimit,
    sendEvent: (event) => events.push(structuredClone(event)),
    createBot: () => {
      const bot = new FakeMcBot()
      bots.push(bot)
      return bot
    },
    createBehavior: overrides.createBehavior ?? ((_botId, name) => ({
      name,
      start() {},
      stop() {},
      setMcBot() {},
      async tick() {},
    })),
    signalRouter: overrides.signalRouter,
    now: () => now,
    setTimeout: (callback, delay) => {
      const id = timerSeq++
      timers.set(id, { at: now + Math.max(0, delay), callback })
      return id
    },
    clearTimeout: (id) => { timers.delete(id) },
    setInterval: (callback) => {
      intervals.push(callback)
      return callback
    },
    clearInterval: (callback) => {
      const index = intervals.indexOf(callback)
      if (index >= 0) intervals.splice(index, 1)
    },
  })
  return {
    fleet, events, bots, intervals,
    get now() { return now },
    advance,
    async tick(value = now) { now = value; await fleet.tick(value) },
    async flush(times = 2) {
      for (let index = 0; index < times; index++) await new Promise((resolve) => setImmediate(resolve))
    },
  }
}

function assignment(id, overrides = {}) {
  return {
    id, name: id, host: '127.0.0.1', port: 25565,
    sessionId: 'run-1', generation: 3, configHash: `hash-${id}`, cohortKey: 'combat',
    correlationSeed: `seed-${id}`,
    ...overrides,
  }
}

function actionEvents(events, botId) {
  return events.filter((event) => event.evt === 'action-event' && event.action.botId === botId)
}

function botStateEvents(events, botId) {
  return events.flatMap((event) => event.evt === 'bot-state' ? event.bots : []).filter((bot) => bot.id === botId)
}

/** 驱动单步 wait 场景走到成功终态。 */
async function driveScenarioToSuccess(harness, botId) {
  const bot = harness.bots[0]
  bot.emit('spawn')
  await harness.flush()
  // wait 步骤 durationMs=100：推进时间跨过 duration 让它成功。
  await harness.tick(1_200)
  await harness.flush()
  const terminal = actionEvents(harness.events, botId).at(-1)
  assert.equal(terminal?.action.status, 'succeeded', '场景应已成功终态')
}

test('Scenario 成功终态后被踢不再自动重连，Bot 置 disconnected 终态留在快照', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('done-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 100, timeoutMs: 1_000 })]) })],
  })
  await harness.flush()
  await driveScenarioToSuccess(harness, 'done-bot')

  const before = harness.bots.length
  harness.bots[0].emit('kicked', '房间回收')
  await harness.flush()

  // 远超最大退避窗口：不得发起任何新连接。
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, before, '终态 Bot 不得再发起连接')

  const snap = harness.fleet.snapshots().find((item) => item.id === 'done-bot')
  assert.ok(snap, '终态 Bot 必须留在快照中（防止 CP 当缺口重新武装）')
  assert.equal(snap.status, 'disconnected')
  const states = botStateEvents(harness.events, 'done-bot')
  assert.equal(states.at(-1).errorCode, 'scenario_completed')
})

test('Scenario 失败终态（maxAttempts 耗尽）后 end 不再自动重连，置 error 终态', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    // move 步骤在无 pathfinder 事件推进下会因超时失败；maxAttempts=1 直接终态。
    bots: [assignment('fail-bot', { scenario: scenario([
      step('spawn', 'wait_spawn', { timeoutMs: 500 }),
      step('move', 'move_to_and_wait', { pos: { x: 99, y: 64, z: 99 }, radius: 1, timeoutMs: 300, maxAttempts: 1 }),
    ]) })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()
  // 推过 move 超时窗口，让 runner 失败终态。
  await harness.tick(2_000)
  await harness.flush()
  const lastAction = actionEvents(harness.events, 'fail-bot').at(-1)
  assert.ok(['failed', 'timed_out'].includes(lastAction?.action.status), `场景应已失败终态，实际 ${lastAction?.action.status}`)

  const before = harness.bots.length
  harness.bots[0].emit('end')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, before, '失败终态 Bot 不得再发起连接')

  const states = botStateEvents(harness.events, 'fail-bot')
  assert.equal(states.at(-1).status, 'error')
  assert.equal(states.at(-1).errorCode, 'scenario_failed')
})

test('进行中 Scenario 意外掉线仍按退避自动重连（行为不变）', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    // durationMs 很长：scenario 一直在进行中，不会自然终态。
    bots: [assignment('running-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 600_000, timeoutMs: 601_000 })]) })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()

  const before = harness.bots.length
  harness.bots[0].emit('kicked', 'Timed out')
  await harness.flush()
  // base=1s jitter=0 → 1s 后重连。
  harness.advance(1_100)
  await harness.flush()
  assert.equal(harness.bots.length, before + 1, '进行中 Scenario 意外掉线必须重连')
})

test('wait_spawn 阶段未 spawn 被踢仍正常重连（容忍特例）', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('prespawn-bot', { scenario: scenario([
      step('spawn', 'wait_spawn', { timeoutMs: 60_000 }),
      step('wait', 'wait', { durationMs: 100 }),
    ]) })],
  })
  await harness.flush()
  // 不 emit spawn，直接踢掉：runner 对 wait_spawn 容忍，不应判终态。
  const before = harness.bots.length
  harness.bots[0].emit('kicked', '服务器维护')
  await harness.flush()
  harness.advance(1_100)
  await harness.flush()
  assert.equal(harness.bots.length, before + 1, 'wait_spawn 阶段被踢必须重连')
})

test('reconnectCount 累计到硬上限后放弃重连置 error 终态且留在快照', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('flaky-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 600_000, timeoutMs: 601_000 })]) })],
  })
  await harness.flush()

  // 反复掉线重连 10 次（硬上限）；每次 spawn 清零 consecutiveFailures 模拟顶号乒乓，
  // 验证只有 reconnectCount 硬上限能终结循环。
  for (let round = 0; round < 10; round++) {
    const bot = harness.bots.at(-1)
    bot.emit('spawn')
    await harness.flush()
    bot.emit('end')
    await harness.flush()
    harness.advance(61_000)
    await harness.flush()
  }
  // 10 次重连已全部发生（连接数 = 1 初始 + 10 重连）。
  const exhaustedCount = harness.bots.length
  assert.equal(exhaustedCount, 11)
  // 第 10 次重连成功后再次掉线：reconnectCount 已达上限，不得再发起第 11 次重连。
  harness.bots.at(-1).emit('end')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, exhaustedCount, '达到硬上限后不得再发起连接')

  const snap = harness.fleet.snapshots().find((item) => item.id === 'flaky-bot')
  assert.ok(snap, '上限终态 Bot 必须留在快照中')
  assert.equal(snap.status, 'error')
  assert.equal(snap.reconnectCount, 10)
  const states = botStateEvents(harness.events, 'flaky-bot')
  assert.equal(states.at(-1).errorCode, 'reconnect_exhausted')
})

test('顶号踢出（logged in from another location）直接放弃重连置终态', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('dup-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 600_000, timeoutMs: 601_000 })]) })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()

  const before = harness.bots.length
  harness.bots[0].emit('kicked', 'You logged in from another location')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, before, '顶号踢出不得再重连')

  const states = botStateEvents(harness.events, 'dup-bot')
  assert.equal(states.at(-1).status, 'error')
  assert.equal(states.at(-1).errorCode, 'duplicate_login')
})



test('重连硬上限可由 Fleet 配置调宽或收紧', async () => {
  const harness = createFleetHarness({ reconnectHardLimit: 1 })
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('limited-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 600_000, timeoutMs: 601_000 })]) })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()
  harness.bots[0].emit('end')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()
  harness.bots[1].emit('spawn')
  await harness.flush()
  harness.bots[1].emit('end')
  await harness.flush()

  const states = botStateEvents(harness.events, 'limited-bot')
  assert.equal(states.at(-1).errorCode, 'reconnect_exhausted')
})

test('对象/NBT 形态的顶号踢出原因同样判 duplicate_login 终态', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('dup-object-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 600_000, timeoutMs: 601_000 })]) })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()

  harness.bots[0].emit('kicked', { translate: 'multiplayer.disconnect.duplicate_login' })
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()

  const states = botStateEvents(harness.events, 'dup-object-bot')
  assert.equal(states.at(-1).status, 'error')
  assert.equal(states.at(-1).errorCode, 'duplicate_login')
})

test('终态 Bot 经新一代 assignment（retry-failed）可替换复活', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('retry-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 100, timeoutMs: 1_000 })]) })],
  })
  await harness.flush()
  await driveScenarioToSuccess(harness, 'retry-bot')
  harness.bots[0].emit('end')
  await harness.flush()
  const before = harness.bots.length
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, before, '终态 Bot 不自动重连')

  // CP retry-failed：generation+1 的新 assignment 替换旧实例。
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r2', batchId: 'b2', idempotencyKey: 'k2',
    bots: [assignment('retry-bot', {
      generation: 4, configHash: 'hash-retry-bot-v2',
      scenario: scenario([step('wait', 'wait', { durationMs: 600_000, timeoutMs: 601_000 })]),
    })],
  })
  await harness.flush()
  assert.equal(harness.bots.length, before + 1, 'retry 新实例必须重新发起连接')
  const snap = harness.fleet.snapshots().find((item) => item.id === 'retry-bot')
  assert.equal(snap.generation, 4)
})

test('kicked 判终态后紧跟的 end 事件不得覆盖终态状态与错误码', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('seq-bot', { scenario: scenario([
      step('spawn', 'wait_spawn', { timeoutMs: 500 }),
      step('move', 'move_to_and_wait', { pos: { x: 99, y: 64, z: 99 }, radius: 1, timeoutMs: 300, maxAttempts: 1 }),
    ]) })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()
  await harness.tick(2_000)
  await harness.flush()

  // mineflayer 真实序列：kicked → end。失败终态应定格为 error/scenario_failed。
  harness.bots[0].emit('kicked', '房间回收')
  harness.bots[0].emit('end')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()

  const states = botStateEvents(harness.events, 'seq-bot')
  const last = states.at(-1)
  assert.equal(last.status, 'error', `end 不得覆盖终态状态，实际 ${last.status}`)
  assert.equal(last.errorCode, 'scenario_failed')
  // 周期快照（snapshots()）同样要持续携带终态错误码，供 CP last_error 稳定匹配。
  const snap = harness.fleet.snapshots().find((item) => item.id === 'seq-bot')
  assert.equal(snap.status, 'error')
  assert.equal(snap.errorCode, 'scenario_failed')
})

test('终态 Bot 经 stop-bots 正常删除', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('stop-bot', { scenario: scenario([step('wait', 'wait', { durationMs: 100, timeoutMs: 1_000 })]) })],
  })
  await harness.flush()
  await driveScenarioToSuccess(harness, 'stop-bot')
  harness.bots[0].emit('end')
  await harness.flush()
  assert.equal(harness.fleet.snapshots().length, 1)

  harness.fleet.handleCommand({ cmd: 'stop-bots', requestId: 'stop-1', botIds: ['stop-bot'], generation: 3 })
  await harness.flush()
  assert.equal(harness.fleet.snapshots().length, 0, 'stop 后实例必须从表中删除')
})
