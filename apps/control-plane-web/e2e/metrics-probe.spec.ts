import { expectFullyInViewport } from './viewport'
import { test, expect, type Locator, type Request } from '@playwright/test'
import { login } from './helpers'

const SHOT = (name: string) => ({ path: `../.tmp/acceptance/${name}` })

function isProbeStatus(request: Request) {
  return request.method() === 'GET' && new URL(request.url()).pathname === '/api/v1/instances/1/probe/update'
}

async function expectHistory(monitor: Locator) {
  const history = monitor.getByTestId('monitor-section-metrics')
  await expect(history.getByRole('heading', { name: '历史指标' })).toBeVisible()
  await expect(history.getByRole('tab', { name: '24h', exact: true })).toHaveAttribute('aria-selected', 'true')
  for (const threshold of ['TPS 警戒 18', 'MSPT 危险 75ms', 'CPU 警戒 75%']) {
    await expect(history.getByText(threshold, { exact: true })).toBeVisible()
  }
}

test('运行态：监控显示实时读数和历史阈值，不加载探针管理接口', async ({ page }) => {
  await login(page)
  const probeRequests: string[] = []
  page.on('request', (request) => {
    if (isProbeStatus(request)) probeRequests.push(request.url())
  })
  await page.goto('/instances/1?tab=monitor&section=metrics')
  const monitor = page.getByTestId('monitor-tab-segment')
  const strip = monitor.getByTestId('monitor-kpi-strip')
  await expect(strip.getByTestId('monitor-kpi-health')).toHaveAttribute('data-health-state', 'reachable')
  await expect(strip.getByTestId('monitor-kpi-cpu')).toContainText(/\d+%/)
  await expect(strip.getByTestId('monitor-kpi-memory')).toContainText(/\d+[MG]/)
  await expect(strip.getByTestId('monitor-kpi-threads')).toContainText(/\d+/)
  await expectHistory(monitor)
  await expect(page.getByTestId('probe-settings-card')).toHaveCount(0)
  expect(probeRequests).toEqual([])
  await page.screenshot({ ...SHOT('single-machine-running.png'), fullPage: true })
})

test('探针设置：读取当前实例状态，展示版本选择和更新入口', async ({ page }) => {
  await login(page)
  const [response] = await Promise.all([
    page.waitForResponse((res) => isProbeStatus(res.request())),
    page.goto('/instances/1?tab=settings&section=probe'),
  ])
  expect(response.ok()).toBe(true)
  const probe = page.getByTestId('instance-settings-probe').getByTestId('probe-settings-card')
  await expect(probe.getByText('探针已连接', { exact: true })).toBeVisible()
  await expect(probe.getByRole('combobox', { name: '实例版本' })).toBeEnabled()
  await expect(probe.getByRole('button', { name: '更新探针', exact: true })).toBeEnabled()
  await expect(probe.getByRole('button', { name: '更新并重启', exact: true })).toBeEnabled()
})

test('停机态：收起实时指标，保留不可达状态、端口和历史曲线', async ({ page }) => {
  await login(page)
  // 该后端实例已停机，模拟接口仍可返回上次进程的采样。
  await page.goto('/instances/21?tab=monitor&section=metrics')
  const monitor = page.getByTestId('monitor-tab-segment')
  const strip = monitor.getByTestId('monitor-kpi-strip')
  await expect(strip.getByTestId('monitor-kpi-health')).toHaveAttribute('data-health-state', 'unreachable')
  await expect(strip.getByTestId('monitor-kpi-port-game')).toBeVisible()
  await expectHistory(monitor)
  await expect(page.getByTestId('instance-metric-strip')).toHaveCount(0)
  await expect(monitor.getByTestId('monitor-subtab-metrics')).toContainText('不可用')
  for (const metric of ['cpu', 'memory', 'threads', 'uptime']) {
    await expect(strip.getByTestId(`monitor-kpi-${metric}`)).toHaveCount(0)
  }
  await page.screenshot({ ...SHOT('single-machine-stopped.png'), fullPage: true })
})

test('低高度桌面监控的分区导航在滚动到底后仍完整可见', async ({ page }) => {
  test.setTimeout(120_000)
  await page.setViewportSize({ width: 1024, height: 545 })
  await login(page)
  await page.goto('/instances/1?tab=monitor&section=metrics')

  const panel = page.locator('#instance-tabpanel-monitor')
  const serverTab = page.getByTestId('monitor-subtab-server')
  await expect(page.getByTestId('monitor-section-metrics')).toBeVisible()
  await panel.evaluate((el) => el.scrollTo(0, el.scrollHeight))
  await expectFullyInViewport(serverTab)
  await serverTab.click()
  await expectFullyInViewport(page.getByTestId('instance-process-facts'))
})
