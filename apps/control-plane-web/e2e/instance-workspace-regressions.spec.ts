import { expect, test, type Response } from '@playwright/test'
import { login } from './helpers'

test('个人布局连续创建文件夹，第二次全量保存保留第一次的结果', async ({ page }) => {
  await page.setViewportSize({ width: 1360, height: 890 })
  await page.addInitScript(() => {
    localStorage.setItem('sidebar.collapsed', '0')
    localStorage.setItem('jm.sidebar.groupMode', 'free')
  })
  const layoutRequest = (method: string) => (response: Response) =>
    response.request().method() === method && new URL(response.url()).pathname.endsWith('/sidebar/free-layout')
  const loaded = page.waitForResponse(layoutRequest('GET'))
  await login(page)
  expect((await loaded).ok()).toBe(true)
  const create = async (name: string) => {
    await page.getByTestId('sidebar-resource-new-folder').click()
    await page.getByTestId('sidebar-free-folder-name-input').fill(name)
    const saved = page.waitForResponse(layoutRequest('PUT'))
    await page.getByTestId('sidebar-free-folder-name-submit').click()
    const response = await saved
    expect(response.ok()).toBe(true)
    const layout: { root: { type: string; name?: string }[] } = await response.json()
    return layout.root.filter((item) => item.type === 'folder').map((item) => item.name)
  }
  expect(await create('大厅分区')).toContain('大厅分区')
  expect(await create('生存分区')).toEqual(expect.arrayContaining(['大厅分区', '生存分区']))
})

test('实例启动参数在设置分区和工作区之间切换后保留，探针目录初次打开即可用', async ({ page }) => {
  await login(page)
  await page.goto('/instances/1?tab=settings&section=launch')
  const input = page.locator('#launch-cmd')
  await expect(input).toBeVisible()
  if (await input.getAttribute('readonly') !== null) await page.getByTestId('launch-mode-toggle').click()
  await input.fill('java -jar example.jar --draft')
  await expect(page.getByTestId('launch-save')).toBeEnabled()
  await page.getByTestId('instance-settings-nav-env').click()
  await expect(page.getByTestId('instance-settings-env')).toBeVisible()
  await page.getByTestId('instance-settings-nav-launch').click()
  await expect(input).toHaveValue('java -jar example.jar --draft')
  await page.getByRole('tab', { name: '监控', exact: true }).click()
  await page.getByTestId('monitor-subtab-diagnostics').click()
  await expect(page.getByTestId('probe-category-threads')).toBeVisible()
  await page.getByRole('tab', { name: '设置', exact: true }).click()
  await page.getByTestId('instance-settings-nav-launch').click()
  await expect(input).toHaveValue('java -jar example.jar --draft')
  await expect(page.getByTestId('launch-save')).toBeEnabled()
})

test('无效设置分区回到概览，环境变量草稿在切换分区后仍可保存', async ({ page }) => {
  await login(page)
  await page.goto('/instances/1?tab=settings&section=not-existing&keep=abc')
  await expect(page.getByTestId('instance-settings-overview')).toBeVisible()
  await expect(page).toHaveURL((url) => url.searchParams.get('section') === 'overview' && url.searchParams.get('keep') === 'abc')

  await page.getByTestId('instance-settings-nav-env').click()
  const add = page.getByTestId('env-add')
  const rows = page.getByTestId('env-row')
  await expect(add).toBeEnabled()
  const count = await rows.count()
  await add.click()
  await expect(rows).toHaveCount(count + 1)
  const key = rows.last().getByPlaceholder('KEY', { exact: true })
  const value = rows.last().getByPlaceholder('value', { exact: true })
  await key.fill('WORKSPACE_SAMPLE')
  await value.fill('demo-text')
  await expect(page.getByTestId('env-unsaved-badge')).toBeVisible()

  await page.getByTestId('instance-settings-nav-launch').click()
  await expect(page.locator('#launch-cmd')).toBeVisible()
  await page.getByTestId('instance-settings-nav-env').click()
  await expect(rows).toHaveCount(count + 1)
  await expect(key).toHaveValue('WORKSPACE_SAMPLE')
  await expect(value).toHaveValue('demo-text')
  await expect(page.getByTestId('env-save')).toBeEnabled()
})

test('F11 在普通终端和专注终端之间往返', async ({ page }) => {
  await login(page)
  await page.goto('/instances/1?tab=terminal')
  const terminal = page.getByTestId('terminal-pane-body')
  const focused = page.getByTestId('console-immersive-mode')
  await expect(terminal).toBeVisible()
  await page.keyboard.press('F11')
  await expect(focused).toBeVisible()
  await page.keyboard.press('F11')
  await expect(focused).toHaveCount(0)
  await expect(terminal).toBeVisible()
})
