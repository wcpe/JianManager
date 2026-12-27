import { resolve } from 'node:path'
import { test, expect, type Page } from '@playwright/test'
import { login } from './helpers'

/** 
 *主机级观测四处新版式的真机截图取证。
 *
 * ## 为何要单独一个 spec
 *的实现（Worker `hostobs` 采集 → 心跳 → CP 入库 → 首页悬浮卡）已落地且有单测，
 * 但 spec 验收要求「在真实浏览器里肉眼看四处新版式」——单测只能证明组件在构造数据下渲染正确，
 * 证明不了整条链路（接口 → 前端 → 版式）在真实页面里是通的。
 *
 * ## 四处版式（对应 spec §6 四个待定项的最终形态）
 * 1. 负载三档（1m / 5m / 15m）——单值看不出「瞬时尖峰」还是「持续爬升」
 * 2. CPU 构成（用户态 / 内核态 / iowait …）——iowait 高是 IO 瓶颈，不是 CPU 不够
 * 3. 分挂载点磁盘——单值只覆盖根分区，`/var` 写满而 `/` 宽松时完全无感
 * 4. 整机 Top 进程 + 进程数——只看受管进程树会得出「我们都闲，为何机器卡」
 *
 * 截图落在 `test-results/host-obs/`，作为验收证据附在交付里。
 */

const SHOT_DIR = 'test-results/host-obs'

/**
 * 打开平台总览（三个资源球所在页），等外壳与页面就绪。
 *
 * `/` 固定渲染总览面板（AI 助手已移至独立路由 `/assistant`），
 * 不再需要 `?home=classic` 这类模式参数。
 */
async function openOverview(page: Page): Promise<void> {
  await page.goto('/')
  await expect(page.locator('[data-slot="console-shell"]'), '控制台外壳就绪').toBeVisible({ timeout: 30_000 })
  await expect(page.locator('[data-page="overview"]'), '总览就绪').toBeVisible({ timeout: 30_000 })
}

/** 侧栏实例按钮的名称也包含 CPU 读数，只在总览中匹配完整的资源球名称。 */
function cpuAttributionTrigger(page: Page) {
  return page.locator('[data-page="overview"]').getByRole('button', { name: '总 CPU 资源归因', exact: true })
}

test.describe('主机级观测版式取证（真浏览器）', () => {
  test.beforeEach(async ({ page }) => {
    test.setTimeout(180_000)
    await login(page)
  })

  test('四处新版式全部渲染并逐块截图', async ({ page }) => {
    await openOverview(page)
    const trigger = cpuAttributionTrigger(page)
    await trigger.hover()
    await expect(trigger).toHaveAttribute('aria-expanded', 'true')
    // 浮层经 Portal 挂载在总览之外，侧栏悬浮卡也可能同时存在。
    const popover = page.getByTestId('overview-resource-attribution')
    await expect(popover).toBeVisible()

    // ── ① 负载三档 ──
    await expect(popover.getByText('负载三档'), '① 负载三档标题').toBeVisible()
    // 三档都必须在：只显示 1m 等于没修。
    // 用 aria-label + `exact: true` 定位：
    // - 文案正则 `/5m /` 会同时命中 `15m `（子串）；
    // - `getByLabel` 默认也是**子串匹配**，`5 分钟负载` 会命中 `15 分钟负载`。
    // 两个坑都踩过，必须 exact。
    await expect(popover.getByLabel('1 分钟负载', { exact: true }), '① 1m 读数').toBeVisible()
    await expect(popover.getByLabel('5 分钟负载', { exact: true }), '① 5m 读数').toBeVisible()
    await expect(popover.getByLabel('15 分钟负载', { exact: true }), '① 15m 读数').toBeVisible()
    await page.screenshot({ path: `${SHOT_DIR}/01-load-tiers.png`, fullPage: false })

    // ── ② CPU 构成 ──
    await expect(popover.getByText('CPU 构成'), '② CPU 构成标题').toBeVisible()
    await expect(popover.getByText('用户态'), '② 用户态一行').toBeVisible()
    await expect(popover.getByText('内核态'), '② 内核态一行').toBeVisible()
    // iowait 是这套版式存在的核心理由：必须有
    await expect(popover.getByText(/iowait|IO 等待/), '② iowait 一行').toBeVisible()
    await page.screenshot({ path: `${SHOT_DIR}/02-cpu-breakdown.png`, fullPage: false })

    // ── ③ 分挂载点磁盘 ──
    await expect(popover.getByText('分挂载点磁盘'), '③ 分挂载点磁盘标题').toBeVisible()
    await expect(popover.getByText('/var', { exact: true }), '③ /var 挂载点').toBeVisible()
    await page.screenshot({ path: `${SHOT_DIR}/03-mounts.png`, fullPage: false })

    // ── ④ 整机 Top 进程 + 进程数 ──
    await expect(popover.getByText('整机 Top 进程'), '④ 整机 Top 进程标题').toBeVisible()
    // 与「Top 受管进程」必须是两个不同标题（口径不同的证据）
    await expect(popover.getByText(/Top 受管进程/), '④ 受管 Top 与整机 Top 可区分').toBeVisible()
    await expect(popover.getByText(/进程数/), '④ 进程数一行').toBeVisible()
    await page.screenshot({ path: `${SHOT_DIR}/04-host-top-processes.png`, fullPage: false })

    // 整张浮层完整版（交付主图）
    await page.screenshot({ path: `${SHOT_DIR}/00-all-four-blocks.png`, fullPage: false })
  })

  test('键盘打开和关闭 CPU 归因时，按钮状态与浮层保持同步', async ({ page }) => {
    await openOverview(page)
    const trigger = cpuAttributionTrigger(page)
    const popover = page.getByTestId('overview-resource-attribution')
    await trigger.press('Enter')
    await expect(trigger).toHaveAttribute('aria-expanded', 'true')
    await expect(popover.getByText('CPU 构成')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(trigger).toHaveAttribute('aria-expanded', 'false')
    await expect(popover).toBeHidden()
  })

  test('老 Worker 只显示受管资源，不为未上报的主机数据占位', async ({ page }) => {
    await openOverview(page)
    // 归因在首次展开时按需读取。通过页面使用的模拟路由注入旧版响应，避免与 Service Worker 争抢请求。
    const modulePath = resolve(process.cwd(), '../../packages/devmock/src/inject.ts').replaceAll('\\', '/')
    await page.evaluate(async (path) => {
      const { mockInject } = await import(path)
      mockInject('get', '/metrics/resource-attribution', {
        kind: 'status',
        status: 200,
        body: {
          sampledAt: new Date().toISOString(),
          freshness: 'fresh',
          nodes: [{ nodeId: 1, nodeUuid: 'legacy', name: '旧版节点', status: 'fresh', cpuPct: 25 }],
          topInstances: [],
          topProcesses: [],
        },
      })
    }, `/@fs/${modulePath.replace(/^\//, '')}`)
    await cpuAttributionTrigger(page).hover()
    const popover = page.getByTestId('overview-resource-attribution')
    await expect(popover.getByRole('link', { name: /旧版节点/ })).toBeVisible()
    await expect(popover.getByText('Top 受管进程', { exact: true })).toBeVisible()
    for (const title of ['负载三档', 'CPU 构成', '分挂载点磁盘', '整机 Top 进程']) {
      await expect(popover.getByText(title, { exact: true })).toHaveCount(0)
    }
    await expect(popover.getByText(/进程数/)).toHaveCount(0)
  })
})
