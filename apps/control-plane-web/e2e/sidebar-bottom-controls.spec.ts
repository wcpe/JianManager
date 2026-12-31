import { test, expect } from '@playwright/test'
import { login } from './helpers'

test('底部只保留偏好与导航操作，版本和协议入口移入关于页', async ({ page }) => {
  await login(page)
  const aside = page.locator('aside').first()

  const footer = aside.locator('[data-slot="console-sidebar-preferences"]')
  await expect(footer.getByRole('button', { name: '切换主题' })).toBeVisible()
  await expect(footer.getByRole('button', { name: '主题色' })).toBeVisible()
  await expect(footer.getByTestId('sidebar-language')).toBeVisible()
  await expect(footer.getByText(/^v\d+\.\d+/)).toHaveCount(0)
  await expect(footer.locator('a')).toHaveCount(0)
  await expect(aside.getByRole('button', { name: '退出登录' })).toHaveCount(0)

  await page.screenshot({ path: '../.tmp/acceptancesingle-machine-bottom-controls.png', fullPage: false })

  // 主题三态直选：打开切换器 → 选「深色」→ <html> 应用 dark 类（非盲循环）
  await aside.getByRole('button', { name: '切换主题' }).click()
  await page.getByRole('menuitem', { name: '深色' }).click()
  await expect.poll(() => page.evaluate(() => document.documentElement.classList.contains('dark'))).toBe(true)
  await page.screenshot({ path: '../.tmp/acceptancesingle-machine-dark-applied.png', fullPage: false })
})
