import { createContext, createElement, lazy, useContext, useState, type ComponentType } from 'react'
import { normalizeTarget, prefetchedModule } from './route-prefetch'
import { matchRouteKey, ROUTE_CHUNKS } from './route-chunks'

type PageLoader = () => Promise<{ default: ComponentType }>
type InitialPages = ReadonlyMap<PageLoader, ComponentType>

export const loadDashboard = () => import('@/pages/DashboardPage')
export const InitialRoute = createContext<InitialPages | null>(null)

/** 首次渲染直接使用已取得的模块。其他页面仍由路由按需加载，保留原有的 Suspense 边界。 */
export function routePage(load: PageLoader) {
  const Deferred = lazy(load)
  return function RoutePage() {
    const pages = useContext(InitialRoute)
    // 入口一经挂载就固定其组件类型，悬停预取迟到时不能重置页面内的表单状态。
    const [Page] = useState(() => pages?.get(load) ?? prefetchedModule(load)?.default ?? Deferred)
    return createElement(Page)
  }
}

/** 慢网时及时交回普通骨架渲染，失败或迟到的预取不会替换已挂载页面。 */
export async function preparePages(shell: PageLoader, page: PageLoader): Promise<InitialPages | null> {
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    const result = await Promise.race([
      Promise.all([shell(), page()]),
      new Promise<null>((resolve) => { timer = setTimeout(() => resolve(null), 150) }),
    ])
    if (!result) return null
    return new Map([[shell, result[0].default], [page, result[1].default]])
  } catch {
    return null
  } finally {
    clearTimeout(timer)
  }
}

export function prepareInitialRoute(pathname: string, authenticated: boolean) {
  if (!authenticated) return null
  const key = matchRouteKey(normalizeTarget(pathname))
  // 两个旧入口使用带参数的重定向组件，由路由传入不同来源。
  if (!key || key === '/client-dist-security' || key === '/client-dist-monitor') return null
  return preparePages(loadDashboard, ROUTE_CHUNKS[key])
}
