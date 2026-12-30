import { expect, test } from '@playwright/test'
import { login } from './helpers'

test.describe('小屏实例操作', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true })

  test('卡片选择跨视图保留，换筛选清空，取消删除不提交', async ({ page }) => {
    await login(page)
    await page.goto('/instances?q=survival-1')
    const surface = page.locator('[data-page="instances"]')
    const card = surface.getByTestId('instance-worktable-card').filter({
      has: page.getByRole('button', { name: 'survival-1', exact: true }),
    })
    await card.getByRole('checkbox').tap()
    await surface.getByRole('button', { name: '批量操作' }).tap()
    const batch = page.getByRole('dialog', { name: '批量操作' })
    await expect(batch.getByRole('button', { name: '批量重启' })).toBeEnabled()
    await page.keyboard.press('Escape')
    await surface.getByRole('button', { name: '列表视图' }).tap()
    const list = surface.getByTestId('instances-table-virtual')
    await expect(list.getByRole('checkbox', { name: 'survival-1', exact: true })).toBeChecked()
    await surface.getByRole('searchbox').fill('creative-1')
    await expect(list.getByRole('button', { name: 'creative-1', exact: true })).toBeVisible()
    await expect(surface.getByRole('button', { name: '批量操作' })).toHaveCount(0)
    const row = list.getByRole('row').filter({ has: page.getByRole('button', { name: 'creative-1', exact: true }) })
    const deletes: string[] = []
    page.on('request', request => {
      if (request.method() === 'DELETE') deletes.push(new URL(request.url()).pathname)
    })
    await row.getByRole('button', { name: '更多操作' }).tap()
    await page.getByRole('menuitem', { name: '删除', exact: true }).tap()
    const dialog = page.getByRole('dialog', { name: /删除实例/ })
    const submit = dialog.getByRole('button', { name: '删除', exact: true })
    await dialog.getByRole('textbox').fill('wrong')
    await expect(submit).toBeDisabled()
    await dialog.getByRole('textbox').fill('creative-1')
    await expect(submit).toBeEnabled()
    await dialog.getByRole('button', { name: '取消' }).tap()
    await expect(dialog).toBeHidden()
    await expect(row).toBeVisible()
    expect(deletes).toEqual([])
  })

  test('窄屏、侧栏断点和桌面下卡片主操作不越界', async ({ page }) => {
    await login(page)
    await page.goto('/instances?q=survival-1')
    const first = page.getByTestId('instance-worktable-card').first()
    await expect(first.getByRole('button', { name: '停止', exact: true })).toBeVisible()
    for (const [width, height] of [[320, 568], [640, 640], [768, 1024], [1122, 629], [1440, 900]] as const) {
      await page.setViewportSize({ width, height })
      await expect.poll(() => first.evaluate(card => {
        const box = card.getBoundingClientRect()
        return Array.from(card.querySelectorAll('button')).every(button => {
          const rect = button.getBoundingClientRect()
          return !rect.width || (rect.left >= box.left && rect.right <= box.right && rect.bottom <= box.bottom)
        }) && document.documentElement.scrollWidth <= window.innerWidth
      })).toBe(true)
      await expect(first.getByRole('button', { name: '停止', exact: true })).toBeInViewport()
    }
  })
})

test('每页 100 台时，滚到页尾也会请求对应的监控与业务状态', async ({ page }) => {
  await login(page)
  await page.evaluate(() => localStorage.setItem('jm.instances.columns', JSON.stringify(['business', 'metrics'])))
  const batches: string[][] = []
  const ids: number[][] = []
  page.on('request', request => {
    if (request.method() !== 'POST') return
    const path = new URL(request.url()).pathname
    if (path === '/api/v1/metrics/series/batch') batches.push(request.postDataJSON().targetIds)
    if (path === '/api/v1/instances/business/status/batch') ids.push(request.postDataJSON().instanceIds)
  })
  const result = page.waitForResponse(response => {
    const url = new URL(response.url())
    return url.pathname === '/api/v1/instances/search' && url.searchParams.get('pageSize') === '100' && url.searchParams.get('sort') === 'createdAt'
  })
  await page.goto('/instances?view=list&pageSize=100&groupBy=none')
  const { items } = await (await result).json() as { items: { id: number; uuid: string; name: string }[] }
  expect(items).toHaveLength(100)
  const last = items[99]!
  const table = page.getByTestId('instances-table-virtual')
  const row = table.locator('tbody tr').last()
  await expect(row).toContainText(last.name)
  await row.scrollIntoViewIfNeeded()
  await expect.poll(() => [batches.flat().includes(last.uuid), ids.flat().includes(last.id)], { timeout: 10000 }).toEqual([true, true])
  expect([...batches, ...ids].every(batch => batch.length <= 50)).toBe(true)
  await expect(row).toContainText('2/2 正常')
})

