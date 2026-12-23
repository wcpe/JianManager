import assert from 'node:assert/strict'
import test from 'node:test'

import { ScenarioRunner } from '../../dist/scenario/runner.js'
import { parseScenarioRuntime } from '../../dist/scenario/types.js'
import { runnerOptions, scenario, step } from './helpers.mjs'

test('Scenario runtime 默认值与控制面一致', () => {
  const runtime = parseScenarioRuntime({
    key: 'all', percent: 100, seed: 7, botOrdinal: 1,
    steps: [
      { id: 'spawn', type: 'wait_spawn' },
      { id: 'wait', type: 'wait', durationMs: 1_000 },
      { id: 'send', type: 'send_command', command: '/join room' },
      { id: 'probe', type: 'wait_probe_event', event: 'room_joined' },
      { id: 'barrier', type: 'barrier', key: 'ready', release: { type: 'all' } },
      { id: 'move', type: 'move_to_and_wait', pos: { x: 0, y: 64, z: 0 }, radius: 2 },
      { id: 'find', type: 'find_entity', selector: { radius: 16 } },
      {
        id: 'attack', type: 'attack_until', selector: { radius: 16 }, attackIntervalMs: 600,
        stop: { durationMs: 1_000, damageAtLeast: 1 },
      },
      {
        id: 'roam', type: 'roam_in_area', durationMs: 1_000,
        area: { type: 'radius', center: { x: 0, y: 64, z: 0 }, radius: 2 },
      },
      { id: 'respawn', type: 'respawn_and_rejoin', entryStepId: 'spawn' },
    ],
  })
  const expected = {
    spawn: 30_000,
    wait: 3_600_000,
    send: 10_000,
    probe: 30_000,
    barrier: 60_000,
    move: 45_000,
    find: 30_000,
    attack: 3_600_000,
    roam: 3_600_000,
    respawn: 60_000,
  }
  for (const item of runtime.steps) {
    assert.equal(item.timeoutMs, expected[item.id], item.id)
    assert.equal(item.maxAttempts, 1, item.id)
    assert.equal(item.retryBackoffMs, 0, item.id)
    assert.equal(item.resumePolicy, 'restart_step', item.id)
  }
})

test('Scenario runtime 拒绝非法基础字段与重生引用', () => {
  const validStep = { id: 'wait', type: 'wait', durationMs: 1_000 }
  const base = { key: 'all', percent: 100, steps: [validStep] }
  for (const invalid of [
    { ...base, key: 'Bad' },
    { ...base, percent: 0 },
    { ...base, percent: 101 },
    { ...base, steps: [{ id: 'Bad', type: 'wait', durationMs: 1_000 }] },
    { ...base, steps: [validStep, validStep] },
    { ...base, steps: [{ ...validStep, timeoutMs: 99 }] },
    { ...base, steps: [{ ...validStep, timeoutMs: 3_600_001 }] },
    { ...base, steps: [{ ...validStep, timeoutMs: '1000' }] },
    { ...base, steps: [{ ...validStep, maxAttempts: 11 }] },
    { ...base, steps: [{ ...validStep, retryBackoffMs: -1 }] },
    { ...base, steps: [{ ...validStep, resumePolicy: 'bad' }] },
    {
      ...base,
      steps: Array.from({ length: 101 }, (_, index) => ({
        id: `s${index}`, type: 'wait', durationMs: 1_000,
      })),
    },
    {
      ...base,
      steps: [{ id: 'respawn', type: 'respawn_and_rejoin', entryStepId: 'missing' }],
    },
    {
      ...base,
      steps: [
        { id: 'a', type: 'respawn_and_rejoin', entryStepId: 'b' },
        { id: 'b', type: 'respawn_and_rejoin', entryStepId: 'a' },
      ],
    },
  ]) {
    assert.throws(() => parseScenarioRuntime(invalid))
  }
})

async function assertRuntimeStepRejected(stepObject) {
  const run = runnerOptions({ scenario: scenario([stepObject]) })
  const runner = new ScenarioRunner(run.options)
  await runner.start()
  const terminal = run.events.at(-1)
  assert.equal(terminal.status, 'failed', stepObject.type)
  assert.equal(terminal.errorCode, 'ACTION_INTERNAL_ERROR', stepObject.type)
}

