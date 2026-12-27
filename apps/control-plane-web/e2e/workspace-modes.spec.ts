import { test, expect } from '@playwright/test'
import { login } from './helpers'

/** 
 *167/168 可组合卡片工作区 / 跨实例超级工作台 / 工作区导播台 · 单机（Playwright + mock）验收。
 * 共享 WorkspaceCard 卡壳 + 预设引擎（7 功能卡 + 预设持久化）；/super 跨实例拼合；/director 场景轮播。
 * 证据落 .tmp/acceptance|167|168/。
 */

test('超级工作台: 实例库 + 另存为预设 + 可组合画布', async ({ page }) => {
  await login(page)
  await page.goto('/super')
  // SuperWorkbenchPage 为路由级懒加载 chunk：CI 首次进入需现编译该 chunk（含 react-grid-layout 等重依赖），
  // 期间渲染 Suspense fallback（「加载中...」），故首屏断言必须放宽超时（默认 5s 会假失败）。
  await expect(page.getByText('实例库').first()).toBeVisible() // 跨实例实例库拖拽源
  await expect(page.getByRole('button', { name: '另存为预设' })).toBeVisible() // 预设持久化
  await expect(page.getByText(/拖实例加默认卡组.*拖功能加单卡/)).toBeVisible() // 卡片=实例×功能 拼合
  await page.screenshot({ path: '../.tmp/acceptance/super-workbench/single-machine-super.png', fullPage: false })
})

test('导播台: 轮播 + 场景切换 + 添加场景', async ({ page }) => {
  await login(page)
  await page.goto('/director')
  // DirectorConsolePage 同为路由级懒加载 chunk，首屏断言须放宽超时（默认 5s 会假失败，同 ）。
  await expect(page.getByRole('button', { name: '轮播' })).toBeVisible() // 定时轮播
  await expect(page.getByRole('button', { name: '下一个场景' })).toBeVisible() // 瞬切
  await expect(page.getByRole('button', { name: '添加场景' })).toBeVisible()
  await expect(page.getByText(/先到超级工作台拼好布局.*另存为预设/)).toBeVisible() // 预设→场景工作流
  await page.screenshot({ path: '../.tmp/acceptance/director-canvas/single-machine-director.png', fullPage: false })
})

test('旧监控链接进入实例工作区，切换分区时保留查询参数', async ({ page }) => {
  await login(page)
  await page.goto('/instances/1?tab=metrics&keep=1')
  const workspace = page.locator('[data-page="instance-console"]').getByTestId('monitor-workspace')
  const checkSection = async (section: string) => {
    await expect(page).toHaveURL((url) =>
      url.searchParams.get('tab') === 'monitor' && url.searchParams.get('section') === section &&
      url.searchParams.get('keep') === '1')
    await expect(workspace.getByTestId(`monitor-subtab-${section}`)).toHaveAttribute('aria-selected', 'true')
    await expect(workspace.getByTestId(`monitor-section-${section}`)).toBeVisible()
  }
  await checkSection('metrics')
  await expect(workspace.getByRole('heading', { name: '历史指标' })).toBeVisible()
  await workspace.getByRole('tab', { name: '服务端状态', exact: true }).click()
  await checkSection('server')
  await expect(workspace.getByTestId('monitor-section-metrics')).toBeHidden()
  await workspace.getByRole('tab', { name: '指标趋势', exact: true }).click()
  await checkSection('metrics')
  await expect(workspace.getByTestId('monitor-section-server')).toBeHidden()
  // /super 提供该实例的可组合画布引擎（预设持久化）
  await page.goto('/super')
  await expect(page.getByRole('button', { name: '另存为预设' })).toBeVisible()
})