test('模拟 Docker 可用时可以创建、修改限额和确认删除', async ({ page }) => {
  await login(page)
  const name = 'container-trial-' + 'v'.repeat(96)
  await page.goto('/instances/new')
  await page.getByPlaceholder('Survival Server').fill(name)
  await page.getByRole('button', { name: '选择节点' }).click()
  await page.getByRole('button', { name: /alpha/ }).click()
  const next = page.getByRole('button', { name: '下一步' })
  await next.click()
  await page.getByRole('button', { name: /daemon/ }).click()
  await page.getByRole('button', { name: 'docker', exact: true }).click()
  await next.click()
  await expect(page.getByText(/Docker 29.4.1 可用/)).toBeVisible()
  await page.getByRole('button', { name: '一键填充' }).click()
  await page.getByPlaceholder('2048').fill('512')
  await next.click()
  const created = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/v1/instances')
  await page.getByRole('button', { name: '创建', exact: true }).click()
  const response = await created
  expect(response.ok()).toBe(true)
  expect(response.request().postDataJSON()).toMatchObject({ name, processType: 'docker', memLimitMb: 512 })
  const { id } = await response.json() as { id: number }
  const card = page.getByTestId('instance-worktable-card').filter({ hasText: name })
  const more = card.getByRole('button', { name: '更多操作' })
  await more.click()
  await page.getByRole('menuitem', { name: '资源限额' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByPlaceholder('2048').fill('768')
  const updated = page.waitForResponse(r => r.request().method() === 'PUT' && r.url().endsWith('/instances/' + id))
  await dialog.getByRole('button', { name: '保存' }).click()
  expect((await updated).request().postDataJSON()).toMatchObject({ memLimitMb: 768 })
  await expect(dialog).toBeHidden()
  // 不带分隔符的长名称曾将确认和取消按钮挤到视口外，窄屏上无法删除。
  await page.setViewportSize({ width: 320, height: 480 })
  await more.click()
  await page.getByRole('menuitem', { name: '删除', exact: true }).click()
  await dialog.getByRole('textbox').fill(name)
  await expect(dialog.getByRole('button', { name: '取消', exact: true })).toBeInViewport({ ratio: 1 })
  await expect(dialog.getByRole('button', { name: '删除', exact: true })).toBeInViewport({ ratio: 1 })
  await expect.poll(() => dialog.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
  const removed = page.waitForResponse(r => r.request().method() === 'DELETE' && r.url().endsWith('/instances/' + id))
  await dialog.getByRole('button', { name: '删除', exact: true }).click()
  expect((await removed).ok()).toBe(true)
  await expect(card).toHaveCount(0)
})

test('手机连续切换显示条件并恢复刚保存的视图', async ({ page }) => {
  test.setTimeout(120_000)
  await page.setViewportSize({ width: 390, height: 844 })
  await login(page)
  await page.goto('/instances')
  const surface = page.locator('[data-page="instances"]')
  const search = surface.getByRole('searchbox')
  await search.fill('survival-1')
  await surface.getByRole('button', { name: '视图', exact: true }).click()
  await page.getByRole('menuitem', { name: /保存当前视图/ }).click()
  const dialog = page.getByRole('dialog', { name: '保存当前视图' })
  await dialog.getByRole('textbox').fill('晨间巡检')
  await dialog.getByRole('button', { name: '保存' }).click()
  await surface.getByRole('button', { name: '清除筛选' }).click()
  await surface.getByRole('button', { name: '视图', exact: true }).click()
  await page.getByRole('menuitem').filter({ hasText: '晨间巡检' }).click()
  await expect(search).toHaveValue('survival-1')
  await surface.getByRole('button', { name: '列表视图' }).click()
  await surface.getByRole('button', { name: '显示', exact: true }).click()
  for (const name of ['名称', '降序', '100 条', '升序', '按节点']) {
    await page.getByRole('menuitemradio', { name, exact: true }).click()
  }
  await expect.poll(() => {
    const params = new URL(page.url()).searchParams
    return ['q', 'view', 'sort', 'order', 'pageSize', 'groupBy'].map(key => params.get(key))
  }).toEqual(['survival-1', 'list', 'name', null, '100', 'node'])
})
