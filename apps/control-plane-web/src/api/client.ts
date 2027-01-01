import axios from 'axios'
import { mockEnabled, mockStartup } from './mock-startup'
import { decodeJwt, isTokenExpired } from '@/lib/auth/jwt'
import { useAuthStore } from '@/stores/auth'

// 只比较当前界面的用户和即将发送的请求所属用户。最终授权仍由服务端决定。
export function viewerChanged(token: string | null): boolean {
  const state = useAuthStore.getState()
  if (state.accessToken === token) return false
  return state.claimsUserId !== (decodeJwt(token)?.userId ?? null)
}

function checkViewer(token: string | null) {
  if (viewerChanged(token)) throw new Error('VIEWER_CHANGED')
}

const api = axios.create({
  baseURL: '/api/v1',
  timeout: 10000,
})

/** 仅允许同源站内绝对路径作为登录后的返回目标，避免开放重定向与认证页面循环。 */
export function getSafeReturnTo(value: string | null): string {
  if (!value?.startsWith('/') || value.startsWith('//')) return '/'

  try {
    const target = new URL(value, window.location.origin)
    if (target.origin !== window.location.origin) return '/'

    const pathname = decodeURIComponent(target.pathname).toLowerCase()
    const isAuthLoop = ['/login', '/setup'].some(
      (route) => pathname === route || pathname.startsWith(`${route}/`),
    )
    return isAuthLoop ? '/' : `${target.pathname}${target.search}${target.hash}`
  } catch {
    return '/'
  }
}

/** mock 模式暴露请求路径给真浏览器 benchmark，避免依赖 Service Worker 网络事件。 */
function recordMockRequestPath(url?: string): void {
  if (!mockEnabled || typeof window === 'undefined' || !url) return
  const basePath = String(api.defaults.baseURL ?? '').replace(/\/$/, '')
  const raw = url.startsWith('/api/') ? url : url.startsWith('/') ? `${basePath}${url}` : `${basePath}/${url}`
  const path = new URL(raw, window.location.origin).pathname
  const win = window as Window & { __jmApiRequestPaths?: string[] }
  win.__jmApiRequestPaths = [...(win.__jmApiRequestPaths ?? []), path]
}

/**
 * 共享的刷新 promise：并发请求只触发一次 /auth/refresh，避免重复刷新产生竞态（与后端行锁互补）。
 * 请求前主动刷新（BUG-008）与响应 401 被动刷新复用同一把闸。
 */
let refreshPromise: Promise<string> | null = null

/** 用 refreshToken 换取新的 access/refresh 并落库，返回新的 accessToken。失败时抛错。 */
function refreshTokens(): Promise<string> {
  if (refreshPromise) return refreshPromise
  const pending = (async () => {
    if (mockStartup) await mockStartup
    const refreshToken = localStorage.getItem('refreshToken')
    if (!refreshToken) {
      throw new Error('no refresh token')
    }
    const { data } = await axios.post('/api/v1/auth/refresh', { refreshToken })
    if (refreshToken !== localStorage.getItem('refreshToken')) throw new Error('VIEWER_CHANGED')
    localStorage.setItem('accessToken', data.accessToken)
    localStorage.setItem('refreshToken', data.refreshToken)
    // 同步 zustand store，避免刷新后 store.accessToken 与 localStorage 发散（BUG-011 加固）。
    useAuthStore.getState().loadFromStorage()
    return data.accessToken as string
  })()
  // 把清理链本身作为共享 Promise 返回，避免失败时产生无人消费的 finally 拒绝。
  refreshPromise = pending.finally(() => {
    refreshPromise = null
  })
  return refreshPromise
}

// 请求拦截：附加 token；若 access token 已过期且有 refresh token，先主动刷新再发，
// 避免登录态下加载期出现一条无谓的 401（BUG-008）。刷新失败时不阻断本次请求——
// 让其照常发出并由响应 401 拦截器统一处理（跳登录），避免请求层吞掉错误。
api.interceptors.request.use(async (config) => {
  if (mockStartup) await mockStartup
  recordMockRequestPath(config.url)
  let token = localStorage.getItem('accessToken')
  if (!config.url?.startsWith('/auth/')) checkViewer(token)
  if (token && isTokenExpired(token) && localStorage.getItem('refreshToken')) {
    try {
      token = await refreshTokens()
    } catch {
      // 刷新失败：保留原（过期）token 发出，401 拦截器会接管跳登录。
    }
  }
  if (!config.url?.startsWith('/auth/')) checkViewer(token)
  if (token) {
    config.headers.Authorization = `Bearer ${token}`
  }
  return config
})

// 响应拦截：401 自动刷新 token（兜底未被请求前刷新覆盖的情形：token 提前失效/服务端撤销等）
api.interceptors.response.use(
  (response) => response,
  async (error) => {
    const originalRequest = error.config
    // 认证端点（/auth/login、/auth/refresh 等）自身的 401 = 凭据无效，不是会话过期；
    // 不触发自动刷新 + 跳登录，原样抛回调用方展示错误（修复：登录失败整页刷新 bug——
    // 原先把登录 401 误当会话过期，refreshTokens 无 token 抛错后 window.location.href 整页跳转把错误提示冲掉）。
    const isAuthEndpoint = typeof originalRequest?.url === 'string' && originalRequest.url.includes('/auth/')

    if (error.response?.status === 401 && !originalRequest._retry && !isAuthEndpoint) {
      const requestUser = decodeJwt(originalRequest.headers?.Authorization?.replace(/^Bearer /, ''))?.userId
      if (requestUser != null && requestUser !== useAuthStore.getState().claimsUserId) return Promise.reject(error)
      checkViewer(localStorage.getItem('accessToken'))
      originalRequest._retry = true

      try {
        const accessToken = await refreshTokens()
        originalRequest.headers.Authorization = `Bearer ${accessToken}`
        return api(originalRequest)
      } catch (cause) {
        if (cause instanceof Error && cause.message === 'VIEWER_CHANGED') return Promise.reject(cause)
        checkViewer(localStorage.getItem('accessToken'))
        clearAuth()
        const returnTo = `${window.location.pathname}${window.location.search}${window.location.hash}`
        window.location.href = `/login?returnTo=${encodeURIComponent(returnTo)}`
        return Promise.reject(error)
      }
    }

    return Promise.reject(error)
  },
)

// 清理鉴权：复用 store.logout 同步清 localStorage + zustand state，
// 避免只清 localStorage 致 store 残留旧态（BUG-011 加固；随后跳 /login 整页重载兜底）。
function clearAuth() {
  useAuthStore.getState().logout()
}

/**
 * 返回一个可用（未过期）的 accessToken：若当前 token 已过期且有 refreshToken 则先刷新。
 * 供绕过 axios 拦截器的原生 fetch 流（如 SSE）在连接前调用，避免加载期无谓 401（BUG-008）。
 * 无 token 或刷新失败时返回当前（可能为 null/过期）token，交由调用方与后端兜底。
 */
export async function ensureFreshToken(): Promise<string | null> {
  if (mockStartup) await mockStartup
  const token = localStorage.getItem('accessToken')
  if (token && isTokenExpired(token) && localStorage.getItem('refreshToken')) {
    try {
      return await refreshTokens()
    } catch {
      return token
    }
  }
  return token
}

export async function refreshAccessToken(): Promise<string> {
  return refreshTokens()
}

export default api
