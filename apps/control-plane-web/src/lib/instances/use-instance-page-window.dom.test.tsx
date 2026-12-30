import { act, renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { useInstancePageWindow } from './use-instance-page-window'
import type { InstanceInfo } from './instance-types'

describe('大分页的实例取数窗口', () => {
  it('可见目标去重，滚动到第 51 项之后能继续加载，切到下一批不会沿用旧目标', async () => {
    const root = document.createElement('div')
    const items = Array.from({ length: 100 }, (_, i) => ({ id: i + 1, status: 'RUNNING' } as InstanceInfo))
    root.innerHTML = [...items, items[99]!].map((item) => '<div data-instance-id="' + item.id + '"></div>').join('')
    const seen = new Set<Element>()
    let fire: (entries: Partial<IntersectionObserverEntry>[]) => void = () => {}
    vi.stubGlobal('IntersectionObserver', class {
      constructor(cb: typeof fire) { fire = cb }
      observe(target: Element) { seen.add(target) }
      unobserve(target: Element) { seen.delete(target) }
      disconnect() { seen.clear() }
    })
    try {
      const hook = renderHook(() => useInstancePageWindow(root, items))
      expect(seen.size).toBe(101)
      act(() => fire([...seen].map((target, i) => ({ target, isIntersecting: i < 4 }))))
      expect(hook.result.current.map((item) => item.id)).toEqual([1, 2, 3, 4])
      act(() => fire([...seen].map((target, i) => ({ target, isIntersecting: i >= 98 }))))
      expect(hook.result.current.map((item) => item.id)).toEqual([99, 100])
      const replacement = root.ownerDocument.createElement('div')
      replacement.dataset.instanceId = '51'
      await act(async () => { root.replaceChildren(replacement) })
      expect([...seen]).toEqual([replacement])
      act(() => fire([{ target: replacement, isIntersecting: true }]))
      expect(hook.result.current.map((item) => item.id)).toEqual([51])
      // 虚拟窗口可以原位复用当前可见行，也可以折叠全部，不一定再触发相交回调。
      await act(async () => { replacement.dataset.instanceId = '52' })
      expect(hook.result.current.map((item) => item.id)).toEqual([52])
      await act(async () => { replacement.remove() })
      expect(hook.result.current).toEqual([])
      hook.unmount()
      expect(seen.size).toBe(0)
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
