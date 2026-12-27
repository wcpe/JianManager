import { test, expect } from '@playwright/test'
import { login } from './helpers'

/** 
 *趋势图增强 · 单机（Playwright + mock 模式）验收。
 * TimeSeriesChart：多序列常驻图例、窄幅指标 Y 轴 auto domain、空态 i18n。
 * 在指标最丰富的实例监控页断言（该图组件全站复用）。证据落 .tmp/acceptance。
 */

test('多序列图例 + 空态 i18n（TimeSeriesChart）', async ({ page }) => {
  await login(page)
  // 趋势图由独立时序请求驱动，导航前监听响应，避免整套慢速运行时在数据回填前断言。
  const seriesResponsePromise = page.waitForResponse((response) => {
    const request = response.request()
    return request.method() === 'GET' && new URL(response.url()).pathname === '/api/v1/metrics/series'
  })
  await page.goto('/instances/1?tab=metrics')
  const seriesResponse = await seriesResponsePromise
  expect(seriesResponse.ok()).toBe(true)

  // 容量预测异步显示「实例堆内存」。按完整标题定位图表，避免依赖两个请求的返回顺序。
  const charts = page.getByTestId('monitor-section-metrics').locator('[data-slot="panel"]')
  const heap = charts.filter({ has: page.getByText('堆内存', { exact: true }) })
  await expect(heap.getByText('堆内存', { exact: true })).toBeVisible()
  await expect(heap.getByText('上限', { exact: true })).toBeVisible()
  await expect(heap.getByText('已用', { exact: true })).toBeVisible()

  // 模拟数据只有分世界区块，空态必须来自实体面板。
  const entities = charts.filter({ has: page.getByText('分世界实体', { exact: true }) })
  await expect(entities.getByText('分世界实体', { exact: true })).toBeVisible()
  await expect(entities.getByText('暂无数据', { exact: true })).toBeVisible()

  await page.screenshot({ path: '../.tmp/acceptancesingle-machine-charts.png', fullPage: true })
})
