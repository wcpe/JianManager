import { beforeEach, describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'

import { loginMockUser } from '@/test/auth'
import { renderWithProviders } from '@/test/render'
import InstanceConsolePage from './InstanceConsolePage'

/** 
 *：详情页 Tab 显隐只由能力画像 `capabilities` 决定（画像权威）。
 * devmock 详情响应下发 capabilities；实例 1=backend、2=proxy、30=generic/beacon（见 instance.ts 种子）。
 */
async function tabBar() {
  const bar = await screen.findByRole('tablist')
  return bar
}

describe('InstanceConsolePage 能力画像门控', () => {
  beforeEach(() => {
    loginMockUser()
  })

  it('backend（id=1）：10 Tab 含监控/业务/Bot/进程（FR-584 进程能力补落），无子服拓扑', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={1} />)
    const bar = await tabBar()
    for (const label of ['概览', '控制台', '文件配置', '监控', '玩家', '插件', '备份定时', '业务', 'Bot', '设置', '进程']) {
      expect(within(bar).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    // 子服拓扑是 BC 代理专有，不出现；进程页签自 FR-584 起补落 backend
    // （后端同是 java 进程，JVM 启动参数编辑与进程指标需要入口）。
    expect(within(bar).queryByRole('tab', { name: '子服拓扑' })).toBeNull()
  })

  it('proxy（id=2）：有子服拓扑/进程/健康/配置，无监控(TPS)/业务/Bot', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={2} />)
    const bar = await tabBar()
    for (const label of ['子服拓扑', '玩家', '插件', '进程', '健康检查', '配置', '设置']) {
      expect(within(bar).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['监控', '业务', 'Bot']) {
      expect(within(bar).queryByRole('tab', { name: label })).toBeNull()
    }
  })

  it('generic/beacon（id=30）：仅有通用 Tab，无任何 MC 专有 Tab', async () => {
    renderWithProviders(<InstanceConsolePage instanceId={30} />)
    const bar = await tabBar()
    for (const label of ['概览', '控制台', '文件配置', '进程', '健康检查', '配置', '备份定时', '设置']) {
      expect(within(bar).getByRole('tab', { name: label })).toBeInTheDocument()
    }
    for (const label of ['监控', '玩家', '插件', '业务', 'Bot']) {
      expect(within(bar).queryByRole('tab', { name: label })).toBeNull()
    }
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
