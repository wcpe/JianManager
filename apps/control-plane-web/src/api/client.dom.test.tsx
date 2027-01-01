import { describe, it, expect, vi, beforeEach } from 'vitest'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import api, { ensureFreshToken } from './client'
import { mockStartup, trackMockStartup } from './mock-startup'
import { useAuthStore } from '@/stores/auth'

function loginWithExpiredToken(refreshToken: string): string {
  const payload = btoa(JSON.stringify({ exp: Math.floor(Date.now() / 1000) - 60 }))
  const accessToken = `mock.${payload}.sig`
  useAuthStore.getState().login(accessToken, refreshToken)
  return accessToken
}

/**
 * 登录失败整页刷新 bug 的回归（本会话原始诉求）。
 * 根因：响应 401 拦截器对**所有** 401 统一「刷 token 失败→clearAuth+`window.location.href='/login'`」，
 * 把 `/auth/login` 自身的 401（凭据错误）误当「会话过期」→整页跳转把错误提示冲掉。
 * 修复：豁免 `/auth/*` 端点的 401 自动刷新+跳转，原样抛回给调用方展示错误。
 * （修复只新增 `!isAuthEndpoint` 条件，仅影响 url 含 `/auth/` 的请求；受保护端点的会话过期兜底
 *  逻辑完全不变，由全量套件大量命中受保护端点的用例保障，不在此重复守卫。）
 */
describe('client 401 拦截器 — 登录失败不触发会话过期处理（登录刷页 bug 回归）', () => {
  beforeEach(() => {
    localStorage.clear()
    useAuthStore.getState().logout()
  })

  it('POST /auth/login 401（错误凭据）不清鉴权、不跳转，原样抛回 401', async () => {
    const logoutSpy = vi.spyOn(useAuthStore.getState(), 'logout')
    const pathBefore = window.location.pathname

    await expect(
      api.post('/auth/login', { username: 'admin', password: 'wrong-password' }),
    ).rejects.toMatchObject({ response: { status: 401 } })

    // 修复前：误当会话过期 → clearAuth(logout) + window.location.href='/login' 整页跳转
    expect(logoutSpy).not.toHaveBeenCalled()
    expect(window.location.pathname).toBe(pathBefore)
    logoutSpy.mockRestore()
  })
})

describe('refresh Promise 并发与失败恢复', () => {
  it('并发刷新共享同一次请求并同步鉴权状态', async () => {
    loginWithExpiredToken('refresh-concurrent')
    let refreshCount = 0
    server.use(
      http.post(API('/auth/refresh'), () => {
        refreshCount += 1
        return HttpResponse.json({ accessToken: 'access-refreshed', refreshToken: 'refresh-refreshed' })
      }),
    )

    const tokens = await Promise.all([ensureFreshToken(), ensureFreshToken()])

    expect(tokens).toEqual(['access-refreshed', 'access-refreshed'])
    expect(refreshCount).toBe(1)
    expect(useAuthStore.getState()).toMatchObject({
      accessToken: 'access-refreshed',
      refreshToken: 'refresh-refreshed',
    })
  })

  it('刷新拒绝被调用方消费，不产生 unhandledRejection', async () => {
    const expiredToken = loginWithExpiredToken('refresh-rejected')
    const unhandledReasons: unknown[] = []
    const onUnhandledRejection = (reason: unknown) => unhandledReasons.push(reason)
    process.on('unhandledRejection', onUnhandledRejection)

    try {
      await expect(ensureFreshToken()).resolves.toBe(expiredToken)
      await new Promise((resolve) => setTimeout(resolve, 0))
      expect(unhandledReasons).toEqual([])
    } finally {
      process.off('unhandledRejection', onUnhandledRejection)
    }
  })

  it('刷新失败释放共享状态，后续调用可以重新刷新', async () => {
    const expiredToken = loginWithExpiredToken('refresh-retry')
    let refreshCount = 0
    server.use(
      http.post(API('/auth/refresh'), () => {
        refreshCount += 1
        if (refreshCount === 1) {
          return HttpResponse.json({ message: '刷新失败' }, { status: 500 })
        }
        return HttpResponse.json({ accessToken: 'access-retried', refreshToken: 'refresh-retried' })
      }),
    )

    await expect(ensureFreshToken()).resolves.toBe(expiredToken)
    await expect(ensureFreshToken()).resolves.toBe('access-retried')
    expect(refreshCount).toBe(2)
  })
})

