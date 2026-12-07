import assert from 'node:assert/strict'
import test from 'node:test'

import { FleetController } from '../../dist/ipc/fleet.js'
import { ScenarioRunner } from '../../dist/scenario/runner.js'
import { FakeMcBot, runnerOptions, scenario, step } from './helpers.mjs'

/**
 * join 时序 bug（bot._client.chat is not a function）回归测试。
 *
 * 根因链条：掉线后 scenarioState.spawned 残留 true → 重连后 wait_spawn 被瞬间跳过 →
 * send_command 在新连接进入 PLAY 状态前执行 chat。修复三层：
 *  ① 掉线（end/kicked/error）时 spawned/dead 复位，wait_spawn 重新等待真 spawn；
 *  ② chat 能力校验当前连接周期 spawned + client.chat 已赋值，未就绪抛 CHAT_NOT_READY；
 *  ③ send_command 未 spawn 时进入 running 等待而非同步调 chat。
 *
 * 注意：压测语义下「join 完成后被踢」的 Scenario 属自然终态不重连（方案 A），
 * 因此本文件的 fleet 级时序验证使用长 duration 的进行中 Scenario 承载 join 步骤，
 * 让掉线发生在 Scenario 进行中——这正是生产中 200 Bot 密集连接时的真实形态。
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
    async flush(times = 3) {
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

function joinScenario() {
  return scenario([
    step('spawn', 'wait_spawn', { timeoutMs: 60_000 }),
    step('join', 'send_command', { command: '/join room', timeoutMs: 10_000, maxAttempts: 5 }),
  ])
}

/**
 * 进行中场景：join 完成后还有长 wait 兜底，掉线时 Scenario 处于进行中，
 * 掉线重连后 runner 从头重跑（resumeStepId 缺省）——wait_spawn 的等待行为可观测。
 */
function inflightJoinScenario() {
  return scenario([
    step('spawn', 'wait_spawn', { timeoutMs: 60_000 }),
    step('join', 'send_command', { command: '/join room', timeoutMs: 10_000, maxAttempts: 5 }),
    step('hold', 'wait', { durationMs: 600_000, timeoutMs: 601_000 }),
  ])
}

test('①掉线后 spawned 复位：重连 wait_spawn 不再瞬间跳过，新连接 spawn 前 join 不发送', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('join-bot', { scenario: inflightJoinScenario() })],
  })
  await harness.flush()

  // 首次连接：spawn 后 join 正常发送，Scenario 进入长 wait 保持进行中。
  harness.bots[0].emit('spawn')
  await harness.flush()
  await harness.tick(harness.now)
  await harness.flush()
  assert.deepEqual(harness.bots[0].chats, ['/join room'], '首次 spawn 后 join 应发送')

  // 进行中掉线：spawned 必须复位（随后用重连后的行为证明）。
  harness.bots[0].emit('kicked', 'Timed out')
  await harness.flush()

  // 重连发起（退避 1s，jitter=0）：新 mcBot 建立但尚未 spawn。
  harness.advance(1_100)
  await harness.flush()
  assert.equal(harness.bots.length, 2, '进行中 Scenario 应自动重连')
  const reconnectBot = harness.bots[1]
  // 关键断言：新连接未 spawn 时不得发送 chat。
  // 修复前此处 spawned 残留 true，重跑的 wait_spawn 被瞬间跳过，join 立刻 chat 撞上 PLAY 未就绪。
  await harness.tick(harness.now)
  await harness.flush()
  assert.equal(reconnectBot.chats.length, 0, '新连接未 spawn 前不得发送任何 chat')

  // 重跑 wait_spawn 必须处于等待状态而非被跳过：重启后的 join 事件不得出现。
  const eventsAfterReconnect = actionEvents(harness.events, 'join-bot')
    .filter((event) => event.action.stepId === 'join')
  // 首轮 join 的 running+succeeded 各 1 条；重连重跑后若 wait_spawn 被跳过会立刻新增 join 事件。
  assert.equal(eventsAfterReconnect.length, 2, '重连未 spawn 前 join 不得重启')

  // 新连接 spawn 后：wait_spawn 通过，join 在新连接上发送。
  reconnectBot.emit('spawn')
  await harness.flush()
  await harness.tick(harness.now)
  await harness.flush()
  assert.deepEqual(reconnectBot.chats, ['/join room'], '新连接 spawn 后 join 必须发送')
})

