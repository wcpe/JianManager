import { test, expect } from '@playwright/test'
import { devMockModuleURL, login } from './helpers'

for (const width of [1280, 390]) {
  test.describe(`运维文件夹 ${width}px`, () => {
    test.use({ viewport: { width, height: 844 }, hasTouch: width < 640 })

    test('进入文件夹可看到首屏外的成员，搜索能跨目录并恢复路径', async ({ page }) => {
      await page.addInitScript(() => {
        localStorage.setItem('sidebar.collapsed', '0')
        localStorage.setItem('jm.sidebar.groupMode', 'groupTree')
      })
      await login(page)
      if (width < 640) {
        await page.locator('[data-slot="mobile-nav-trigger"]').click()
        await page.getByRole('tab', { name: '服务器', exact: true }).click()
      }
      const panel = page.getByTestId('sidebar-resource-panel')
      await expect(panel).toHaveCount(1)
      await expect(panel.getByTestId('sidebar-group-row-2')).toBeVisible()
      // 修改已加载窗口外的模拟数据，只有真正查询该子树才会出现这些新名称。
      await page.evaluate(async ({ path, client }) => {
        const { db } = await import(path)
        db('instances').update(1, { name: 'zone-10', serverPort: 25001 })
        db('instances').update(11, { name: 'zone-2', serverPort: 25002 })
        db('instanceGroupMembers').insert({ groupId: 2, instanceId: 11 })
        const { queryClient } = await import(client)
        await queryClient.invalidateQueries({ queryKey: ['instanceGroups'] })
      }, { path: devMockModuleURL('db/index.ts'), client: '/src/lib/shared/query-client.ts' })
      await panel.getByRole('button', { name: '进入文件夹 生存', exact: true }).click()
      const names = panel.locator('[data-slot="sidebar-row-name"]')
      await expect(names).toHaveText(['zone-2', 'zone-10'])
      await panel.getByRole('button', { name: '筛选与排序' }).click()
      await page.getByRole('menuitemradio', { name: '按端口' }).click()
      await expect(names).toHaveText(['zone-10', 'zone-2'])
      await expect(panel.getByText(':25001', { exact: true })).toBeVisible()
      await panel.getByRole('textbox', { name: '搜索服务器' }).fill('creative-1')
      await expect(panel.getByText('creative-1', { exact: true })).toBeVisible()
      await panel.getByRole('button', { name: '清空搜索' }).click()
      await expect(names).toHaveText(['zone-10', 'zone-2'])
      await panel.getByRole('button', { name: '返回上级' }).click()
      await expect(panel.getByRole('button', { name: '切换目录' })).toHaveText('亚洲区')
      await panel.getByRole('button', { name: '切换目录' }).click()
      await page.getByRole('menuitem', { name: '根目录' }).click()
      await expect(panel.getByTestId('sidebar-group-row-1')).toBeVisible()
      await expect(panel.getByRole('button', { name: '返回上级' })).toHaveCount(0)
      await panel.getByRole('combobox', { name: '分组方式' }).click()
      await page.getByRole('option', { name: '全部服务器', exact: true }).click()
      await expect(panel.getByTestId('sidebar-group-row-1')).toHaveCount(0)
      expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    })
  })
}
