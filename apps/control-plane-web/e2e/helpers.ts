import { type Page, expect } from '@playwright/test'

// Vite 的 /@fs 后必须跟 URL 路径。Windows 盘符也要保留开头的斜线。
export function devMockModuleURL(file: 'inject.ts' | 'db/index.ts'): string {
  return '/@fs' + new URL('../../../packages/devmock/src/' + file, import.meta.url).pathname
}

/**
 * 经 mock 登录页用种子管理员（admin/admin123）登录，等待**控制台外壳**就绪。
 *
 * 【为什么不等 `[data-page="overview"]`】那是首页的**内容**节点，其渲染依赖
 * `/metrics/overview` 等一组查询；导航重构引入路由分块后首屏要多下载几个 chunk，
 * 实测从登录到内容就绪可超过 5 秒——而 Playwright 默认断言超时正是 5 秒，
 * 于是每一个调用 login() 的用例都会卡在这一行上失败（曾一次波及 39 个用例）。
 *
 * 外壳 `[data-slot="console-shell"]` 在鉴权通过后立即挂载，语义上它才是「已进入控制台」
 * 的标志；各用例真正关心的页面元素由它们自己断言，不该由公共 helper 代劳。
 *
 * 注：mock 调试面板曾钉在右下角挡住表格行按钮，现由 mount-mock-control-panel 在
 * `navigator.webdriver` 下直接不挂载（见该文件注释），这里无需再做处理。
 */
export async function login(page: Page, username = 'admin', password = 'admin123'): Promise<void> {
  await page.goto('/login')
  await waitForMockReady(page)
  const user = page.getByLabel('用户名', { exact: true })
  const pass = page.getByLabel('密码', { exact: true })
  await user.fill(username)
  await pass.fill(password)
  await expect(user).toHaveValue(username)
  await expect(pass).toHaveValue(password)
  await page.getByRole('button', { name: '登录', exact: true }).click()
  // 【为何是 45s】登录后要拉 /auth/me + 权限节点 + 首屏路由 chunk；shard 的**第一个**用例
  // 还要等 vite 依赖预构建（首例几十秒很正常）。实测 ops-console-layout / bots-load-wizard
  // 首轮卡在登录就绪、**retry 就过**（同一 runner、同一份代码）—— 是冷启动预算不够，
  // 不是功能坏，也不是断言错。45s 只影响首次等待，不影响后续用例（模块已缓存）。
  // 注意：这不是放宽断言，真实登不进去仍会失败（只是晚 15s）。
  await expect(page.locator('[data-slot="console-shell"]')).toBeVisible({ timeout: 45_000 })
}

/** 等本次页面启动的 MSW 接管请求。登录表单和后续请求共用同一个就绪信号。 */
export async function waitForMockReady(page: Page): Promise<void> {
  const result = await page.waitForFunction(() => {
    const ready = (window as Window & { __JM_MOCK_READY__?: boolean }).__JM_MOCK_READY__
    if (ready === undefined) return
    return ready ? 'ready' : 'failed'
  }, undefined, { timeout: 90_000 })
  if (await result.jsonValue() !== 'ready') {
    throw new Error('模拟服务启动失败，请检查浏览器跟踪记录中的模块加载和服务注册结果')
  }
}

/** 在服务端搜索型 Combobox 中输入并选择精确选项。 */
export async function selectComboboxOption(page: Page, triggerText: string, optionText: string): Promise<void> {
  const trigger = page.locator('[data-slot="combobox-trigger"]').filter({ hasText: triggerText }).first()
  await expect(trigger).toBeVisible()
  await trigger.click()

  const content = page.locator('[data-slot="combobox-content"]')
  await expect(content).toBeVisible()
  await content.locator('input').fill(optionText)
  const option = content.getByRole('button', { name: optionText, exact: true })
  await expect(option).toBeVisible()
  await option.click()
  // 提交后触发器显示所选项，确认选中生效且弹层已关闭。
  await expect(page.getByRole('button', { name: optionText, exact: true })).toBeVisible()
}
