import assert from 'node:assert/strict'
import test from 'node:test'

import { ScenarioRunner } from '../../dist/scenario/runner.js'
import { FakeScenarioCapabilities, runnerOptions, scenario, step } from './helpers.mjs'

test('wait_spawn 已 spawn 立即成功，spawn 后成功，end/kicked 前失败 CONNECT_ENDED', async () => {
  const readyCapabilities = new FakeScenarioCapabilities()
  readyCapabilities.spawned = true
  const ready = runnerOptions({
    capabilities: readyCapabilities,
    scenario: scenario([step('spawn', 'wait_spawn')]),
  })
  const readyRunner = new ScenarioRunner(ready.options)
  await readyRunner.start()
  assert.deepEqual(ready.events.map((event) => event.status), ['running', 'succeeded'])

  const delayed = runnerOptions({ scenario: scenario([step('spawn', 'wait_spawn')]) })
  const delayedRunner = new ScenarioRunner(delayed.options)
  await delayedRunner.start()
  delayed.capabilities.spawned = true
  await delayedRunner.tick(delayed.capabilities.now())
  assert.equal(delayed.events.at(-1).status, 'succeeded')

  const ended = runnerOptions({ scenario: scenario([step('spawn', 'wait_spawn')]) })
  const endedRunner = new ScenarioRunner(ended.options)
  await endedRunner.start()
  ended.capabilities.endedReason = 'kicked'
  await endedRunner.connectionEnded('kicked')
  assert.equal(ended.events.at(-1).status, 'failed')
  assert.equal(ended.events.at(-1).errorCode, 'CONNECT_ENDED')
})

test('wait 仅随集中时钟推进且不提前完成', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([step('wait', 'wait', { durationMs: 250 })]),
  })
  const runner = new ScenarioRunner(options)
  await runner.start()
  capabilities.advance(249)
  await runner.tick(capabilities.now())
  assert.equal(events.at(-1).status, 'running')
  capabilities.advance(1)
  await runner.tick(capabilities.now())
  assert.equal(events.at(-1).status, 'succeeded')
})

test('send_command 展开白名单变量并复用 UUID correlationToken', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([
      step('send', 'send_command', { command: '/join {{botName}} {{botUuid}} {{runId}} {{cohortKey}} {{correlationToken}}' }),
      step('probe', 'wait_probe_event', { event: 'room_joined' }),
    ]),
  })
  // send_command 现在只在当前连接周期已 spawn 后发送；本测试测模板与 token 语义，显式置 spawn。
  capabilities.spawned = true
  const runner = new ScenarioRunner(options)
  await runner.start()

  assert.equal(capabilities.chats.length, 1)
  assert.match(capabilities.chats[0], /^\/join BotOne bot-1 run-1 combat /)
  assert.match(events[1].correlationToken, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i)
  assert.equal(events[1].correlationToken, events[2].correlationToken)
})

test('send_command retry 生成新 UUID，同一 attempt 内保持 token 不变', async () => {
  const run = runnerOptions({
    scenario: scenario([step('send', 'send_command', {
      command: '/join {{correlationToken}}', maxAttempts: 2, retryBackoffMs: 10,
    })]),
  })
  // 已 spawn：让 chat 直达能力层，由注入的 chatError 驱动首次失败。
  run.capabilities.spawned = true
  run.capabilities.chatError = new Error('first failed')
  const runner = new ScenarioRunner(run.options)
  await runner.start()
  const firstToken = run.events[0].correlationToken
  run.capabilities.chatError = null
  run.capabilities.advance(10)
  await runner.tick(run.capabilities.now())
  const secondRunning = run.events.findLast((event) => event.status === 'running')
  const secondSucceeded = run.events.findLast((event) => event.status === 'succeeded')

  assert.match(firstToken, /^[0-9a-f-]{36}$/i)
  assert.match(secondRunning.correlationToken, /^[0-9a-f-]{36}$/i)
  assert.notEqual(secondRunning.correlationToken, firstToken)
  assert.equal(secondSucceeded.correlationToken, secondRunning.correlationToken)
})

