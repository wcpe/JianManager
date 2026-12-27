import { selectValueLike } from '@/test/select-like'
import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderWithProviders } from '@/test/render'
import { loginMockUser } from '@/test/auth'
import { server } from '@jianmanager/devmock/server'
import { API } from '@jianmanager/devmock/api'
import i18n from '@/i18n'
import { HealthWall } from './HealthWall'

/** 
 * 集群健康墙：分级矩阵渲染 + 服务端排序切换 + 一键下钻单台。
 * /observability/health-wall 属观测域，本用例 server.use 桩占位（隔离运行）。
 */
let lastSort: string | null = null

beforeEach(() => {
  loginMockUser()
  lastSort = null
  server.use(
    http.get(API('/observability/health-wall'), ({ request }) => {
      lastSort = new URL(request.url).searchParams.get('sort')
      return HttpResponse.json({
        nodes: [
          { nodeId: 1, nodeUuid: 'n-offline', name: 'node-offline', freshness: 'offline', cpuPct: null, memPct: null, diskPct: null, running: 0, crashed: 0, stopped: 0, activeAlerts: 0, botActive: null, botConnecting: null, level: 'offline', href: '/monitoring?node=n-offline' },
          { nodeId: 2, nodeUuid: 'n-good', name: 'node-good', freshness: 'fresh', cpuPct: 20, memPct: 40, diskPct: 60, running: 3, crashed: 0, stopped: 1, activeAlerts: 0, botActive: 5, botConnecting: 0, level: 'healthy', href: '/monitoring?node=n-good' },
          { nodeId: 3, nodeUuid: 'n-deg', name: 'node-degraded', freshness: 'fresh', cpuPct: 95, memPct: 50, diskPct: 50, running: 2, crashed: 1, stopped: 0, activeAlerts: 1, botActive: 0, botConnecting: 0, level: 'degraded', href: '/monitoring?node=n-deg' },
        ],
      })
    }),
  )
})

afterEach(async () => {
  await i18n.changeLanguage('zh')
})

function healthyNodes(length: number) {
  return Array.from({ length }, (_, i) => ({
    nodeId: i + 1,
    nodeUuid: `n-${i}`,
    name: `node-${i}`,
    freshness: 'fresh',
    cpuPct: 10,
    memPct: 20,
    diskPct: 30,
    running: 0,
    crashed: 0,
    stopped: 0,
    activeAlerts: 0,
    botActive: null,
    botConnecting: null,
    level: 'healthy',
    href: `/monitoring?node=n-${i}`,
  }))
}

