import { Suspense } from 'react'
import { render, renderHook, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { InitialRoute, loadDashboard, prepareInitialRoute, preparePages, routePage } from './initial-route'
import { ROUTE_CHUNKS } from './route-chunks'
import { createRoutePrefetcher, prefetchedModule, prefetchedRoutes, useHomeShortcut } from './route-prefetch'

vi.mock('@/pages/DashboardPage', () => ({ default: Shell }))
vi.mock('@/pages/InstancesPage', () => ({ default: Content }))

function Shell() {
  return <header>外壳</header>
}

function Content() {
  return <main>内容</main>
}

describe('首次路由装载', () => {
  it('登录后打开带筛选参数的服务器列表会备好外壳和目标页', async () => {
    vi.useFakeTimers()
    try {
      const pages = await prepareInitialRoute('/instances/?view=list#online', true)
      expect(pages?.get(loadDashboard)).toBe(Shell)
      expect(pages?.get(ROUTE_CHUNKS['/instances'])).toBe(Content)
      expect(pages?.size).toBe(2)
      expect(vi.getTimerCount()).toBe(0)
    } finally {
      vi.useRealTimers()
    }
  })

  it('首页仅在前台空闲时预取服务器列表，后台标签页不加载', async () => {
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    let idle!: () => void
    vi.stubGlobal('requestIdleCallback', (callback: () => void) => { idle = callback; return 1 })
    vi.stubGlobal('cancelIdleCallback', vi.fn())
    const hook = renderHook((path) => useHomeShortcut(path), { initialProps: '/' })
    try {
      idle()
      expect(prefetchedRoutes()).toEqual([])
      hook.rerender('/nodes')
      visibility.mockReturnValue('visible')
      hook.rerender('/')
      idle()
      await vi.dynamicImportSettled()
      expect(prefetchedRoutes()).toEqual(['/instances'])
      expect(prefetchedModule(ROUTE_CHUNKS['/instances'])?.default).toBe(Content)
    } finally {
      hook.unmount()
      visibility.mockRestore()
      vi.unstubAllGlobals()
    }
  })

  it('并行请求外壳和页面，首帧同步渲染两者，不执行其他路由', async () => {
    const shell = vi.fn(async () => ({ default: Shell }))
    const content = vi.fn(async () => ({ default: Content }))
    const other = vi.fn(async () => ({ default: Content }))
    const Frame = routePage(shell)
    const Page = routePage(content)
    routePage(other)
    const pending = preparePages(shell, content)
    expect(shell).toHaveBeenCalledTimes(1)
    expect(content).toHaveBeenCalledTimes(1)
    const pages = await pending
    render(
      <InitialRoute.Provider value={pages}>
        <Suspense fallback={<span role="status" />}>
          <Frame />
          <Page />
        </Suspense>
      </InitialRoute.Provider>,
    )
    expect(screen.getByRole('banner')).toBeVisible()
    expect(screen.getByRole('main')).toBeVisible()
    expect(screen.queryByRole('status')).toBeNull()
    expect(other).not.toHaveBeenCalled()
    expect(content).toHaveBeenCalledTimes(1)
  })

  it('网络管理和拓扑页共享首次加载结果，未登录和非页面路径不预取', () => {
    expect(ROUTE_CHUNKS['/networks/topology']).toBe(ROUTE_CHUNKS['/networks'])
    expect(prepareInitialRoute('/instances', false)).toBeNull()
    expect(prepareInitialRoute('/login', true)).toBeNull()
    expect(prepareInitialRoute('/client-dist-security', true)).toBeNull()
    expect(prepareInitialRoute('/not-a-route', true)).toBeNull()
  })

  it('预取失败后仍能按需加载，不缓存失败的结果', async () => {
    const content = vi.fn(async () => ({ default: Content })).mockRejectedValueOnce(new Error('离线'))
    const Page = routePage(content)
    const pages = await preparePages(async () => ({ default: Shell }), content)
    expect(pages).toBeNull()
    render(<Suspense fallback={null}><Page /></Suspense>)
    expect(await screen.findByRole('main')).toBeVisible()
    expect(content).toHaveBeenCalledTimes(2)
  })

  it('慢网时先回退，迟到结果不会写入下一次装载', async () => {
    vi.useFakeTimers()
    try {
      const late = Promise.withResolvers<{ default: typeof Content }>()
      const pending = preparePages(async () => ({ default: Shell }), () => late.promise)
      await vi.advanceTimersByTimeAsync(150)
      expect(await pending).toBeNull()
      const current = await preparePages(async () => ({ default: Shell }), async () => ({ default: Content }))
      late.resolve({ default: Content })
      await late.promise
      expect(current?.size).toBe(2)
      expect(vi.getTimerCount()).toBe(0)
    } finally {
      vi.useRealTimers()
    }
  })

  it('导航意图预取完成后第一次切页直接呈现，不再触发骨架或二次导入', async () => {
    const module = Promise.withResolvers<{ default: typeof Content }>()
    const load = vi.fn(() => module.promise)
    const prefetcher = createRoutePrefetcher({ '/instances': load })
    const Page = routePage(load)
    prefetcher.prefetch('/instances?view=list')
    expect(prefetchedModule(load)).toBeUndefined()
    module.resolve({ default: Content })
    await module.promise
    expect(prefetchedModule(load)?.default).toBe(Content)
    render(<Suspense fallback={<span role="status" />}><Page /></Suspense>)
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.getByRole('main')).toBeVisible()
    expect(load).toHaveBeenCalledTimes(1)
  })

  it('离开首页取消空闲预取，后续页面不抢占带宽', () => {
    const schedule = vi.fn(() => 7)
    const cancel = vi.fn()
    vi.stubGlobal('requestIdleCallback', schedule)
    vi.stubGlobal('cancelIdleCallback', cancel)
    try {
      const hook = renderHook((path) => useHomeShortcut(path), { initialProps: '/' })
      expect(schedule).toHaveBeenCalledTimes(1)
      hook.rerender('/nodes')
      expect(cancel).toHaveBeenCalledWith(7)
      hook.unmount()
      expect(schedule).toHaveBeenCalledTimes(1)
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
