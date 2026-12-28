import { test, expect, type Page, type TestInfo } from '@playwright/test'
import { realCPAccount, isRealCPRequired } from './real-cp'
import { ensureDecisionData } from './approval-acceptance'

/** 
 *平台审批中心 · 三档视口验收。
 *
 * 为什么要有这条 e2e：审批台是表格页，列多（操作/目标/申请人/理由/状态/时间/决策按钮）。
 * 窄屏下若只是「DOM 里还在、实际被裁掉」，`toBeVisible` 仍会通过 —— 那验不到真问题。
 * 宽表可以在自己的容器内滚动。页面不得横向溢出，滚到决策栏后按钮要能实际接收点击。
 *
 * 登录：经真实 `POST /auth/login` 拿 token 写进 localStorage（应用就是把 token 存在那里，
 * 见 stores/auth.ts），而不是走登录页 UI —— 本用例关心的是表格布局，不是登录表单。
 * 真实后端配置与助手共用 REAL_CP_*。默认套件沿用 E2E_*，避免把真实凭据发到 mock 站点。
 */

const USERNAME = process.env.E2E_USERNAME ?? 'admin'
const PASSWORD = process.env.E2E_PASSWORD ?? 'admin123'

async function signIn(page: Page, testInfo: TestInfo) {
  const required = isRealCPRequired(testInfo)
  const resp = await page.request.post('/api/v1/auth/login', {
    data: testInfo.project.metadata.realCP === true ? realCPAccount() : { username: USERNAME, password: PASSWORD },
  })
  test.skip(!required && !resp.ok(), '审批中心需要真实后端和已初始化的管理员')
  expect(resp.ok(), `审批中心登录失败，HTTP ${resp.status()}`).toBe(true)
  const body = (await resp.json()) as { accessToken?: string; refreshToken?: string }
  test.skip(!required && !body.accessToken, '审批中心需要真实后端的登录凭据')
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
    // mock 套件仍单独覆盖空态，真实验收的前置数据缺失应明确失败。
    if (!ensureDecisionData(items, required)) return

    // 宽表允许在表格容器内横向滚动，滚动后决策按钮必须完整可见。
    const row = page.locator('table tbody tr').first()
    for (const name of ['批准', '驳回']) {
      const button = row.getByRole('button', { name, exact: true })
      await button.scrollIntoViewIfNeeded()
      await expect(button).toBeInViewport({ ratio: 1 })
      // 让浏览器检查遮挡、禁用和点击命中，不触发真实决策。
      await button.click({ trial: true })
    }
  })
}
