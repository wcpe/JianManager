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

test('拖动服务器靠近列表边缘会持续滚动，返回中间或取消后停止', async ({ page }) => {
  // mock 首页录制跟踪时，单次跨进程定位实测超过 2 秒。用页内动画帧观测原生拖动。
  test.setTimeout(120_000)
  await page.addInitScript(() => {
    localStorage.setItem('sidebar.collapsed', '0')
    localStorage.setItem('jm.sidebar.groupMode', 'free')
  })
  await login(page)
  const list = page.locator('[data-slot="sidebar-resource-list"]')
  const row = list.locator('[draggable=true]').first()
  await expect(row).toBeVisible()
  const start = (await row.boundingBox())!
  await page.mouse.move(start.x + 32, start.y + 12)
  await page.mouse.down()
  await page.mouse.move(start.x + 46, start.y + 18, { steps: 5 })
  const rect = (await list.boundingBox())!
  const viewport = await list.elementHandle()
  const move = (y: number) => page.mouse.move(rect.x + 60, rect.y + y, { steps: 3 })
  const expectStopped = async () => {
    const { start, end } = await viewport.evaluate(async el => {
      const start = el.scrollTop
      const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
      await frame()
      await new Promise(resolve => setTimeout(resolve, 200))
      await frame()
      return { start, end: el.scrollTop }
    })
    expect(end).toBe(start)
    return end
  }
  await move(rect.height - 32)
  await page.waitForFunction(el => el.scrollTop > Math.max(620, el.clientHeight), viewport, { timeout: 30_000 })
  await move(rect.height / 2)
  const paused = await expectStopped()
  await move(32)
  await page.waitForFunction(({ el, top }) => el.scrollTop < top - 100, { el: viewport, top: paused }, { timeout: 30_000 })
  await page.keyboard.press('Escape')
  await page.mouse.up()
  await expectStopped()
})
