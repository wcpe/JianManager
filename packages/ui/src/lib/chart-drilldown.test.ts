/** chart-drilldown 纯逻辑：主值选取与钉住状态机。 */
import { describe, expect, it } from 'vitest'

import { crosshairPrimaryValue, nextPinnedTs } from './chart-drilldown'

describe('crosshairPrimaryValue 横线主值选取', () => {
  it('取第一条非缺测序列的值（多序列只画一条横线避免量纲互糊）', () => {
    const v = crosshairPrimaryValue({
      ts: '2026-01-01T00:00:00Z',
      entries: [
        { key: 'a', name: 'A', value: null },
        { key: 'b', name: 'B', value: 42 },
        { key: 'c', name: 'C', value: 7 },
      ],
    })
    expect(v).toEqual({ key: 'b', value: 42 })
  })

  it('全部缺测时返回 null（横线不画）', () => {
    const v = crosshairPrimaryValue({
      ts: '2026-01-01T00:00:00Z',
      entries: [
        { key: 'a', name: 'A', value: null },
        { key: 'b', name: 'B', value: null },
      ],
    })
    expect(v).toBeNull()
  })

  it('NaN 不算有效值（格式化层语义一致）', () => {
    const v = crosshairPrimaryValue({
      ts: '2026-01-01T00:00:00Z',
      entries: [{ key: 'a', name: 'A', value: Number.NaN }],
    })
    expect(v).toBeNull()
  })
})

describe('nextPinnedTs 钉住状态机', () => {
  it('未钉时点击 → 钉住该时刻', () => {
    expect(nextPinnedTs(null, 't1')).toBe('t1')
  })

  it('已钉时点另一时刻 → 钉子移动（对比阅读不需先解除）', () => {
    expect(nextPinnedTs('t1', 't2')).toBe('t2')
  })

  it('已钉时点同一时刻 → 解除（toggle）', () => {
    expect(nextPinnedTs('t1', 't1')).toBeNull()
  })
})