test('①掉线路径覆盖：end 与 error 同样复位 spawned', async () => {
  for (const eventName of ['end', 'error']) {
    const harness = createFleetHarness()
    harness.fleet.handleCommand({
      cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
      bots: [assignment(`join-${eventName}`, { scenario: inflightJoinScenario() })],
    })
    await harness.flush()
    harness.bots[0].emit('spawn')
    await harness.flush()
    await harness.tick(harness.now)
    await harness.flush()
    assert.equal(harness.bots[0].chats.length, 1)

    if (eventName === 'error') harness.bots[0].emit('error', new Error('read ECONNRESET'))
    else harness.bots[0].emit('end')
    await harness.flush()

    harness.advance(1_100)
    await harness.flush()
    assert.equal(harness.bots.length, 2, `${eventName} 后应自动重连`)
    const reconnectBot = harness.bots[1]
    await harness.tick(harness.now)
    await harness.flush()
    assert.equal(reconnectBot.chats.length, 0, `${eventName} 重连后未 spawn 不得发送 chat`)

    reconnectBot.emit('spawn')
    await harness.flush()
    await harness.tick(harness.now)
    await harness.flush()
    assert.equal(reconnectBot.chats.length, 1, `${eventName} 重连 spawn 后 join 必须发送`)
  }
})

test('②resume 直指 join 时未 spawn 不发送，spawn 后补发（掉线重连全链路）', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    // 直接 resume 到 join（模拟 CP retry-failed fromStepId=join 绕过 wait_spawn），
    // 尾部挂长 wait 保持 Scenario 进行中以便掉线后能自动重连。
    bots: [assignment('resume-join', {
      scenario: inflightJoinScenario(),
      resumeStepId: 'join',
    })],
  })
  await harness.flush()

  // 初始连接未 spawn：即便 resume 直指 join，③的等待逻辑也不得发送。
  await harness.tick(harness.now)
  await harness.flush()
  assert.equal(harness.bots[0].chats.length, 0, 'resume 到 join 但未 spawn 时不得发送')

  // spawn 后补发成功。
  harness.bots[0].emit('spawn')
  await harness.flush()
  await harness.tick(harness.now)
  await harness.flush()
  assert.deepEqual(harness.bots[0].chats, ['/join room'], 'spawn 后 join 补发')

  // 掉线→重连→再次 resume 到 join：未 spawn 时依然不得发送（spawned 复位生效）。
  harness.bots[0].emit('end')
  await harness.flush()
  harness.advance(1_100)
  await harness.flush()
  const reconnectBot = harness.bots[1]
  await harness.tick(harness.now)
  await harness.flush()
  assert.equal(reconnectBot.chats.length, 0, '重连 resume 到 join 但未 spawn 时不得发送')

  reconnectBot.emit('spawn')
  await harness.flush()
  await harness.tick(harness.now)
  await harness.flush()
  assert.equal(reconnectBot.chats.length, 1, '重连 spawn 后 join 正常发送')
})

test('②能力层单测：spawned=false 时 join 步骤不得启动', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('cap-bot', { scenario: joinScenario() })],
  })
  await harness.flush()

  // 连接存在但从未 spawn：未 emit spawn 直接 tick，join 不得出现在动作事件里且 mcBot 无 chat 记录。
  await harness.tick(harness.now)
  await harness.flush()
  assert.equal(harness.bots[0].chats.length, 0)
  const joinEvents = actionEvents(harness.events, 'cap-bot').filter((event) => event.action.stepId === 'join')
  assert.equal(joinEvents.length, 0, '未 spawn 时 join 步骤不得启动')
})

test('③send_command 未 spawn 时 start 返回 running 等待，spawn 后由 tick 补发', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([step('send', 'send_command', { command: '/join {{botUuid}}', timeoutMs: 10_000 })]),
  })
  // 默认 spawned=false：start 不得调 chat、不得抛错，而是 running 等待。
  const runner = new ScenarioRunner(options)
  await runner.start()
  assert.equal(events[0].status, 'running')
  assert.equal(capabilities.chats.length, 0, '未 spawn 不得调 chat')

  // 等待期间 tick 仍然 running，不超时不失败。
  await runner.tick(capabilities.now())
  assert.equal(events.at(-1).status, 'running')
  assert.equal(capabilities.chats.length, 0)

  // spawn 后 tick 补发并成功。
  capabilities.spawned = true
  await runner.tick(capabilities.now())
  assert.equal(capabilities.chats.length, 1)
  assert.equal(capabilities.chats[0], '/join bot-1')
  assert.equal(events.at(-1).status, 'succeeded')
})

