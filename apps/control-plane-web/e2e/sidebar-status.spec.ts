import { expect, test } from '@playwright/test'
import { devMockModuleURL, login } from './helpers'

for (const width of [1280, 320]) {
  test.describe(`侧栏状态与关于页 ${width}px`, () => {
    test.use({ viewport: { width, height: 844 }, hasTouch: width < 640 })

    test('各状态直接可见，停机后无过期指标，手机可查看许可全文', async ({ page }) => {
      await page.addInitScript(() => {
        localStorage.setItem('sidebar.collapsed', '0')
        localStorage.setItem('sidebar.width', '200')
        localStorage.setItem('jm.sidebar.groupMode', 'all')
      })
      await login(page)
      if (width < 640) {
        await page.locator('[data-slot="mobile-nav-trigger"]').click()
        await page.getByRole('tab', { name: '服务器', exact: true }).click()
      }
      const panel = page.getByTestId('sidebar-resource-panel')
      await expect(panel.getByRole('textbox', { name: '搜索服务器' })).toBeVisible()
      await page.evaluate(async path => {
        const { db } = await import(path)
        const instances = db('instances')
        const ids = [1, 2, 3, 10, 11, 12]
        const states = ['RUNNING', 'STOPPED', 'CRASHED', 'STARTING', 'STOPPING', 'DAMAGED']
        ids.forEach((id, i) => instances.update(id, {
          name: 'sample-server-' + i, status: states[i], nodeId: 1,
          statusReason: states[i] === 'CRASHED' ? '进程异常退出' : '',
        }))
      }, devMockModuleURL('db/index.ts'))
      await panel.getByRole('textbox', { name: '搜索服务器' }).fill('sample-server-')
      const cards = panel.getByTestId('sidebar-resource-row')
      const badges = panel.getByTestId('sidebar-instance-status')
      await expect(badges).toHaveText(['运行中', '已关机', '已崩溃', '开机中', '关机中', '已损毁'])
      for (const badge of await badges.all()) {
        await badge.scrollIntoViewIfNeeded()
        expect(await badge.evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight)).toBe(true)
      }
      await expect(cards.nth(2)).toContainText('进程异常退出')
      await expect(cards.nth(1).getByTestId('sidebar-row-metrics')).not.toContainText('TPS')
      await page.goto('/about')
      const about = page.locator('[data-page="about"]')
      await expect(about.getByRole('button', { name: '复制面板版本' })).toBeVisible()
      await about.getByText('MIT License', { exact: true }).click()
      await expect(about.locator('pre')).toContainText('MIT License')
      expect(await about.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    })
  })
}
