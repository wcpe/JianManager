import { useSyncExternalStore } from 'react'

// 比窄屏菜单更早收起侧栏，给实例名称和常用操作留出空间。
const query = '(max-width: 959px)'

export function narrowWorkspace() {
  return window.matchMedia?.(query).matches ?? false
}

function subscribe(onChange: () => void) {
  const media = window.matchMedia?.(query)
  media?.addEventListener?.('change', onChange)
  return () => media?.removeEventListener?.('change', onChange)
}

export function useNarrowWorkspace() {
  return useSyncExternalStore(subscribe, narrowWorkspace, () => false)
}

function subscribeWidth(listener: () => void) {
  window.addEventListener('resize', listener)
  return () => window.removeEventListener('resize', listener)
}

/** 窄屏工具条和触摸页签随旋转切换，不覆盖用户保存的桌面布局。 */
export function usePhoneScreen() {
  return useSyncExternalStore(subscribeWidth, () => window.innerWidth < 640, () => false)
}
