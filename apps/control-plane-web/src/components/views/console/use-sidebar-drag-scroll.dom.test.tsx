import { renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { useSidebarDragScroll } from './use-sidebar-drag-scroll'

describe('侧栏原生拖动滚动', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it.each([
    { edge: '下', y: 388, start: 0, sign: 1, first: 94.4 },
    { edge: '上', y: 12, start: 800, sign: -1, first: 100 },
  ])('$edge 边缘的首帧时间不晚于拖动事件时仍能持续滚动', ({ y, start, sign, first }) => {
    const list = document.createElement('div')
    vi.spyOn(list, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 240, 400))
    // jsdom 不做布局。模拟原生滚动容器在两端限制偏移量的行为。
    let top = start
    Object.defineProperty(list, 'scrollTop', {
      get: () => top,
      set: (value: number) => { top = Math.max(0, Math.min(800, value)) },
    })
    const frames = new Map<number, FrameRequestCallback>()
    let id = 0
    vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
      frames.set(++id, callback)
      return id
    })
    vi.stubGlobal('cancelAnimationFrame', (key: number) => frames.delete(key))
    const frame = (stamp: number) => {
      const queue = [...frames.values()]
      frames.clear()
      for (const callback of queue) callback(stamp)
    }
    const { unmount } = renderHook(() => useSidebarDragScroll({ current: list }, true))
    vi.spyOn(performance, 'now').mockReturnValue(100)
    const move = (clientY: number) => document.dispatchEvent(new MouseEvent('dragover', { clientX: 120, clientY }))
    move(y)
    frame(first)
    expect(top).toBe(start)
    expect(frames.size).toBe(1)
    frame(116)
    expect((top - start) * sign).toBeGreaterThan(0)
    const current = top
    frame(132)
    expect((top - current) * sign).toBeGreaterThan(0)
    move(200)
    expect(frames.size).toBe(0)
    move(y)
    expect(frames.size).toBe(1)
    unmount()
    expect(frames.size).toBe(0)
  })
})
