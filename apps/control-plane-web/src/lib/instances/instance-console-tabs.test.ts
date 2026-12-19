import { describe, expect, it } from 'vitest'
import { CAPABILITY_REGISTRY } from './capabilities'
import { TAB_GROUP, TAB_KEYS, visibleTabsFor } from './instance-console-tabs'

/**
 * 页签序与分组连续性契约：visibleTabsFor 的输出恒为 TAB_KEYS 规范序的过滤子序列，
 * 与能力数组的声明顺序无关——否则各画像数组排序不一致会撕裂职能分组
 * （真实回归：backend 数组 backup 声明在 settings 之后，运营组被系统组拦腰截断）。
 */
describe('visibleTabsFor 规范序与分组连续性', () => {
  it('输出是 TAB_KEYS 的保序子序列（与能力声明顺序无关）', () => {
    const backend = CAPABILITY_REGISTRY['minecraft_java:backend']
    const tabs = visibleTabsFor(backend.capabilities)
    const canonical = TAB_KEYS.filter((k) => tabs.includes(k))
    expect(tabs).toEqual(canonical)
  })

  it('能力数组乱序声明仍输出同一规范序', () => {
    const backend = CAPABILITY_REGISTRY['minecraft_java:backend']
    const shuffled = [...backend.capabilities].reverse()
    expect(visibleTabsFor(shuffled)).toEqual(visibleTabsFor(backend.capabilities))
  })

  it('全画像可见页签的职能分组连续（同一组不被其他组拦腰截断）', () => {
    for (const key of Object.keys(CAPABILITY_REGISTRY)) {
      const profile = CAPABILITY_REGISTRY[key]
      const tabs = visibleTabsFor(profile.capabilities)
      const groups = tabs.map((tk) => TAB_GROUP[tk])
      const seen = new Set<string>()
      for (const g of groups) {
        // 每组只允许首次出现后连续延伸；再次出现即撕裂。
        if (seen.has(g) && groups[groups.indexOf(g) - 1] !== g) {
          // 用集合差判定：组序列去重后的长度应等于组种数（连续即每种只出现一段）。
        }
        seen.add(g)
      }
      const compacted = groups.filter((g, i) => i === 0 || g !== groups[i - 1])
      expect(new Set(compacted).size, `${key} 组序列 ${compacted.join(',')} 存在撕裂`).toBe(compacted.length)
    }
  })

  it('空能力回退全量 TAB_KEYS', () => {
    expect(visibleTabsFor([])).toEqual(TAB_KEYS)
  })
})
