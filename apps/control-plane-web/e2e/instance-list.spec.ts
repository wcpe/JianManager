import { test, expect } from '@playwright/test'
import { login } from './helpers'

/** 
 *实例列表页重设计（1000+ 实例）· 单机（Playwright + mock 模式）验收。
 * 验证千台实例下的分页搜索、聚合和跨页筛选候选。虚拟渲染只挂载可视窗口。
 * 证据落 .tmp/acceptance。
 */

test('实例列表首屏走服务端分页搜索，不拉裸数组', async ({ page }) => {
  await login(page)

  // 在导航到 /instances 之前挂请求监听，捕获首屏所有 /api/v1/instances* 请求。
  const instancePaths: string[] = []
  page.on('request', (req) => {
    const { pathname } = new URL(req.url())
    if (pathname.startsWith('/api/v1/instances')) instancePaths.push(pathname)
  })

  await page.goto('/instances?view=list')

  // 列表视图首屏表格壳就位（服务端分页），data-total-count 反映 1200 规模数据集。
  const surface = page.getByTestId('instances-table-virtual')
  await expect(surface).toBeVisible()
  await expect
    .poll(async () => Number((await surface.getAttribute('data-total-count')) ?? '0'))
    .toBeGreaterThanOrEqual(1000)

  // 首屏必须请求分页搜索 + 聚合端点。
  await expect.poll(() => instancePaths).toContain('/api/v1/instances/search')
  await expect.poll(() => instancePaths).toContain('/api/v1/instances/aggregate')

  // 首屏绝不请求裸数组列表端点 GET /instances（1200 全量拉取）。
  expect(instancePaths).not.toContain('/api/v1/instances')

  // 先等待虚拟行实际挂载，再断言可视窗口 + overscan 远少于 1200 全量行/卡片。
  const virtualRows = surface.locator('tbody tr')
  await expect.poll(() => virtualRows.count()).toBeGreaterThan(0)
  const renderedCount = await virtualRows.count()
  expect(renderedCount).toBeLessThan(80)

  await page.screenshot({ path: '../.tmp/acceptancesingle-machine-instances.png', fullPage: false })
})

test('URL 深链刷新后恢复筛选/排序/视图', async ({ page }) => {
  await login(page)

  const searchQueries: URLSearchParams[] = []
  page.on('request', (req) => {
    const url = new URL(req.url())
    if (url.pathname === '/api/v1/instances/search') searchQueries.push(url.searchParams)
  })

  // 深链带全套 URL 状态：搜索词 / 状态 / 列表视图 / 排序字段+方向 / 每页数量。
  await page.goto('/instances?q=server&status=RUNNING&view=list&sort=name&order=desc&pageSize=50')

  // 视图与控件从 URL 恢复。
  await expect(page.getByRole('searchbox', { name: '搜索实例' })).toHaveValue('server')
  await expect(page.getByRole('button', { name: '列表视图' })).toHaveAttribute('aria-pressed', 'true')

  // URL 状态确实下发到服务端分页搜索请求（而非前端假分页）。
  await expect
    .poll(() =>
      searchQueries.some(
        (p) =>
          p.get('q') === 'server' &&
          p.get('status') === 'RUNNING' &&
          p.get('sort') === 'name' &&
          p.get('order') === 'desc' &&
          p.get('pageSize') === '50',
      ),
    )
    .toBe(true)
})

test('翻页复用同一份筛选候选，可直接选中其他页的标签', async ({ page }) => {
  await login(page)
  const options: URLSearchParams[] = []
  const counts: URLSearchParams[] = []
  page.on('request', (request) => {
    const { pathname, searchParams } = new URL(request.url())
    if (pathname === '/api/v1/instances/filter-options') options.push(searchParams)
    if (pathname === '/api/v1/instances/aggregate') counts.push(searchParams)
  })
  await page.goto('/instances?view=list&groupBy=none&sort=name&pageSize=50')
  const table = page.getByTestId('instances-table-virtual')
  const tag = page.getByRole('combobox', { name: '标签', exact: true })
  await expect(tag).toBeEnabled()
  await expect(table).toBeVisible()
  const pageTwo = page.waitForResponse((response) => {
    const url = new URL(response.url())
    return url.pathname === '/api/v1/instances/search' && url.searchParams.get('page') === '2'
  })
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  const result = await (await pageTwo).json() as { items: { name: string }[] }
  expect(result.items.some((item) => item.name === 'survival-world')).toBe(false)
  await tag.click()
  const world = page.getByRole('option', { name: 'world', exact: true })
  await expect(world).toBeVisible()
  expect(options).toHaveLength(1)
  expect([...options[0]!.keys()]).toEqual([])
  expect(counts.filter((params) => params.size === 0)).toHaveLength(1)
  await world.click()
  await expect(table).toHaveAttribute('data-total-count', '1')
  await expect(table.getByText('survival-world', { exact: true })).toBeVisible()
  const selected = new URL(page.url()).searchParams
  expect(selected.get('tag')).toBe('world')
  expect(selected.has('page')).toBe(false)
})
