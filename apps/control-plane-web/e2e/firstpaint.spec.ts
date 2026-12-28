import { test, expect, type Page } from '@playwright/test'
import { setTimeout as pace } from 'node:timers/promises'
import { login } from './helpers'
import { isRealCPRequired, realCPAccount } from './real-cp'

/**
 * 预热一次后逐页重载文档，测到页面就绪标记可见的墙钟时间。登录和夹具准备不计时。
 * 与导航功能测试分开。默认记录实测值，FIRSTPAINT_ENFORCE=1 时执行 250ms 门限。
 */

interface Route {
  label: string
  href: string
  ready: string
}

// 日志页依赖真实联邦查询，单独联调。
const ROUTES: [Route, Route, ...Route[]] = [
  { label: '平台首页', href: '/', ready: '[data-page="overview"]' },
  { label: '全部服务器', href: '/instances', ready: '[data-page="instances"]' },
  { label: '网络拓扑', href: '/networks/topology', ready: '[data-page="networks"]' },
]

/** 门限：250ms 端到端首屏。 */
const FIRST_PAINT_BUDGET_MS = 250
/** 单页采样次数（取 p50）。 */
const SAMPLES = 5

const ENFORCE = process.env.FIRSTPAINT_ENFORCE === '1'

async function measureOnce(page: Page, route: Route) {
  const started = performance.now()
  const response = await page.goto(route.href)
  await page.locator(route.ready).waitFor({ state: 'visible', timeout: 15_000 })
  const readyMs = Math.round(performance.now() - started)
  expect(response?.status()).toBe(200)
  // 计时截止点保持不变。单独等待浏览器的绘制记录，避免把尚未上报的 FCP 当作零耗时。
  await page.waitForFunction(() => performance.getEntriesByName('first-contentful-paint', 'paint').length > 0)
  const timing = await page.evaluate(() => {
    const paint = performance.getEntriesByName('first-contentful-paint', 'paint')[0]
    const apis = performance.getEntriesByType('resource')
      .filter((entry) => new URL(entry.name, location.href).pathname.startsWith('/api/'))
    return {
      fcpMs: paint ? Math.round(paint.startTime) : null,
      completedRequests: apis.length,
      slowestApiMs: apis.length ? Math.round(Math.max(...apis.map((entry) => entry.duration))) : null,
    }
  })
  return { readyMs, ...timing }
}

type Sample = Awaited<ReturnType<typeof measureOnce>>
interface NavigationReport {
  label: string
  firstMs: number
  samples: number[]
  p50: number
}

/** 采样缺失时明确失败，避免把缺失读数写入报告。 */
function sampleMedian(samples: readonly number[]): number {
  const median = [...samples].sort((a, b) => a - b)[Math.floor(SAMPLES / 2)]
  if (samples.length !== SAMPLES || median === undefined || !Number.isFinite(median)) {
    throw new Error('页面计时样本缺失或无效')
  }
  return median
}

/** 从用户点击到新页面标记可见，分别保留首次点击和预热后样本。 */
async function measureNavigation(page: Page, beforeSample: () => Promise<void>): Promise<NavigationReport[]> {
  const measured = [ROUTES[1], ROUTES[0]].map((route) => ({ route, firstMs: 0, samples: [] as number[] }))
  const origin = await page.evaluate(() => performance.timeOrigin)
  await expect(page.locator(ROUTES[0].ready)).toBeVisible()
  for (let i = 0; i <= SAMPLES; i++) {
    for (const entry of measured) {
      const { route } = entry
      await beforeSample()
      const link = page.locator('a[href="' + route.href + '"]:visible').first()
      await expect(link).toBeVisible()
      const start = performance.now()
      await link.click()
      await page.locator(route.ready).waitFor({ state: 'visible', timeout: 15_000 })
      const elapsed = Math.round(performance.now() - start)
      expect(await page.evaluate(() => performance.timeOrigin)).toBe(origin)
      if (i === 0) entry.firstMs = elapsed
      else entry.samples.push(elapsed)
    }
  }
  return measured.map(({ route, firstMs, samples }) => ({
    label: route.label, firstMs, samples, p50: sampleMedian(samples),
  }))
}

test.describe('首屏性能（250ms 门限）', () => {
  test('测量关键页面首屏 p50', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    // `/` 固定为平台总览面板（AI 助手已移至独立路由 `/assistant`），
    // 本文件首页那条就绪信号 `[data-page="overview"]` 无需再做任何模式固定。
    const real = isRealCPRequired(testInfo)
    const failed: number[] = []
    if (real) {
      const account = realCPAccount()
      page.on('response', (res) => {
        if (res.status() >= 400 && new URL(res.url()).pathname.startsWith('/api/')) failed.push(res.status())
      })
      await page.goto('/login')
      await page.getByLabel('用户名', { exact: true }).fill(account.username)
      await page.getByLabel('密码', { exact: true }).fill(account.password)
      await page.getByRole('button', { name: '登录', exact: true }).click()
      await expect(page.locator('[data-slot="console-shell"]')).toBeVisible()
    } else {
      await login(page)
    }

    // 真实控制面按来源限流，每次刷新会发出一组读取请求。仅限制样本发起速率，不参与计时或就绪判定。
    let nextStart = 0
    async function beforeSample() {
      if (real) {
        const remaining = nextStart - performance.now()
        if (remaining > 0) await pace(remaining)
        nextStart = performance.now() + 1000
      }
    }

    const navigation = real ? await measureNavigation(page, beforeSample) : []
    async function sample(route: Route) {
      await beforeSample()
      return measureOnce(page, route)
    }

    const report: Array<{ label: string; samples: Sample[]; p50: number }> = []

    for (const route of ROUTES) {
      // 预热：付掉 Vite 的模块编译成本，不计入读数。
      await sample(route)

      const samples: Sample[] = []
      for (let i = 0; i < SAMPLES; i++) {
        samples.push(await sample(route))
      }
      const p50 = sampleMedian(samples.map((sample) => sample.readyMs))
      report.push({ label: route.label, samples, p50 })
    }

    // 保留原始采样顺序和当次分项，便于与对应运行的构建产物交叉核对。
    await testInfo.attach('firstpaint.json', {
      body: JSON.stringify({ budgetMs: FIRST_PAINT_BUDGET_MS, enforce: ENFORCE, report, navigation }, null, 2),
      contentType: 'application/json',
    })
    for (const r of report) {
      console.log(`${r.label}: p50=${r.p50}ms samples=[${r.samples.map((sample) => sample.readyMs).join(', ')}]`)
    }
    for (const r of navigation) {
      console.log('站内导航 ' + r.label + ' first=' + r.firstMs + 'ms p50=' + r.p50 + 'ms samples=[' + r.samples.join(', ') + ']')
    }
    const worst = [...report, ...navigation].reduce((a, b) => (a.p50 > b.p50 ? a : b))
    const verdict = worst.p50 <= FIRST_PAINT_BUDGET_MS ? '达标' : '**未达标**'
    console.log(`最差页=${worst.label} p50=${worst.p50}ms 门限=${FIRST_PAINT_BUDGET_MS}ms ⇒ ${verdict}`)

    expect(failed, '真实控制面的接口应正常响应').toEqual([])
    if (!ENFORCE) {
      console.log('未设 FIRSTPAINT_ENFORCE=1 ⇒ 只记录读数，不断言门限')
      return
    }
    expect(worst.p50, `最差页「${worst.label}」的 p50 必须 ≤ ${FIRST_PAINT_BUDGET_MS}ms`).toBeLessThanOrEqual(
      FIRST_PAINT_BUDGET_MS,
    )
  })
})
