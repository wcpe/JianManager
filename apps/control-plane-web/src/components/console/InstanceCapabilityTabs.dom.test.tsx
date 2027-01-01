import { beforeEach, describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { loginMockUserAs } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 *：详情页 Tab 显隐只由能力画像 `capabilities` 决定（画像权威）。
 * devmock 详情响应下发 capabilities；实例 1=backend、2=proxy、30=generic/beacon（见 instance.ts 种子）。
 */
async function tabBar() {
  const bar = await screen.findByRole('tablist', { name: '实例页签' })
  return bar
}

describe('InstanceConsolePage 能力画像门控', () => {
  beforeEach(() => {
    localStorage.clear()
    loginMockUserAs(10)
  })

  it('裸实例 URL 按当前用户的 follow-last 偏好激活上次页签', async () => {
    localStorage.setItem(
      'jm.instances.consoleTabPreferences.v1.user.1',
      JSON.stringify({ mode: 'follow-last', fixedTab: 'overview', lastTab: 'metrics' }),
    )

    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1' })

    const bar = await tabBar()
    expect(within(bar).getByRole('tab', { name: '监控' })).toHaveAttribute('aria-selected', 'true')
  })

  it('显式 ?tab= 优先于 fixed 偏好，且不丢失其它 query 参数', async () => {
    localStorage.setItem(
      'jm.instances.consoleTabPreferences.v1.user.1',
      JSON.stringify({ mode: 'fixed', fixedTab: 'metrics', lastTab: 'overview' }),
    )

    renderWithProviders(<InstanceConsolePage instanceId={1} />, { route: '/instances/1?tab=players&keep=1' })

    const bar = await tabBar()
    expect(within(bar).getByRole('tab', { name: '玩家' })).toHaveAttribute('aria-selected', 'true')
    expect(window.location.search).toBe('?tab=players&keep=1')
  })

  it('backend（id=1）：能力可见页签默认直接铺开，无子服拓扑，无独立进程/健康页签', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    const bar = await tabBar()
    for (const label of ['概览', '控制台', '文件配置', '插件', '监控', '玩家', '业务', 'Bot', '备份定时', '设置']) {
      expect(within(bar).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['子服拓扑', '进程', '健康检查']) {
      expect(within(bar).queryByRole('tab', { name: label })).toBeNull()
    }
    // jsdom 无真实布局宽度，保守展示全部；空间不足时的动态「更多」由浏览器验收覆盖。
    expect(within(bar).queryByTestId('instance-tab-more')).toBeNull()

    await user.click(within(bar).getByRole('tab', { name: '监控' }))
    const segment = await screen.findByTestId('monitor-tab-segment')
    for (const label of ['指标趋势', '服务端状态', '探针诊断']) {
      expect(within(segment).getByRole('tab', { name: label })).toBeInTheDocument()
    }
  })

  it('proxy（id=2）：合并监控并保留子服拓扑/玩家/插件/配置，包含 Bot，无业务', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={2} />)
    const bar = await tabBar()
    for (const label of ['概览', '控制台', '文件配置', '子服拓扑', '监控', '玩家', '插件', 'Bot', '配置', '设置']) {
      expect(within(bar).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['进程', '健康检查', '业务']) {
      expect(within(bar).queryByRole('tab', { name: label })).toBeNull()
    }
    await user.click(within(bar).getByRole('tab', { name: '监控' }))
    const segment = await screen.findByTestId('monitor-tab-segment')
    expect(screen.getByTestId('monitor-kpi-strip')).toBeInTheDocument()
    const monitorTabs = await within(segment).findByRole('tablist', { name: '监控视图' })
    for (const label of ['进程', '健康检查']) {
      expect(within(monitorTabs).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['指标趋势', '服务端状态', '探针诊断']) {
      expect(within(monitorTabs).queryByRole('tab', { name: label })).toBeNull()
    }
    for (const section of ['metrics', 'server', 'diagnostics'] as const) {
      expect(screen.queryByTestId(`monitor-section-${section}`)).toBeNull()
    }
  })

  it('generic/beacon（id=30）：仅有通用 Tab，无 MC 专有业务入口，监控页仅有 KPI', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={30} />)
    const bar = await tabBar()
    for (const label of ['概览', '控制台', '文件配置', '监控', '配置', '备份定时', '设置']) {
      expect(within(bar).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['进程', '健康检查', '玩家', '插件', '业务', 'Bot']) {
      expect(within(bar).queryByRole('tab', { name: label })).toBeNull()
    }
    await user.click(within(bar).getByRole('tab', { name: '监控' }))
    const segment = await screen.findByTestId('monitor-tab-segment')
    expect(screen.getByTestId('monitor-kpi-strip')).toBeInTheDocument()
    const monitorTabs = await within(segment).findByRole('tablist', { name: '监控视图' })
    for (const label of ['进程', '健康检查']) {
      expect(within(monitorTabs).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['指标趋势', '服务端状态', '探针诊断']) {
      expect(within(monitorTabs).queryByRole('tab', { name: label })).toBeNull()
    }
    for (const section of ['metrics', 'server', 'diagnostics'] as const) {
      expect(screen.queryByTestId(`monitor-section-${section}`)).toBeNull()
    }
  })

  it('页签设置悬浮面板展示当前顺序与默认入口', async () => {
    const user = userEvent.setup()
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    const bar = await tabBar()

    await user.click(within(bar).getByTestId('instance-tab-settings'))
    expect(screen.getByTestId('instance-tab-setting-row-overview')).toBeInTheDocument()
    expect(screen.getByTestId('instance-tab-setting-row-players')).toBeInTheDocument()
    expect(screen.getByTestId('instance-tab-default-follow')).toBeInTheDocument()
    await user.click(screen.getByTestId('instance-tab-default-fixed'))
    expect(screen.getByTestId('instance-tab-default-fixed')).toHaveAttribute('aria-pressed', 'true')
  })

  it('深链落到隐藏 Tab 时回退概览，不白屏', async () => {
    // beacon 画像不含 plugins；?tab=plugins 应回退 overview。
    renderWithProviders(<InstanceConsolePage instanceId={30} />, { route: '/instances/30?tab=plugins' })
    const bar = await tabBar()
    expect(within(bar).getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true')
    expect(within(bar).queryByRole('tab', { name: '插件' })).toBeNull()
    // 概览面板仍渲染（非空白）。
    expect(await screen.findByText('动态与告警')).toBeInTheDocument()
  })
})
