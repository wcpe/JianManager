import { useEffect, useReducer } from 'react'
import { isPlanTokenFresh } from './bot-load-draft'

/** 窗口停留到计划过期时更新按钮，提交时仍须再次核对时钟。 */
export function useFreshPlan(expiresAt?: string | null) {
  const [, refresh] = useReducer((n: number) => n + 1, 0)
  useEffect(() => {
    if (!expiresAt || !isPlanTokenFresh(expiresAt)) return
    const timer = setTimeout(refresh, Date.parse(expiresAt) - Date.now() + 1)
    return () => clearTimeout(timer)
  }, [expiresAt])
  return isPlanTokenFresh(expiresAt ?? null)
}
