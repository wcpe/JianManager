import { describe, expect, it, vi } from 'vitest'
import { forSelection, type GameSnapshot, type GameStep } from '@/api/botGame'
import type { BotInfo } from '@/api/bots'
import { actionSummary, defaultStep, kinds, movementQueue, validStep, walkInput } from './test-steps'

describe('独立 Bot 测试方案', () => {
  it('可编辑动作与计划一一对应，导入不能包含隐藏动作或过期窗口', () => {
    for (const kind of kinds) {
      const s = defaultStep(kind)
      if (kind === 'chat' || kind === 'command') s.params!.text = 'list'
      if (kind === 'log' || kind === 'wait_message') s.text = 'ok'
      if (kind === 'switch_server' || kind === 'wait_server') s.serverId = 3
      expect([s].every(validStep), kind).toBe(true)
    }
    for (const step of [
      { ...defaultStep('wait_ready'), params: { action: 'jump' } },
      { ...defaultStep('attack'), params: { action: 'command', text: '/list' } },
      { ...defaultStep('chat'), params: { action: 'chat', text: '/list' } },
      { ...defaultStep('click_slot'), params: { action: 'click_slot', windowId: 2, slot: 1, button: 0 } },
      { ...defaultStep('dig'), params: { ...defaultStep('dig').params, x: 1.2 } },
      { ...defaultStep('assert_position'), params: { action: 'move_to' } },
      { ...defaultStep('wait'), timeoutMs: 1 },
    ] as GameStep[]) expect([step].every(validStep)).toBe(false)
  })
  it('容器点击依赖等待窗口，下线后禁止追加步骤', () => {
    const click = { ...defaultStep('click_slot'), container: true }
    expect([click].every(validStep)).toBe(false)
    expect([defaultStep('wait_window'), click].every(validStep)).toBe(true)
    expect([defaultStep('wait_window'), defaultStep('close_window'), click].every(validStep)).toBe(false)
    expect([defaultStep('disconnect'), defaultStep('connect')].every(validStep)).toBe(false)
    expect(actionSummary({ action: 'click_slot', slot: 0, button: 1, windowId: 2 }, k => k)).toBe('right · window #2 · slot 0')
  })
  it('最后一个脉冲仍在等待时松手，停止操作在其结束后执行一次', async () => {
    const queue = movementQueue()
    const order: string[] = []
    let release!: () => void
    const pending = new Promise<void>(resolve => { release = resolve })
    const pulse = queue.send(async () => { order.push('walk'); await pending; order.push('ack') })
    const halt = queue.send(async () => { order.push('stop') })
    await Promise.resolve()
    expect(queue.busy()).toBe(true)
    expect(order).toEqual(['walk'])
    release()
    await Promise.all([pulse, halt])
    expect(order).toEqual(['walk', 'ack', 'stop'])
    expect(queue.busy()).toBe(false)
  })

  it('方向按视角旋转，未知按键停止', () => {
    const state = { x: 2, y: 65, z: 1, yaw: 0 } as GameSnapshot
    expect(walkInput(state, 'KeyW')).toMatchObject({ x: 2, y: 65, z: 4 })
    expect(walkInput({ ...state, yaw: 90 }, 'KeyW').x).toBeCloseTo(-1)
    expect(walkInput(state, 'KeyA').x).toBeCloseTo(5)
    expect(walkInput(state, 'KeyD').x).toBeCloseTo(-1)
    expect(walkInput(state, 'Escape')).toEqual({ action: 'stop' })
  })
  it('多选时拒绝混选或重复目标，部分失败只报对应成员', async () => {
    const a = { id: 1, name: 'Alpha' } as BotInfo
    const b = { id: 2, name: 'Beta' } as BotInfo
    const op = vi.fn(async (bot: BotInfo) => { if (bot.id === 2) throw Error() })
    await expect(forSelection([a, { ...b, stressSessionId: 1 }], op, 'failed')).rejects.toThrow()
    await expect(forSelection([a, a], op, 'failed')).rejects.toThrow()
    expect(op).not.toHaveBeenCalled()
    expect(await forSelection([a, b], op, 'failed')).toEqual(['Beta · failed'])
    expect(op).toHaveBeenCalledTimes(2)
  })
})
