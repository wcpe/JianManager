import { describe, expect, it } from 'vitest'
import { customEndpoint, targetGate } from './target-gate'

describe('Bot 目标与引擎可用性分离', () => {
  it('不把空值、同一主机的大小写或尾点视为自定义连接', () => {
    expect(customEndpoint(' PLAY.EXAMPLE. ', 25565, 'play.example', 25565)).toBe(false)
    expect(customEndpoint('', 25565, 'server.example', 25565)).toBe(false)
    expect(customEndpoint('play.example', 25566, 'play.example', 25565)).toBe(true)
    expect(customEndpoint('other.example', 25565, 'play.example', 25565)).toBe(true)
  })
  it('等待状态，拒绝默认停服连接，只放行明确改址或正常运行目标', () => {
    expect(targetGate(undefined, true)).toBe('unknown')
    for (const status of ['STOPPED', 'CRASHED', 'STARTING', 'STOPPING', 'DAMAGED']) {
      expect(targetGate(status, false)).toBe('blocked')
    }
    expect(targetGate('STOPPED', true)).toBe('custom')
    expect(targetGate('RUNNING', false)).toBe('running')
  })
})
