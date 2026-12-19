import { useSyncExternalStore } from 'react'

const QUERY = '(prefers-reduced-motion: reduce)'

function subscribe(onStoreChange: () => void): () => void {
  // 极老环境/jsdom 无 matchMedia：无偏好可订，返回即退订。
  if (typeof window.matchMedia !== 'function') return () => {}
  const mql = window.matchMedia(QUERY)
  mql.addEventListener('change', onStoreChange)
  return () => mql.removeEventListener('change', onStoreChange)
}

/**
 * 全站统一的 reduced-motion 偏好读取。
 *
 * 用户系统级「减少动态效果」开启时，所有动效件必须降级为无动效/瞬时——
 * 这是无障碍硬要求不是可调风格。CSS 侧由各样式表媒体查询兜底，JS 驱动动效
 * （motion 库）必须消费本 hook 做降级，两者缺一都会漏。
 */
export function useReducedMotion(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => (typeof window.matchMedia === 'function' ? window.matchMedia(QUERY).matches : false),
    () => false,
  )
}
