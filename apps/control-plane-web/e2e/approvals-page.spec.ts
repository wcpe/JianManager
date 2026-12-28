import { expectFullyInViewport } from './viewport'
import { test, expect, type Page, type TestInfo } from '@playwright/test'
import { realCPAccount, isRealCPRequired } from './real-cp'
import { ensureDecisionData } from './approval-contract'
import { login } from './helpers'

/**
 * 在三档视口验证宽表布局和两个决策按钮。
 * 模拟站点由浏览器的 Service Worker 应答，page.request 仅用于专用真实后端。
 */
async function signIn(page: Page, testInfo: TestInfo) {
  const required = isRealCPRequired(testInfo)
  if (!required) {
    await login(page, process.env.E2E_USERNAME, process.env.E2E_PASSWORD)
    return false
  }
  const resp = await page.request.post('/api/v1/auth/login', { data: realCPAccount() })
  expect(resp.ok(), `审批中心登录失败，HTTP ${resp.status()}`).toBe(true)
  const body = (await resp.json()) as { accessToken?: string; refreshToken?: string }
  expect(body.accessToken, '审批中心登录未返回访问令牌').toBeTruthy()
  await page.addInitScript(
    ([access, refresh]) => {
      localStorage.setItem('accessToken', access as string)
      localStorage.setItem('refreshToken', refresh as string)
    },
    [body.accessToken, body.refreshToken ?? ''],
  )
  return required
}

const VIEWPORTS = [
  { name: 'desktop', width: 1440, height: 900 },
  { name: 'tablet', width: 834, height: 900 },
  { name: 'phone', width: 390, height: 844 },
] as const

for (const vp of VIEWPORTS) {
  test(`审批中心在 ${vp.name} 视口（${vp.width}px）下不横向溢出且决策可点`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: vp.width, height: vp.height })
    const required = await signIn(page, testInfo)
    // 页头先于异步列表出现。以真实响应区分空态和待审数据，渲染就绪后再测量布局。
    const [list] = await Promise.all([
      page.waitForResponse((res) => res.request().method() === 'GET' && new URL(res.url()).pathname === '/api/v1/approvals'),
      page.goto('/approvals'),
    ])
    expect(list.ok()).toBe(true)
    const { items } = (await list.json()) as { items: unknown[] }
    if (!required) expect(items.length, '模拟数据应有待审记录').toBeGreaterThan(0)
    const empty = items.length === 0
    await expect(page.getByRole('heading', { name: '审批中心' })).toBeVisible()
    await expect(empty ? page.getByText('暂无审批申请') : page.locator('table tbody tr').first()).toBeVisible()

    // 无横向溢出：文档宽度不得超过视口宽度（允许 1px 亚像素误差）
    const overflow = await page.evaluate(() => ({
      scrollWidth: document.documentElement.scrollWidth,
      clientWidth: document.documentElement.clientWidth,
    }))
    expect(
      overflow.scrollWidth,
      `视口 ${vp.width}px 下出现横向溢出：scrollWidth=${overflow.scrollWidth} > clientWidth=${overflow.clientWidth}`,
    ).toBeLessThanOrEqual(overflow.clientWidth + 1)

    // 专用真实配置必须有一条待审记录，否则“决策可点”会因空列表直接早退而假绿。
    // 真实验收的前置数据缺失应明确失败。
    if (!ensureDecisionData(items, required)) return

    // 宽表允许在表格容器内横向滚动，滚动后决策按钮必须完整可见。
    const row = page.locator('table tbody tr').first()
    for (const name of ['批准', '驳回']) {
      const button = row.getByRole('button', { name, exact: true })
      await button.scrollIntoViewIfNeeded()
      await expectFullyInViewport(button)
      // 让浏览器检查遮挡、禁用和点击命中，不触发真实决策。
      await button.click({ trial: true })
    }
  })
}
