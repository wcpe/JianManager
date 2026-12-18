import { test, expect } from '@playwright/test'
import { login, selectComboboxOption, waitForMockReady } from './helpers'

/**
 * 隔离模拟服务下的本地交互与视觉验证；不涉及真实仓库或节点。
 *
 * 【为何断言只依赖种子、不依赖用例内写入的跨页状态】内存假后端（MSW）跑在页面里，
 * 每次整页加载都会重播种子（见 main.tsx 的 `applyPersistedMockRuntime`）。因此：
 * - 「整页加载后仍要看到策略」只能落在 devmock 预置策略的实例 1（survival-1）上；
 * - 「首次配置 / 空库」用无策略种子的实例 2（lobby-proxy）；
 * - 「立即备份」要求实例已停止（种子：lobby-proxy、creative-plot），否则按钮恒为禁用。
 */
test.setTimeout(120_000)

test('首次配置策略、保留确认与中英文明暗主题', async ({ page }) => {
  await login(page)
  await page.goto('/backups')
  await waitForMockReady(page)
  await selectComboboxOption(page, '选择实例', 'lobby-proxy')
  await page.getByRole('tab', { name: '世界备份' }).click()
  await expect(page).toHaveURL(/instanceId=2&tab=world/)
  // 实例已停止但尚无策略：仍不允许备份。
  await expect(page.getByRole('button', { name: '立即备份' })).toBeDisabled()
  await expect(page.getByText('尚未配置世界备份策略')).toBeVisible()
  const consoleErrors: string[] = []
  page.on('pageerror', (error) => consoleErrors.push(error.message))
  page.on('console', (message) => { if (message.type() === 'error') consoleErrors.push(message.text()) })

  await page.getByRole('button', { name: '配置策略' }).click()
  const policyDialog = page.getByRole('dialog', { name: /配置策略/ })
  const storage = policyDialog.getByRole('combobox', { name: '专用 S3 备份渠道' })
  await expect(storage.locator('option')).toHaveCount(2)
  await storage.selectOption('1')
  await expect(policyDialog.locator('code')).toHaveText('prod/world-backups/i-lobby')
  await policyDialog.getByLabel('仓库密码环境变量名').fill('JM_WORLD_BACKUP_LOBBY')
  await policyDialog.getByLabel('世界目录').fill('moon\nmine')
  await policyDialog.getByLabel('插件持久数据目录').fill('plugins/Map/tiles')
  await policyDialog.getByRole('switch', { name: '定时备份' }).click()
  await policyDialog.getByLabel('保留最近快照数').fill('9')
  await policyDialog.getByRole('button', { name: '保存' }).click()
  const warning = page.getByRole('dialog', { name: '确认保留策略' })
  await expect(warning).toContainText('lobby-proxy')
  await expect(warning).toContainText('s3-primary')
  await expect(warning).toContainText('最近 9 份')
  await warning.getByRole('button', { name: '取消' }).click()
  await policyDialog.getByRole('button', { name: '保存' }).click()
  await page.getByRole('button', { name: '确认并保存' }).click()
  await expect(page.getByRole('button', { name: '编辑策略' })).toBeEnabled()
  await expect(page.getByText('prod/world-backups/i-lobby')).toBeVisible()
  await expect(page.getByText('plugins/Map/tiles')).toBeVisible()
  await expect(page.getByText('保留最近 9 份')).toBeVisible()
  await page.screenshot({ path: '../.tmp/world-web/world-policy-light-zh.png', fullPage: true })

  await page.evaluate(() => localStorage.setItem('theme', 'dark'))
  await page.evaluate(() => localStorage.setItem('language', 'en'))
  // 整页加载会重播种子：改看带策略种子的实例 1，同时覆盖运行中实例的停写提示。
  await page.goto('/backups?instanceId=1&tab=world')
  await waitForMockReady(page)
  // mock 就绪前穿透到空端口的请求（见 helpers.waitForMockReady）不算页面缺陷，就绪后重新计错。
  consoleErrors.length = 0
  await expect(page.locator('html')).toHaveClass(/dark/)
  await expect(page.getByRole('tab', { name: 'World backups' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Edit policy' })).toBeEnabled()
  await expect(page.getByText('Stop unconfirmed')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Back up now' })).toBeDisabled()
  await expect(page.getByText('Keep latest 12')).toBeVisible()
  await page.screenshot({ path: '../.tmp/world-web/world-policy-dark-en.png', fullPage: true })
  expect(consoleErrors).toEqual([])
})

test('手动备份、执行记录和任务中心成功路径', async ({ page }) => {
  await login(page)
  await page.goto('/backups')
  await waitForMockReady(page)
  // creative-plot 是已停止的后端实例；creative-1 的种子状态是 CRASHED，不能用来备份。
  await selectComboboxOption(page, '选择实例', 'creative-plot')
  await page.getByRole('tab', { name: '世界备份' }).click()
  await page.getByRole('button', { name: '配置策略' }).click()
  const dialog = page.getByRole('dialog', { name: /配置策略/ })
  await dialog.getByRole('combobox', { name: '专用 S3 备份渠道' }).selectOption('1')
  await dialog.getByLabel('仓库密码环境变量名').fill('JM_WORLD_BACKUP_CREATIVE')
  await dialog.getByLabel('世界目录').fill('world_custom\nworld_custom_nether')
  await dialog.getByLabel('插件持久数据目录').fill('plugins/Map/tiles\nplugins/Foo/race_data')
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect(page.getByRole('button', { name: '编辑策略' })).toBeEnabled()
  await page.getByRole('button', { name: '立即备份' }).click()
  await expect(page.getByText('快照成功', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: '任务详情' })).toBeVisible()
  const snapshot = await page.locator('[data-slot="panel"]').getByRole('code').first().textContent()
  expect(snapshot?.trim()).toHaveLength(64)
  await page.getByRole('button', { name: '立即备份' }).click()
  await expect(page.getByText('快照成功', { exact: true })).toHaveCount(2)
  const sizes = await page.getByRole('definition').allTextContents()
  expect(sizes.some((text) => text.includes('36.0 KB'))).toBeTruthy()
  await page.getByRole('link', { name: '任务详情' }).first().click()
  await expect(page).toHaveURL(/\/tasks\?task=/)
  await expect(page.getByText('世界备份').first()).toBeVisible()
  await page.screenshot({ path: '../.tmp/world-web/world-task.png', fullPage: true })
})

test('服务启动时保持空库，浏览器直接打开深链', async ({ page }) => {
  await login(page)
  // 实例 2 无策略种子；实例 1 的策略来自种子，整页加载后依然可见。
  await page.goto('/backups?instanceId=2&tab=world')
  await waitForMockReady(page)
  await expect(page.getByRole('button', { name: '立即备份' })).toBeDisabled()
  await expect(page.getByText('尚未配置世界备份策略')).toBeVisible()
  await page.locator('[data-slot="combobox-trigger"]').first().click()
  await expect(page.locator('[data-slot="combobox-content"]')).toBeVisible()
  await page.keyboard.press('Escape')
  await page.goto('/backups?instanceId=1&tab=world')
  await waitForMockReady(page)
  await expect(page.getByText('prod/world-backups/i-survival')).toBeVisible()
  await expect(page.getByText('plugins/Map/tiles')).toBeVisible()
})
