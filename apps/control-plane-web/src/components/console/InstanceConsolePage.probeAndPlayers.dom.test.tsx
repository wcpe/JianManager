import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'

import { API } from '@jianmanager/devmock/api'
import { server } from '@jianmanager/devmock/server'
import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 *回归：审计发现的两处「能力画像门控」缺陷。
 *
 * 1. 概览的 ServerProbe 未连入横幅必须与 MC 世界语义联动（`mcSemantics`）：proxy/generic/beacon
 *    本不该有 ServerProbe，横幅只会误导（同文件顶栏 showProbeChip 早已按 mcSemantics 门控）。
 * 2. proxy 的「玩家」页签必须呈现跨服分布（§2.3 按角色语义），
 *    而不是复用 backend 的单实例实名名单视图。
 *
 * devmock 种子：1=backend(RUNNING)、2=proxy(STOPPED，探针未连)、3=backend(CRASHED，探针未连)。
 */
const probeText = '探针未连入，部分在线玩家与世界数据为预览值'

function overviewOf(instanceId: number) {
  return renderWithProviders(<InstanceConsolePage instanceId={instanceId} />, {
    route: `/instances/${instanceId}?tab=overview`,
  })
}

describe('概览探针横幅按 mcSemantics 门控', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('代理概览提供实际资源趋势，不渲染空白世界指标卡', async () => {
    overviewOf(2)
    expect(await screen.findByRole('heading', { name: '资源趋势' })).toBeVisible()
    expect(screen.queryByText(/该实例不适用 TPS/)).toBeNull()
    expect(screen.queryByTestId('overview-series-toggle-tps')).toBeNull()
    expect(screen.getByTestId('overview-series-toggle-cpu')).toHaveAttribute('aria-pressed', 'true')
  })

  it('backend（MC 世界语义）+ 探针未连 → 显示探针横幅', async () => {
    // 概览探针连接态取自实时指标探针可用性位：devmock 默认返回可用，这里显式桩为不可用。
    server.use(http.get(API('/instances/:id/metrics'), () => HttpResponse.json({
      tps: -1,
      onlinePlayers: -1,
      memoryMb: 1536,
      msptMillis: 0,
      threads: 0,
      cpuPercent: 35.6,
      heapMaxMb: 0,
      uptimeSeconds: 3661,
      worlds: [],
      probeAvailable: false,
      available: false,
      sourceMask: 0,
    })))
    overviewOf(3)
    // 图表空态也会使用该文案，只核对常驻提示，并确认已停止的进程没有实时读数。
    expect(await screen.findByRole('note')).toHaveTextContent(probeText)
    expect(screen.queryByTestId('instance-metric-strip')).toBeNull()
  })

  it('proxy（无世界语义）→ 不显示 MC 专属探针横幅', async () => {
    overviewOf(2)
    // 概览面板已渲染（动态与告警标题出现）后再断言横幅缺席。
    expect(await screen.findByText('动态与告警')).toBeInTheDocument()
    expect(screen.queryByRole('note')).toBeNull()
  })
})

describe('proxy 玩家页签走跨服分布（§2.3）', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('proxy 玩家页签渲染跨服分布面板，而非 backend 的单实例名单', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={2} />, { route: '/instances/2?tab=players' })
    expect(await screen.findByTestId('bc-players')).toBeInTheDocument()
    expect(screen.queryByText('在线玩家')).toBeNull()
    expect(screen.queryByText('封禁记录')).toBeNull()
  })

  it('玩家页的页头和名单使用同一台实例的人数，允许真实零人覆盖过时的指标', async () => {
    server.use(
      http.get(API('/instances/:id/metrics'), () => HttpResponse.json({
        onlinePlayers: 9, playersAvailable: true, maxPlayersAvailable: true, maxPlayers: 30, probeAvailable: true,
      })),
      http.get(API('/players'), () => HttpResponse.json({
        players: [],
        backends: [
          { instanceId: 2, instanceName: 'peer', available: true, onlineCount: 10 },
          { instanceId: 1, instanceName: 'current', available: true, onlineCount: 0 },
        ],
      })),
    )
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=players' })
    await waitFor(() => expect(screen.getByTestId('instance-compact-metrics')).toHaveTextContent('0/30'))
  })

  it('backend 玩家页签仍渲染单实例名单，不渲染跨服面板', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=players' })
    expect(await screen.findByText('在线玩家')).toBeInTheDocument()
    expect(screen.queryByTestId('bc-players')).toBeNull()
  })
})
