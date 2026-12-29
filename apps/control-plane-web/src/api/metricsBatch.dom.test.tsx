import { describe, it, expect } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createElement, type ReactNode } from 'react'
import { http, HttpResponse } from 'msw'
import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { useMetricSeries, useMetricSeriesBatch } from './metrics'

/** 
 * useMetricSeriesBatch 契约测试。走 MSW 假后端 /metrics/series/batch handler
 * （domains/observ.ts），断言按 targetId 分组的同构序列 + metrics 过滤 + 空目标不发请求。
 * setup.ts 已 onUnhandledFrame:'error'（未 mock 请求即失败）。
 */
function wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return createElement(QueryClientProvider, { client: qc }, children)
}

describe('useMetricSeriesBatch', () => {
  it('按 targetId 分组返回同构序列（含 metrics 过滤）', async () => {
    loginMockUser()
    const { result } = renderHook(
      () => useMetricSeriesBatch({ scope: 'instance', targetIds: ['uuid-a', 'uuid-b'], range: '24h', metrics: ['inst_tps'] }),
      { wrapper },
    )
    await waitFor(() => expect(result.current.isSuccess).toBe(true))

    const d = result.current.data!
    expect(Object.keys(d.series).sort()).toEqual(['uuid-a', 'uuid-b'])
    // metrics 过滤后各目标只留 inst_tps；序列结构与单目标同构（metricKey/unit/world/points）。
    expect(d.series['uuid-a']).toHaveLength(1)
    expect(d.series['uuid-a'][0]).toMatchObject({ metricKey: 'inst_tps', world: '' })
    expect(d.series['uuid-a'][0].points.length).toBeGreaterThan(0)
    expect(d.series['uuid-a'][0].points[0]).toHaveProperty('avg')
    expect(d.skipped).toEqual([])
  })

  it('旧版历史 TPS / MSPT 负值按缺测断开，保留真实零值和其他指标', async () => {
    loginMockUser()
    const series = ['inst_tps', 'inst_mspt', 'other'].map((metricKey) => ({
      metricKey,
      points: [-1, 0, 17].map((value, i) => ({ ts: String(i), avg: value, min: value, max: value })),
    }))
    server.use(
      http.get(API('/metrics/series'), () => HttpResponse.json({ series })),
      http.post(API('/metrics/series/batch'), () => HttpResponse.json({ series: { demo: series } })),
    )
    const { result } = renderHook(() => ({
      single: useMetricSeries({ scope: 'instance', targetId: 'demo', range: '1h' }).data?.series,
      batch: useMetricSeriesBatch({ scope: 'instance', targetIds: ['demo'], range: '1h' }).data?.series.demo,
    }), { wrapper })
    await waitFor(() => expect(result.current.single && result.current.batch).toBeDefined())
    for (const rows of [result.current.single!, result.current.batch!]) {
      for (const row of rows.slice(0, 2)) {
        expect(row.points[0]).toEqual({ ts: '0', avg: null, min: null, max: null })
        expect(row.points.slice(1)).toEqual(series[0].points.slice(1))
      }
      expect(rows[2]).toEqual(series[2])
    }
  })

  it('targetIds 为空时不发请求（enabled=false）', async () => {
    loginMockUser()
    const { result } = renderHook(
      () => useMetricSeriesBatch({ scope: 'instance', targetIds: [], range: '24h' }),
      { wrapper },
    )
    await Promise.resolve()
    expect(result.current.fetchStatus).toBe('idle')
    expect(result.current.data).toBeUndefined()
  })
})
