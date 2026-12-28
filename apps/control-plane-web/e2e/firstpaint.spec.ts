import { test, expect, type Page } from '@playwright/test'
import { login } from './helpers'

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
const ROUTES: Route[] = [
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
  await page.goto(route.href)
  await page.locator(route.ready).waitFor({ state: 'visible', timeout: 15_000 })
  const readyMs = Math.round(performance.now() - started)
  // 在就绪之后再取明细。浏览器尚未上报的指标保留为 null，不计为零耗时。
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

test.describe('首屏性能（250ms 门限）', () => {
  test('测量关键页面首屏 p50', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    // `/` 固定为平台总览面板（AI 助手已移至独立路由 `/assistant`），
    // 本文件首页那条就绪信号 `[data-page="overview"]` 无需再做任何模式固定。
    await login(page)

    const report: Array<{ label: string; samples: Sample[]; p50: number }> = []

    for (const route of ROUTES) {
      // 预热：付掉 Vite 的模块编译成本，不计入读数。
      await measureOnce(page, route)

      const samples: Sample[] = []
      for (let i = 0; i < SAMPLES; i++) {
        samples.push(await measureOnce(page, route))
      }
      const times = samples.map((sample) => sample.readyMs).sort((a, b) => a - b)
      const p50 = times[Math.floor(times.length / 2)]
      report.push({ label: route.label, samples, p50 })
    }

    // 保留原始采样顺序和当次分项，便于与对应运行的构建产物交叉核对。
    await testInfo.attach('firstpaint.json', {
      body: JSON.stringify({ budgetMs: FIRST_PAINT_BUDGET_MS, enforce: ENFORCE, report }, null, 2),
      contentType: 'application/json',
    })
    for (const r of report) {
      console.log(`${r.label}: p50=${r.p50}ms samples=[${r.samples.map((sample) => sample.readyMs).join(', ')}]`)
    }
    const worst = report.reduce((a, b) => (a.p50 > b.p50 ? a : b))
    const verdict = worst.p50 <= FIRST_PAINT_BUDGET_MS ? '达标' : '**未达标**'
    console.log(`最差页=${worst.label} p50=${worst.p50}ms 门限=${FIRST_PAINT_BUDGET_MS}ms ⇒ ${verdict}`)

    if (!ENFORCE) {
      console.log('未设 FIRSTPAINT_ENFORCE=1 ⇒ 只记录读数，不断言门限')
      return
    }
    expect(worst.p50, `最差页「${worst.label}」的 p50 必须 ≤ ${FIRST_PAINT_BUDGET_MS}ms`).toBeLessThanOrEqual(
      FIRST_PAINT_BUDGET_MS,
    )
  })
})
