import { test, expect } from '@playwright/test'
import { login, waitForMockReady } from './helpers'

test.describe('登录（mock 模式）', () => {
  test('正确凭据 → 进入控制台总览', async ({ page }) => {
    await login(page)
    expect(new URL(page.url()).pathname).toBe('/')
    // 首页 `/` 固定为平台总览面板（`data-page="overview"`，页头标题「首页」）。
    // 旧约定「登录落 AI 首页」随 `?home=` 模式机制一起退役：AI 助手已移至独立路由 `/assistant`。
    await expect(page.locator('[data-page="overview"]')).toBeVisible()
    await expect(page.getByRole('heading', { name: '首页', exact: true })).toBeVisible()
  })

  test('侧栏入口可达 /assistant，助手页可返回总览', async ({ page }) => {
    await login(page)
    // 侧栏「服务器运维」快捷区（workspace-navigation 的 opsResources 组）里的入口直达 AI 助手页。
    const sidebarLink = page.locator('[data-slot="console-sidebar"]').getByRole('link', { name: 'AI 助手' })
    await expect(sidebarLink, '侧栏应有 AI 助手入口').toBeVisible()
    await sidebarLink.click()
    await expect(page).toHaveURL(/\/assistant$/)
    // 页面 DOM 契约未变：AI 助手页仍是 `data-page="assistant-home"`，页头标题「AI 助手」。
    await expect(page.locator('[data-page="assistant-home"]')).toBeVisible()
    await expect(page.getByRole('heading', { name: 'AI 助手', exact: true })).toBeVisible()

    // 页头「返回首页」是普通导航链接（不再写首页模式记忆）→ 回到 `/` 并重新渲染总览。
    await page.locator('[data-page="assistant-home"] a[href="/"]').first().click()
    expect(new URL(page.url()).pathname).toBe('/')
    await expect(page.locator('[data-page="overview"]')).toBeVisible()
  })

  test('错误凭据 → 显示错误提示且停留登录页（不整页刷新）', async ({ page }) => {
    await page.goto('/login')
    // 先等 MSW 接管：否则点「登录」的 POST 可能落在接管前（502），断言到的不是凭据错误。
    await waitForMockReady(page)
    await page.getByLabel('用户名', { exact: true }).fill('admin')
    await page.getByLabel('密码', { exact: true }).fill('wrong-password')
    await page.getByRole('button', { name: '登录', exact: true }).click()
    // 登录刷页 bug 的真浏览器回归：修复前 401 触发整页跳转 /login 把错误提示冲掉；修复后提示持久可见
    await expect(page.getByText('用户名或密码错误')).toBeVisible()
    await expect(page).toHaveURL(/\/login$/)
  })
})