test('③send_command 等待 spawn 超时产出 CONNECT_TIMEOUT 而非 ACTION_INTERNAL_ERROR', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([step('send', 'send_command', { command: '/join x', timeoutMs: 500, maxAttempts: 1 })]),
  })
  const runner = new ScenarioRunner(options)
  await runner.start()
  capabilities.advance(500)
  await runner.tick(capabilities.now())
  assert.equal(events.at(-1).status, 'timed_out')
  assert.equal(events.at(-1).errorCode, 'CONNECT_TIMEOUT')
  assert.equal(capabilities.chats.length, 0, '全程未 spawn 不得发送')
})

test('③send_command 已 spawn 时保持同步发送语义（行为不回归）', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([step('send', 'send_command', { command: '/join x' })]),
  })
  capabilities.spawned = true
  const runner = new ScenarioRunner(options)
  await runner.start()
  assert.equal(capabilities.chats.length, 1, '已 spawn 时 start 必须同步发送')
  assert.equal(events.at(-1).status, 'succeeded')
})

test('①与顶号终态修复正交：duplicate_login 终态后 spawned 复位不影响 terminal 判定', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('dup-bot', { scenario: inflightJoinScenario() })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()

  // 顶号踢出：终态不再重连；spawned 复位不得让终态实例复活或影响状态上报。
  harness.bots[0].emit('kicked', 'You logged in from another location')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, 1, '顶号终态不得重连')
  const snap = harness.fleet.snapshots().find((item) => item.id === 'dup-bot')
  assert.equal(snap.status, 'error')
  assert.equal(snap.errorCode, 'duplicate_login')
})

test('①Scenario 终态后掉线不重连的判定不受 spawned 复位影响', async () => {
  const harness = createFleetHarness()
  harness.fleet.handleCommand({
    cmd: 'create-bots', requestId: 'r1', batchId: 'b1', idempotencyKey: 'k1',
    bots: [assignment('done-bot', {
      scenario: scenario([step('wait', 'wait', { durationMs: 100, timeoutMs: 1_000 })]),
    })],
  })
  await harness.flush()
  harness.bots[0].emit('spawn')
  await harness.flush()
  await harness.tick(2_000)
  await harness.flush()
  // 确认 Scenario 已成功终态。
  const terminal = actionEvents(harness.events, 'done-bot').at(-1)
  assert.equal(terminal?.action.status, 'succeeded')

  // 终态后掉线：spawned 复位照样发生，但重连决策只看 terminalOutcome，不得重连。
  harness.bots[0].emit('end')
  await harness.flush()
  harness.advance(120_000)
  await harness.flush()
  assert.equal(harness.bots.length, 1, 'Scenario 终态后不得自动重连')
  const snap = harness.fleet.snapshots().find((item) => item.id === 'done-bot')
  assert.equal(snap.errorCode, 'scenario_completed')
})

test('②runner 透传结构化 errorCode：CHAT_NOT_READY 不被包装成 ACTION_INTERNAL_ERROR', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([step('send', 'send_command', { command: '/join x', maxAttempts: 1 })]),
  })
  capabilities.spawned = true
  // 能力层抛出带 errorCode 的结构化错误（模拟 fleet 的 ChatNotReadyError）。
  const structured = new Error('聊天通道尚未就绪')
  structured.errorCode = 'CHAT_NOT_READY'
  capabilities.chatError = structured
  const runner = new ScenarioRunner(options)
  await runner.start()
  assert.equal(events.at(-1).status, 'failed')
  assert.equal(events.at(-1).errorCode, 'CHAT_NOT_READY', '结构化错误码必须原样透传')

  // 无码异常仍然包装为 ACTION_INTERNAL_ERROR。
  const plain = runnerOptions({
    scenario: scenario([step('send', 'send_command', { command: '/join x', maxAttempts: 1 })]),
  })
  plain.capabilities.spawned = true
  plain.capabilities.chatError = new TypeError('bot._client.chat is not a function')
  const plainRunner = new ScenarioRunner(plain.options)
  await plainRunner.start()
  assert.equal(plain.events.at(-1).errorCode, 'ACTION_INTERNAL_ERROR')
})
