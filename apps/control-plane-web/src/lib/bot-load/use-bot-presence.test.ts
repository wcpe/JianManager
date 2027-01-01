import { describe, expect, it } from 'vitest'
import { presenceIndex } from './use-bot-presence'

const bot = { instanceId: 1, name: 'Ops001', status: 'connected' }
const target = { instanceId: 1, instanceName: 'zone', available: true }
const other = { instanceId: 2, instanceName: 'lobby', available: true }
const here = { name: 'ops001', ...target }
const there = { name: 'ops001', ...other }

describe('Bot 的 Worker 状态与子服名册', () => {
  it('区分已到服、在大厅、同名冲突、未观测和离线', () => {
    const lookup = (players: typeof here[]) => presenceIndex({ players, backends: [target, other] })
    expect(lookup([here])(bot)).toEqual({ state: 'arrived', name: 'zone' })
    expect(lookup([there])(bot)).toEqual({ state: 'elsewhere', name: 'lobby' })
    expect(lookup([there, here])(bot)).toEqual({ state: 'ambiguous' })
    expect(lookup([])(bot)).toEqual({ state: 'unseen' })
    expect(lookup([here])({ ...bot, status: 'stopped' })).toBeNull()
    expect(lookup([here])({ ...bot, name: 'nick', username: 'Ops001' })?.state).toBe('arrived')
  })
  it('探针离线或只有抽样时不能宣称目标服没有玩家', () => {
    expect(presenceIndex()(bot)?.state).toBe('unknown')
    for (const backend of [{ ...target, available: false }, { ...target, rosterIncomplete: true }]) {
      expect(presenceIndex({ players: [], backends: [backend] })(bot)?.state).toBe('incomplete')
    }
  })
})
