import { describe, it, expect } from 'vitest'
import {
  SIDEBAR_WIDTH_DEFAULT,
  SIDEBAR_WIDTH_MAX,
  SIDEBAR_WIDTH_MIN,
  clampSidebarWidth,
  widthFromPointer,
} from './sidebar-layout'

describe('sidebar-layout 宽度常量', () => {
  it('默认/最小/最大宽度符合设计契约', () => {
    expect(SIDEBAR_WIDTH_DEFAULT).toBe(246)
    expect(SIDEBAR_WIDTH_MIN).toBe(200)
    expect(SIDEBAR_WIDTH_MAX).toBe(420)
    expect(SIDEBAR_WIDTH_MIN).toBeLessThan(SIDEBAR_WIDTH_DEFAULT)
    expect(SIDEBAR_WIDTH_DEFAULT).toBeLessThan(SIDEBAR_WIDTH_MAX)
  })
})

describe('clampSidebarWidth', () => {
  it('区间内的值取整返回', () => {
    expect(clampSidebarWidth(246)).toBe(246)
    expect(clampSidebarWidth(300)).toBe(300)
    expect(clampSidebarWidth(245.6)).toBe(246)
    expect(clampSidebarWidth(245.4)).toBe(245)
  })

  it('边界值原样保留', () => {
    expect(clampSidebarWidth(SIDEBAR_WIDTH_MIN)).toBe(SIDEBAR_WIDTH_MIN)
    expect(clampSidebarWidth(SIDEBAR_WIDTH_MAX)).toBe(SIDEBAR_WIDTH_MAX)
  })

  it('低于最小或高于最大时夹到边界', () => {
    expect(clampSidebarWidth(0)).toBe(SIDEBAR_WIDTH_MIN)
    expect(clampSidebarWidth(199.9)).toBe(SIDEBAR_WIDTH_MIN)
    expect(clampSidebarWidth(-100)).toBe(SIDEBAR_WIDTH_MIN)
    expect(clampSidebarWidth(421)).toBe(SIDEBAR_WIDTH_MAX)
    expect(clampSidebarWidth(9999)).toBe(SIDEBAR_WIDTH_MAX)
  })

  it('非有限数回退默认宽度', () => {
    expect(clampSidebarWidth(Number.NaN)).toBe(SIDEBAR_WIDTH_DEFAULT)
    expect(clampSidebarWidth(Number.POSITIVE_INFINITY)).toBe(SIDEBAR_WIDTH_DEFAULT)
    expect(clampSidebarWidth(Number.NEGATIVE_INFINITY)).toBe(SIDEBAR_WIDTH_DEFAULT)
    // 运行时可能传入非数值（如脏持久值解析失败），同样回退默认。
    expect(clampSidebarWidth('300' as unknown as number)).toBe(SIDEBAR_WIDTH_DEFAULT)
  })
})

describe('widthFromPointer', () => {
  it('按横向位移增减宽度', () => {
    expect(widthFromPointer(246, 300, 340)).toBe(286)
    expect(widthFromPointer(300, 300, 260)).toBe(260)
    // 246 + (250 - 300) = 196 → 夹到最小宽度。
    expect(widthFromPointer(246, 300, 250)).toBe(SIDEBAR_WIDTH_MIN)
  })

  it('超出边界时夹到最小/最大', () => {
    expect(widthFromPointer(246, 300, 0)).toBe(SIDEBAR_WIDTH_MIN)
    expect(widthFromPointer(246, 300, 3000)).toBe(SIDEBAR_WIDTH_MAX)
  })

  it('零位移保持起始宽度', () => {
    expect(widthFromPointer(320, 100, 100)).toBe(320)
  })
})
