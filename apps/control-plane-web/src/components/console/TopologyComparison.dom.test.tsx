import { describe, it, expect } from 'vitest'
import { http, HttpResponse } from 'msw'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import TopologyComparison from './TopologyComparison'

describe('跨系统拓扑核对', () => {
  it('按需读取两个命名空间，筛选异常并区分不可用状态', async () => {
    loginMockUser()
    let reads = 0
    server.use(
      http.get(API('/gitops/topology/namespaces'), () => HttpResponse.json({ namespaces: ['test', 'dev'] })),
      http.get(API('/gitops/topology/overview'), ({ request }) => {
        const namespace = new URL(request.url).searchParams.get('namespace')
        reads++
        const ok = namespace === 'test'
        return HttpResponse.json({
          namespace, revision: 2, sourceCommit: 'a'.repeat(40), publishedCommit: 'a'.repeat(40),
          gitState: 'ok', beaconState: 'ok', runtimeState: ok ? 'ok' : 'unavailable', publicationState: 'matched',
          checkedAt: new Date().toISOString(), scoped: true,
          rows: [
            { serverId: 'entry', instanceRef: namespace + '-entry', kind: 'backend', status: 'RUNNING',
              desired: { lobbyClusterId: 5, state: 'active' }, published: { lobbyClusterId: 5, state: 'active' },
              online: ok ? 'online' : 'unknown', registeredBy: [], connectedTo: [], issues: [] },
            { serverId: 'game', instanceRef: namespace + '-battle', role: 'game', kind: 'backend', status: 'RUNNING',
              online: 'unknown', registeredBy: [], connectedTo: [], issues: ['placement'] },
          ],
        })
      }),
    )
    const user = userEvent.setup()
    renderWithProviders(<TopologyComparison />)
    expect(reads).toBe(0)
    await user.click(screen.getByTestId('topology-toggle'))
    expect(await screen.findByText('test-entry')).toBeInTheDocument()
    expect(screen.getAllByText('公共大厅池 5')).toHaveLength(2)
    expect(screen.getByText('归属不符')).toBeInTheDocument()
    await user.click(screen.getByRole('checkbox'))
    expect(screen.queryByText('test-entry')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'dev' }))
    expect(await screen.findByText('dev-entry')).toBeInTheDocument()
    expect(screen.queryByText('test-battle')).not.toBeInTheDocument()
    expect(screen.getByText('实时状态 · 暂不可用')).toBeInTheDocument()
    expect(screen.queryByText('未在线')).not.toBeInTheDocument()
  })
})