describe('HealthWall（mock 假后端）', () => {
  it('渲染逐台分级矩阵 + 图例计数，点击单元格一键下钻', async () => {
    renderWithProviders(<HealthWall enabled />, { route: '/' })

    const cells = await screen.findAllByTestId('health-wall-cell')
    expect(cells).toHaveLength(3)
    // 每格按分级着色并携带下钻地址。
    const offline = cells.find((cell) => cell.dataset.level === 'offline')
    expect(offline).toHaveAttribute('data-level', 'offline')
    expect(screen.getByRole('link', { name: 'node-good 健康' })).toHaveAttribute('href', '/monitoring?node=n-good')
    expect(screen.getByRole('link', { name: 'node-degraded 降级' })).toHaveAttribute('href', '/monitoring?node=n-deg')

    const legend = screen.getByTestId('health-wall-legend')
    expect(within(legend).getByText('离线 1')).toBeInTheDocument()
    expect(within(legend).getByText('降级 1')).toBeInTheDocument()
    expect(within(legend).getByText('健康 1')).toBeInTheDocument()
  })

  it('切换排序键触发服务端 ?sort 重新查询', async () => {
    const user = userEvent.setup()
    renderWithProviders(<HealthWall enabled />, { route: '/' })

    await screen.findAllByTestId('health-wall-cell')
    expect(lastSort).toBe('level')

    await selectValueLike(user, screen.getByTestId('health-wall-sort'), 'cpu');
    await screen.findAllByTestId('health-wall-cell')
    expect(lastSort).toBe('cpu')
  })

  it('enabled=false 时不发起请求', async () => {
    renderWithProviders(<HealthWall enabled={false} />, { route: '/' })
    // 未启用时无单元格、无请求。
    expect(screen.queryAllByTestId('health-wall-cell')).toHaveLength(0)
    expect(lastSort).toBeNull()
  })

  it('超限时展示截断提示，并分批「显示更多」展开', async () => {
    const many = healthyNodes(205)
    server.use(
      http.get(API('/observability/health-wall'), () => HttpResponse.json({ nodes: many, truncated: true })),
    )
    renderWithProviders(<HealthWall enabled />, { route: '/' })

    // 图例和截断提示按全部返回节点计数，不受前端分批渲染影响。
    expect(await screen.findByTestId('health-wall-truncated')).toHaveTextContent('当前排序下仅返回前 205 台')
    expect(screen.getByTestId('health-wall-filter-healthy')).toHaveTextContent('健康 205')
    // 默认只渲染一页（200 格），其余经「显示更多」逐批展开，避免一次挂载数百 DOM。
    expect(screen.getAllByTestId('health-wall-cell')).toHaveLength(200)
    await userEvent.setup().click(screen.getByTestId('health-wall-more'))
    expect(screen.getAllByTestId('health-wall-cell')).toHaveLength(205)
  })

  it.each(['zh', 'en'])('按 CPU 排序截断后，%s 图例和空态只描述返回的节点', async (lang) => {
    await i18n.changeLanguage(lang)
    const user = userEvent.setup()
    const healthy = healthyNodes(500)
    const offline = {
      ...healthy[0],
      nodeId: 501,
      nodeUuid: 'offline',
      name: 'offline',
      level: 'offline',
      freshness: 'offline',
      cpuPct: null,
      memPct: null,
      diskPct: null,
      href: '/monitoring?node=offline',
    }
    // 离线节点按严重度排第一，按 CPU 排序时落在返回范围外。
    server.use(
      http.get(API('/observability/health-wall'), ({ request }) => {
        const sort = new URL(request.url).searchParams.get('sort')
        const nodes = sort === 'cpu' ? healthy : [offline, ...healthy.slice(0, 499)]
        return HttpResponse.json({ nodes, truncated: true })
      }),
    )
    renderWithProviders(<HealthWall enabled />)
    await user.click(await screen.findByTestId('health-wall-filter-offline'))
    expect(screen.getAllByTestId('health-wall-cell')).toHaveLength(1)
    await selectValueLike(user, screen.getByTestId('health-wall-sort'), 'cpu')

    const filter = await screen.findByText(lang === 'zh' ? '离线 0' : 'Offline 0')
    expect(filter).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryAllByTestId('health-wall-cell')).toHaveLength(0)
    expect.soft(screen.getByTestId('health-wall-truncated')).toHaveTextContent(
      lang === 'zh' ? /当前排序下仅返回前 500 台.*统计和筛选仅限这些节点/ : /first 500 nodes in this sort order.*Counts and filters apply only to these nodes/,
    )
    expect.soft(screen.getByTestId('health-wall')).toHaveTextContent(
      lang === 'zh' ? '已返回的节点中无匹配项' : 'None of the returned nodes match this filter',
    )
    await user.click(filter)
    expect(screen.getAllByTestId('health-wall-cell')).toHaveLength(200)
    expect(screen.getByTestId('health-wall-filter-healthy')).toHaveTextContent('500')
  })

  it('英文实例计数允许按组换行，标签和数字保持在一起', async () => {
    await i18n.changeLanguage('en')
    renderWithProviders(<HealthWall enabled />)
    const cell = await screen.findByRole('link', { name: 'node-good Healthy' })
    const row = within(cell).getByText('running 3').parentElement
    expect(row).toHaveClass('flex-wrap', 'whitespace-nowrap')
    expect(within(cell).getByText('crashed 0').parentElement).toBe(row)
    expect(within(cell).getByText('stopped 1').parentElement).toBe(row)
  })
})
