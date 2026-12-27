import { describe, it, expect, beforeEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import { OverviewSnapshotPanel } from './OverviewSnapshotPanel'

/**
 * 「时刻拆解」面板的「当时玩家分布」区块（玩家在线图点击钻取的核心内容）。
 * /metrics/cluster-snapshot 属观测域，本用例 server.use 桩占位（隔离运行）。
 *
 * 锁死的行为：
 * ① 有数据时：实例名 + 人数 + 合计，逐条可点击跳 `/monitor?instance=<uuid>`；
 * ② 占比条相对榜上最大者归一——第一名恒满条（width: 100%）；
 * ③ 无玩家采样时给诚实空态（无在线上报 / 样本超保留期），不伪造 0 人实例行。
 */

/** 一份最小的合法 cluster-snapshot 响应（节点/进程/告警留空，玩家区按用例覆盖）。 */
function snapshotResponse(playerInstances: unknown[]) {
  return {
    at: '2026-07-28T14:20:00Z',
    nodes: [],
    topProcesses: [],
    burningAlerts: [],
    playerInstances,
  }
}

beforeEach(() => {
  loginMockUser()
})

describe('OverviewSnapshotPanel 当时玩家分布', () => {
  it('渲染实例名 + 人数 + 合计，逐条跳实例监控', async () => {
    server.use(
      http.get(API('/metrics/cluster-snapshot'), () =>
        HttpResponse.json(
          snapshotResponse([
            { instanceId: 1, instanceUuid: 'inst-surv', name: '生存一服', players: 42, sampledAt: '2026-07-28T14:20:00Z' },
            { instanceId: 2, instanceUuid: 'inst-lobby', name: '大厅', players: 28, sampledAt: '2026-07-28T14:20:00Z' },
          ]),
        ),
      ),
    )
    renderWithProviders(
      <OverviewSnapshotPanel at="2026-07-28T14:20:00Z" isPlatformAdmin onClose={() => {}} />,
    )

    const section = await screen.findByTestId('snapshot-player-distribution')
    expect(within(section).getByText('生存一服')).toBeInTheDocument()
    expect(within(section).getByText('大厅')).toBeInTheDocument()
    expect(within(section).getByText('42 人')).toBeInTheDocument()
    expect(within(section).getByText('28 人')).toBeInTheDocument()
    // 合计 = 榜上求和（42 + 28）。
    expect(within(section).getByText(/合计 70 人/)).toBeInTheDocument()

    // 每行可点击直达实例监控（钻取闭环的最后一环）。
    const links = within(section).getAllByRole('link')
    expect(links[0]).toHaveAttribute('href', '/monitor?instance=inst-surv')
    expect(links[1]).toHaveAttribute('href', '/monitor?instance=inst-lobby')
  })

  it('占比条相对榜上最大者归一：第一名满条，其余按比例缩短', async () => {
    server.use(
      http.get(API('/metrics/cluster-snapshot'), () =>
        HttpResponse.json(
          snapshotResponse([
            { instanceId: 1, instanceUuid: 'inst-a', name: '甲服', players: 40, sampledAt: '2026-07-28T14:20:00Z' },
            { instanceId: 2, instanceUuid: 'inst-b', name: '乙服', players: 20, sampledAt: '2026-07-28T14:20:00Z' },
          ]),
        ),
      ),
    )
    renderWithProviders(
      <OverviewSnapshotPanel at="2026-07-28T14:20:00Z" isPlatformAdmin onClose={() => {}} />,
    )

    const section = await screen.findByTestId('snapshot-player-distribution')
    const bars = section.querySelectorAll<HTMLElement>('[aria-hidden] > span[style*="width"]')
    expect(bars).toHaveLength(2)
    // 第一名（40 人，榜上最大）恒满条；第二名（20 人）为其一半。
    expect(bars[0].style.width).toBe('100%')
    expect(bars[1].style.width).toBe('50%')
  })

  it('无玩家采样时显示诚实空态，不伪造 0 人实例行', async () => {
    server.use(
      http.get(API('/metrics/cluster-snapshot'), () => HttpResponse.json(snapshotResponse([]))),
    )
    renderWithProviders(
      <OverviewSnapshotPanel at="2026-07-28T14:20:00Z" isPlatformAdmin onClose={() => {}} />,
    )

    const section = await screen.findByTestId('snapshot-player-distribution')
    expect(within(section).getByText(/该时刻无玩家采样/)).toBeInTheDocument()
    expect(within(section).queryByRole('link')).toBeNull()
    // 空态不报「合计 0 人」——没有样本就是不知道，不是「当时 0 人在线」。
    expect(within(section).queryByText(/合计/)).toBeNull()
  })

  it('非管理员不发请求，直接降级文案（接口是管理员限定）', async () => {
    let hit = false
    server.use(
      http.get(API('/metrics/cluster-snapshot'), () => {
        hit = true
        return HttpResponse.json(snapshotResponse([]))
      }),
    )
    renderWithProviders(
      <OverviewSnapshotPanel at="2026-07-28T14:20:00Z" isPlatformAdmin={false} onClose={() => {}} />,
    )

    expect(await screen.findByText(/需要平台管理员权限/)).toBeInTheDocument()
    expect(hit).toBe(false)
    expect(screen.queryByTestId('snapshot-player-distribution')).toBeNull()
  })
})
