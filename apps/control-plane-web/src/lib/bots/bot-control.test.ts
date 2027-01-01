import { describe, it, expect } from 'vitest'
import type { TFunction } from 'i18next'
import { batchReceipt, managed, normalizedTarget, validTarget } from './bot-control'

describe('独立 Bot 控制', () => {
  it('两种压测关联均不可接管，缺少旧字段的独立 Bot 可操作', () => {
    expect(managed({ kind: 'persistent', stressSessionId: 2 })).toBe(true)
    expect(managed({ loadBatchId: 12 })).toBe(true)
    expect(managed({ kind: 'temporary' })).toBe(true)
    expect(managed({})).toBe(false)
  })
  it('校验玩家和路径，切回无目标行为显式清空旧值', () => {
    expect(validTarget('follow', 'Player_2')).toBe(true)
    expect(validTarget('follow', '')).toBe(false)
    expect(validTarget('follow', 'a b')).toBe(false)
    expect(validTarget('guard', '')).toBe(true)
    expect(validTarget('guard', '10,64,1;2,3,4')).toBe(false)
    expect(validTarget('patrol', '-1.5, 64, 2;4,66,3')).toBe(true)
    for (const v of ['', '1,2', '1,2,NaN', '1,2,3;', '30000001,1,1']) expect(validTarget('patrol', v)).toBe(false)
    expect(normalizedTarget('idle', 'Player')).toBe('')
    expect(normalizedTarget('patrol', '-1, 64, 1; 2, 64,3')).toBe('-1,64,1;2,64,3')
  })
  it('有失败、跳过、空回执或漏项时不报成功', () => {
    const t = ((k: string) => k) as TFunction
    const result = { action: 'stop', requested: 1, succeeded: 1, failed: 0, skipped: 0, errors: [] }
    expect(batchReceipt(t, result, 1).ok).toBe(true)
    expect(batchReceipt(t, result, 2).ok).toBe(false)
    expect(batchReceipt(t, { ...result, skipped: 1 }).ok).toBe(false)
    expect(batchReceipt(t, { ...result, requested: 0, succeeded: 0 }).ok).toBe(false)
    expect(batchReceipt(t, { ...result, succeeded: 0, failed: 1, errors: [{ botId: 4, error: 'worker offline' }] }).message).toContain('worker offline')
  })
})
