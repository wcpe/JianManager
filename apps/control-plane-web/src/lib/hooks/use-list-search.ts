import { useCallback } from 'react'
import { useLocation } from 'react-router'

/**
 * BrowserRouter 先更新地址再过渡到新界面，连续点击时旧界面的处理器仍有机会运行。
 * 在写入或保存时读取最新参数，渲染和查询仍使用同一份 Router 快照。
 */
export function useListSearch() {
  const { pathname, search } = useLocation()
  return useCallback(() => new URLSearchParams(
    typeof window !== 'undefined' && window.location.pathname === pathname ? window.location.search : search,
  ), [pathname, search])
}