test('send_command 对未知变量、缺值和 chat 异常统一结构化失败', async () => {
  for (const [command, configure] of [
    ['/join {{unknown}}', () => {}],
    ['/join {{roomKey}}', () => {}],
    ['/join ok', (capabilities) => { capabilities.chatError = new Error('chat failed') }],
  ]) {
    const { options, capabilities, events } = runnerOptions({
      scenario: scenario([step('send', 'send_command', { command })]),
    })
    // 已 spawn：让流程直达 chat 调用点，三条失败路径分别覆盖模板与能力层异常。
    capabilities.spawned = true
    configure(capabilities)
    const runner = new ScenarioRunner(options)
    await runner.start()
    assert.equal(events.at(-1).status, 'failed')
    assert.equal(events.at(-1).errorCode, 'ACTION_INTERNAL_ERROR')
  }
})

test('wait_probe_event 只接受完整关联与 eventType，重复和迟到安全跳过', async () => {
  const { options, events } = runnerOptions({
    scenario: scenario([
      step('probe', 'wait_probe_event', { event: 'room_joined' }),
      step('after-probe', 'wait', { durationMs: 100 }),
    ]),
  })
  const runner = new ScenarioRunner(options)
  await runner.start()
  const running = events[0]
  assert.deepEqual(running.result, { type: 'waiting', wait: 'external', eventType: 'room_joined' })

  const base = {
    signalId: 'signal-1', botId: 'bot-1', sessionId: 'run-1', generation: 3,
    actionRunId: running.actionRunId, stepId: 'probe', correlationToken: running.correlationToken,
    type: 'probe', payload: { eventType: 'room_joined', value: 1 },
  }
  for (const override of [
    { sessionId: 'wrong-run' }, { botId: 'wrong-bot' }, { generation: 4 },
    { actionRunId: '00000000-0000-4000-8000-999999999999' }, { correlationToken: 'wrong-token' },
    { type: 'probe', payload: { eventType: 'wrong' } },
  ]) {
    const result = await runner.signal({ ...base, signalId: `bad-${Object.keys(override).join('-')}-${JSON.stringify(override)}`, ...override })
    assert.equal(result.skipped, true)
    assert.ok(result.errorCode)
  }
  assert.equal(events.filter((event) => event.status === 'succeeded').length, 0)
  const rejected = { ...base, signalId: 'rejected-replay', correlationToken: 'wrong-token' }
  const firstRejected = await runner.signal(rejected)
  const replayedRejected = await runner.signal(rejected)
  assert.equal(firstRejected.accepted, false)
  assert.equal(replayedRejected.accepted, false)
  assert.equal(replayedRejected.errorCode, firstRejected.errorCode)

  const accepted = await runner.signal(base)
  const duplicate = await runner.signal(base)
  const late = await runner.signal({ ...base, signalId: 'signal-late' })
  assert.equal(accepted.accepted, true)
  assert.equal(duplicate.skipped, true)
  assert.equal(late.skipped, true)
  assert.equal(events.filter((event) => event.status === 'succeeded').length, 1)
})

test('barrier 上报 Go 兼容 arrived 载荷并按 round/releaseAt 等待且不提前推进', async () => {
  const { options, capabilities, events } = runnerOptions({
    scenario: scenario([step('barrier', 'barrier', {
      key: 'ready', release: { type: 'percent', value: 99 }, timeoutPolicy: 'fail', timeoutMs: 5_000,
    })]),
    stageIndex: 2,
  })
  const runner = new ScenarioRunner(options)
  await runner.start()
  const running = events[0]
  assert.deepEqual(running.result, {
    type: 'barrier-arrived', stageIndex: 2, cohortKey: 'combat', barrierKey: 'ready', round: 1,
    release: { type: 'percent', value: 99 }, timeoutPolicy: 'fail', deadlineUnixMs: 6_000,
  })

  const base = {
    signalId: 'release-1', botId: 'bot-1', sessionId: 'run-1', generation: 3,
    actionRunId: running.actionRunId, stepId: 'barrier', correlationToken: running.correlationToken,
    type: 'barrier-release', payload: { round: 1, releaseAtUnixMs: 1_500 },
  }
  const wrongRound = await runner.signal({ ...base, signalId: 'wrong-round', payload: { round: 2, releaseAtUnixMs: 1_500 } })
  assert.equal(wrongRound.skipped, true)
  const accepted = await runner.signal(base)
  assert.equal(accepted.accepted, true)
  capabilities.nowMs = 1_499
  await runner.tick(capabilities.now())
  assert.equal(events.at(-1).status, 'running')
  capabilities.nowMs = 1_500
  await runner.tick(capabilities.now())
  assert.equal(events.at(-1).status, 'succeeded')
})
