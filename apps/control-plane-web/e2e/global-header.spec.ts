import { test, expect } from '@playwright/test'
import { login } from './helpers'

test('顶栏 集群徽标+搜索+通知+账户 与徽标浮窗查看全部跳筛选', async ({ page }) => {
  await login(page)

  const banner = page.getByRole('banner')
  // 阶段 6 补丁：顶栏只剩「工作区切换 + 全局工具」，不再输出页名/面包屑。
  await expect(banner.getByRole('navigation', { name: 'breadcrumb' })).toHaveCount(0)
  await expect(banner.getByRole('navigation', { name: '工作区' })).toBeVisible()
  await expect(banner.getByRole('button', { name: /搜索服务器/ })).toBeVisible() // 搜索入口
  await expect(banner.getByRole('button', { name: '通知' })).toBeVisible()
  await expect(banner.getByRole('button', { name: '账户' })).toBeVisible()
  await expect(banner.getByRole('button', { name: /运行服务器/ })).toHaveCount(0)
  await banner.getByRole('button', { name: '通知' }).click()
  await expect(page.getByRole('dialog', { name: '消息与待办' })).toBeVisible()
  await page.keyboard.press('Escape')
  await banner.getByRole('button', { name: /集群状态/ }).click()
  const stats = page.getByRole('dialog')
  await expect(stats.getByRole('button', { name: /在线节点/ })).toBeVisible()
  await expect(stats.getByRole('button', { name: /崩溃服务器/ })).toBeVisible()
  await stats.getByRole('button', { name: /运行服务器/ }).click()
  const viewAll = page.getByRole('menuitem', { name: /查看全部|还有 \d+ 个/ })
  await expect(viewAll).toBeVisible()
  await page.screenshot({ path: '../.tmp/acceptancerunning-stat-popover.png' })

  // 浮窗「查看全部」→ 实例列表筛选页。
  await viewAll.click()
  await expect(page).toHaveURL(/\/instances/)
})
