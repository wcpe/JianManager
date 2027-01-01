import { describe, expect, it } from 'vitest'
import { hasJar, readJarReceipt, validHistory, validIdentity, validScope } from './gitOpsJars'

const lock = { jarLockId: '1'.repeat(64), jarLockDigest: '2'.repeat(64) }
const target = { id: 9, batchId: 3, targetId: 7, state: 'activated', retryCount: 0, createdAt: '', updatedAt: '',
  expectedDigest: '4'.repeat(64), appliedDigest: '4'.repeat(64) }
const activation = { ...lock, targetId: 7, configDigest: target.appliedDigest, plugin: 'Example', version: '2.0+stable',
  sha256: '5'.repeat(64), generation: '6'.repeat(64), state: 'activated' }
const batch = { id: 3, createdBy: 1, createdAt: '', updatedAt: '', uuid: 'example', manifestId: '2', mode: 'approval', state: 'succeeded',
  ...lock, jarPlugin: activation.plugin, jarVersion: activation.version, jarSha256: activation.sha256, jarReceipt: JSON.stringify(activation) }

describe('联合交付回执', () => {
  it('核对锁、插件、配置、目标及进程代次', () => {
    expect(readJarReceipt(batch, [target])).toEqual(activation)
    expect(readJarReceipt(batch, [target, target])).toBeUndefined()
    expect(readJarReceipt({ ...batch, jarReceipt: 'bad' }, [target])).toBeUndefined()
    expect(readJarReceipt({ ...batch, state: 'failed' }, [target])).toBeUndefined()
    expect(readJarReceipt({ ...batch, jarLockDigest: undefined }, [target])).toBeUndefined()
  })

  it.each([
    { state: 'pending' }, { targetId: 8 }, { configDigest: '0'.repeat(64) }, { plugin: 'Other' },
    { version: 'old' }, { sha256: '0'.repeat(64) }, { generation: '' }, { jarLockDigest: '0'.repeat(64) },
    { jarLockId: '0'.repeat(64) },
  ])('运行证据不匹配时不显示激活 %j', changed => {
    expect(readJarReceipt({ ...batch, jarReceipt: JSON.stringify({ ...activation, ...changed }) }, [target])).toBeUndefined()
  })

  it.each([
    { targetId: 9 }, { batchId: 9 }, { state: 'readback_ok' }, { currentStep: 'activate' },
    { expectedDigest: '' }, { appliedDigest: '0'.repeat(64) },
  ])('交付证据不匹配时不显示激活 %j', changed => {
    expect(readJarReceipt(batch, [{ ...target, ...changed }])).toBeUndefined()
  })

  it('审批与回退只接受范围明确的来源', () => {
    const history = { environment: 'test', targetIds: [7], historyDeliveryId: 3, ...lock }
    expect(hasJar({})).toBe(false)
    expect(validHistory(history)).toBe(true)
    expect(validHistory({ ...history, environment: 'prod' })).toBe(false)
    expect(validHistory({ ...history, targetIds: [7, 8] })).toBe(false)
    expect(validHistory({ ...history, historyDeliveryId: undefined })).toBe(false)
    expect(validScope({ manifestId: '2', targetIds: [7], ...activation })).toBe(true)
    expect(validScope({ manifestId: '2', targetIds: [7], ...lock })).toBe(false)
    expect(validScope({ manifestId: '2', targetIds: [7, 8], ...lock })).toBe(false)
    expect(validScope({ manifestId: '2', targetIds: [7], jarLockId: lock.jarLockId })).toBe(false)
    expect(validScope({ manifestId: '2', targetIds: [] })).toBe(false)
    expect(validIdentity({ ...activation, plugin: '../private' })).toBe(false)
    expect(validIdentity({ ...activation, version: 'invalid/example' })).toBe(false)
  })
})