test('Scenario 动作校验覆盖控制面边界', async () => {
  const cases = [
    step('send-empty', 'send_command', { command: '' }),
    step('send-long', 'send_command', { command: 'a'.repeat(257) }),
    step('send-newline', 'send_command', { command: '/say a\nb' }),
    step('wait-zero', 'wait', { durationMs: 0 }),
    step('probe-blank', 'wait_probe_event', { event: '   ' }),
    step('barrier-key', 'barrier', { key: 'Bad', release: { type: 'all' } }),
    step('barrier-all', 'barrier', { key: 'ready', release: { type: 'all', value: 1 } }),
    step('barrier-count', 'barrier', { key: 'ready', release: { type: 'count', value: 0 } }),
    step('barrier-percent', 'barrier', { key: 'ready', release: { type: 'percent', value: 101 } }),
    step('barrier-policy', 'barrier', { key: 'ready', release: { type: 'all' }, timeoutPolicy: 'bad' }),
    step('roam-small', 'roam_in_area', {
      durationMs: 1_000, area: { type: 'radius', center: { x: 0, y: 64, z: 0 }, radius: 0.4 },
    }),
    step('roam-large', 'roam_in_area', {
      durationMs: 1_000, area: { type: 'radius', center: { x: 0, y: 64, z: 0 }, radius: 257 },
    }),
    step('roam-pause', 'roam_in_area', {
      durationMs: 1_000, area: { type: 'radius', center: { x: 0, y: 64, z: 0 }, radius: 2 },
      pauseMs: { min: 10, max: 1 },
    }),
    step('roam-failures', 'roam_in_area', {
      durationMs: 1_000, area: { type: 'radius', center: { x: 0, y: 64, z: 0 }, radius: 2 },
      maxPathFailures: 101,
    }),
    step('move-small', 'move_to_and_wait', { pos: { x: 0, y: 64, z: 0 }, radius: 0.4 }),
    step('move-no-pos', 'move_to_and_wait', { radius: 2 }),
    step('move-probe', 'move_to_and_wait', {
      pos: { x: 0, y: 64, z: 0 }, radius: 2, requireProbeEvent: 'area_arrived',
    }),
    step('find-no-radius', 'find_entity', { selector: {} }),
    step('find-small', 'find_entity', { selector: { radius: 0.4 } }),
    step('find-types', 'find_entity', {
      selector: { radius: 16, types: Array.from({ length: 33 }, () => 'zombie') },
    }),
    step('find-regex', 'find_entity', { selector: { radius: 16, nameRegex: '[' } }),
    step('find-priority', 'find_entity', { selector: { radius: 16, priority: 'far' } }),
    step('attack-interval-low', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 99, stop: { durationMs: 1_000, damageAtLeast: 1 },
    }),
    step('attack-interval-high', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 5_001, stop: { durationMs: 1_000, damageAtLeast: 1 },
    }),
    step('attack-untrusted', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 600, stop: { durationMs: 1_000 },
    }),
    step('attack-window', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 600,
      stop: { durationMs: 1_000, minDamageEventsPerWindow: 1, evidenceWindowMs: 999 },
    }),
    step('attack-duration', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 600,
      stop: { durationMs: 999, minDamageEventsPerWindow: 1, evidenceWindowMs: 1_000 },
    }),
    step('attack-policy', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 600,
      stop: { durationMs: 1_000, damageAtLeast: 1, successPolicy: 'best' },
    }),
    step('attack-timeout', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 600, targetNotFoundTimeoutMs: -1,
      stop: { durationMs: 1_000, damageAtLeast: 1 },
    }),
    step('attack-respawn', 'attack_until', {
      selector: { radius: 16 }, attackIntervalMs: 600,
      stop: { durationMs: 1_000, damageAtLeast: 1 }, respawn: { maxAttempts: 1 },
    }),
  ]
  for (const stepObject of cases) await assertRuntimeStepRejected(stepObject)
})

test('Scenario 动作接受控制面边界值', async () => {
  const cases = [
    step('roam', 'roam_in_area', {
      durationMs: 1_000, area: { type: 'radius', center: { x: 0, y: 64, z: 0 }, radius: 0.5 },
      pauseMs: { min: 0, max: 0 }, maxPathFailures: 1,
    }),
    step('move', 'move_to_and_wait', { pos: { x: 0, y: 64, z: 0 }, radius: 256 }),
    step('find', 'find_entity', { selector: { radius: 0.5, priority: 'random' } }),
    step('attack', 'attack_until', {
      selector: { radius: 256 }, attackIntervalMs: 100, maxPathFailures: 100,
      stop: { durationMs: 1_000, minDamageEventsPerWindow: 1, evidenceWindowMs: 1_000 },
    }),
    step('attack-respawn', 'attack_until', {
      selector: { radius: 0.5 }, attackIntervalMs: 5_000,
      stop: { durationMs: 1_000, minClientAttackAttempts: 1 },
      respawn: { maxAttempts: 1_000, retryBackoffMs: 300_000, timeoutMs: 300_000 },
    }),
  ]
  for (const stepObject of cases) {
    const run = runnerOptions({ scenario: scenario([stepObject]) })
    const runner = new ScenarioRunner(run.options)
    await runner.start()
    assert.notEqual(run.events.at(-1).errorCode, 'ACTION_INTERNAL_ERROR', stepObject.id)
  }
})
