import { describe, it, expect, beforeEach } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { useInstanceAggregate, useSearchInstances } from './instances'

function Probe() {
  const search = useSearchInstances({
    q: 'server',
    nodeId: 2,
    page: 2,
    pageSize: 25,
    sort: 'createdAt',
    order: 'desc',
  })
  const aggregate = useInstanceAggregate({ q: 'server', nodeId: 2, status: 'RUNNING' })

  return (
    <div>
      <output aria-label="search-total">{search.data?.total ?? 'loading'}</output>
      <output aria-label="aggregate-total">{aggregate.data?.total ?? 'loading'}</output>
    </div>
  )
}

describe('实例规模化查询 hook', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('无筛选的页眉、侧栏和主表共用统计，节点及运行状态各自取数', async () => {
    const seen: Record<string, string>[] = []
    server.use(http.get(API('/instances/aggregate'), ({ request }) => {
      const params = Object.fromEntries(new URL(request.url).searchParams)
      seen.push(params)
      const total = params.nodeId ? 2 : params.status ? 5 : 8
      return HttpResponse.json({ total, byStatus: {}, byNode: [], byRole: {}, byProcessType: {} })
    }))

    function Counts() {
      const header = useInstanceAggregate()
      const table = useInstanceAggregate({})
      const selector = useInstanceAggregate({ q: undefined, nodeId: undefined })
      const node = useInstanceAggregate({ nodeId: 2 })
      const running = useInstanceAggregate({ status: 'RUNNING' })
      return <output>{[header, table, selector, node, running].map((query) => query.data?.total).join('/')}</output>
    }

    renderWithProviders(<Counts />)
    expect(await screen.findByText('8/8/8/2/5')).toBeInTheDocument()
    expect(seen).toHaveLength(3)
    expect(seen).toEqual(expect.arrayContaining([{}, { nodeId: '2' }, { status: 'RUNNING' }]))
  })

  it('useSearchInstances / useInstanceAggregate 按端点传递查询参数', async () => {
    const seen: { path: string; params: Record<string, string> }[] = []
    server.use(
      http.get(API('/instances/search'), ({ request }) => {
        const url = new URL(request.url)
        seen.push({ path: url.pathname, params: Object.fromEntries(url.searchParams) })
        return HttpResponse.json({ items: [], total: 321, page: 2, pageSize: 25 })
      }),
      http.get(API('/instances/aggregate'), ({ request }) => {
        const url = new URL(request.url)
        seen.push({ path: url.pathname, params: Object.fromEntries(url.searchParams) })
        return HttpResponse.json({
          total: 12,
          byStatus: { RUNNING: 12, STOPPED: 0, CRASHED: 0, STARTING: 0, STOPPING: 0 },
          byNode: [{ nodeId: 2, count: 12 }],
          byRole: { backend: 12, proxy: 0, universal: 0 },
        })
      }),
    )

    renderWithProviders(<Probe />)

    await waitFor(() => expect(screen.getByLabelText('search-total')).toHaveTextContent('321'))
    await waitFor(() => expect(screen.getByLabelText('aggregate-total')).toHaveTextContent('12'))
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen).toEqual(expect.arrayContaining([
      {
        path: '/api/v1/instances/search',
        params: { q: 'server', nodeId: '2', page: '2', pageSize: '25', sort: 'createdAt', order: 'desc' },
      },
      { path: '/api/v1/instances/aggregate', params: { q: 'server', nodeId: '2', status: 'RUNNING' } },
    ]))
  })
})