describe('模拟服务首批请求', () => {
  it('请求和流式入口都读取接管后的会话', async () => {
    let start!: () => void
    trackMockStartup(new Promise<void>((resolve) => { start = resolve }))
    const original = localStorage.getItem('accessToken')
    const requests: string[] = []
    try {
      localStorage.removeItem('accessToken')
      const token = ensureFreshToken()
      const request = api.get('/auth/me', {
        adapter: async (config) => {
          requests.push(String(config.headers.Authorization))
          return { config, data: {}, headers: {}, status: 200, statusText: 'OK' }
        },
      })
      localStorage.setItem('accessToken', 'mock-session')
      start()
      expect(await token).toBe('mock-session')
      await request
      expect(requests).toEqual(['Bearer mock-session'])
      expect(mockStartup).toBeUndefined()
    } finally {
      start()
      if (original === null) localStorage.removeItem('accessToken')
      else localStorage.setItem('accessToken', original)
    }
  })

  it('已排队的请求等最新一轮启动完成后再读取会话', async () => {
    const original = localStorage.getItem('accessToken')
    let startFirst!: () => void
    let startLast!: () => void
    const first = new Promise<void>((resolve) => { startFirst = resolve })
    const last = new Promise<void>((resolve) => { startLast = resolve })
    try {
      localStorage.removeItem('accessToken')
      trackMockStartup(first)
      const token = ensureFreshToken()
      trackMockStartup(last)
      startFirst()
      await first
      // 让仍在等第一轮的调用方有机会恢复，不能提前读取空会话。
      await Promise.resolve()
      localStorage.setItem('accessToken', 'latest-session')
      startLast()
      expect(await token).toBe('latest-session')
    } finally {
      startFirst()
      startLast()
      await mockStartup
      if (original === null) localStorage.removeItem('accessToken')
      else localStorage.setItem('accessToken', original)
    }
  })

  it('新启动完成即可唤醒已有请求，迟到的旧结果不再发出通知', async () => {
    let finishOld!: () => void
    const old = new Promise<void>((resolve) => { finishOld = resolve })
    const states: (boolean | undefined)[] = []
    const report = (ready?: boolean) => { states.push(ready) }
    trackMockStartup(old, report)
    const waiting = mockStartup
    trackMockStartup(Promise.resolve(), report)
    await waiting
    expect(mockStartup).toBeUndefined()
    finishOld()
    await old
    expect(states).toEqual([undefined, undefined, true])
  })

  it('旧启动完成不干扰新启动，失败会解除等待', async () => {
    let complete!: () => void
    let reject!: (err: Error) => void
    const states: (boolean | undefined)[] = []
    const report = (ready?: boolean) => { states.push(ready) }
    const previous = new Promise<void>((resolve) => { complete = resolve })
    trackMockStartup(previous, report)
    trackMockStartup(new Promise<void>((_, fail) => { reject = fail }), report)
    const current = mockStartup
    complete()
    await previous
    expect(mockStartup).toBe(current)
    reject(new Error('模拟启动不可用'))
    await current
    expect(mockStartup).toBeUndefined()
    expect(states).toEqual([undefined, undefined, false])

    trackMockStartup(Promise.resolve(), report)
    await mockStartup
    expect(states).toEqual([undefined, undefined, false, undefined, true])
  })
})

it('换账号时拒绝旧页的消息读写，避免把偏好提交到新账号', async () => {
  const viewerToken = (userId: number) => `mock.${btoa(JSON.stringify({ userId }))}.sig`
  useAuthStore.getState().login(viewerToken(1), 'example')
  localStorage.setItem('accessToken', viewerToken(2))
  const received = vi.fn()
  server.use(http.all(API('/inbox/*'), () => {
    received()
    return new HttpResponse(null, { status: 204 })
  }))
  try {
    await expect(api.post('/inbox/preferences', {})).rejects.toThrow('VIEWER_CHANGED')
    expect(received).not.toHaveBeenCalled()
  } finally {
    useAuthStore.getState().logout()
  }
})
