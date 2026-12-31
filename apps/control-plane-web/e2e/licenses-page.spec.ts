import { test, expect } from '@playwright/test'
import { login } from './helpers'

test('从设置进入关于页，查看项目协议和第三方许可清单', async ({ page }) => {
  await login(page)
  await page.goto('/settings')
  const settings = page.locator('[data-page="settings"]')
  const tab = settings.getByRole('button', { name: '关于', exact: true })
  await tab.click()
  await expect(page).toHaveURL(/\/settings\?tab=about$/)
  await expect(tab).toHaveAttribute('aria-current', 'true')
  const about = settings.locator('[data-slot="about-content"]')
  await expect(about.getByRole('button', { name: '复制面板版本' })).toBeVisible()
  await expect(about.getByRole('button', { name: '复制前端版本' })).toBeVisible()
  await about.getByText('MIT License', { exact: true }).click()
  await expect(about.getByText(/Permission is hereby granted/)).toBeVisible()
  await about.getByRole('link', { name: /第三方开源许可/ }).click()
  await expect(page).toHaveURL(/\/licenses$/)

  // 页头 + 返回按钮（带返回）
  await expect(page.getByRole('heading', { name: '开源许可' })).toBeVisible()
  // 页头右侧的「返回」（licenses.back=「返回」）。必须 exact：侧栏首页按钮的 aria-label
  // 是 nav.home=「返回平台首页」，散写 '返回' 会同时命中两者 → strict mode violation。
  await expect(page.getByRole('button', { name: '返回', exact: true })).toBeVisible()

  // 各发行来源均有代表依赖，Java 来源不得静默漏扫。
  await expect(page.getByText('react', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('mineflayer', { exact: true })).toHaveCount(0)
  await expect(page.getByText('github.com/gin-gonic/gin').first()).toBeVisible()
  await expect(page.getByText('com.github.luben:zstd-jni').first()).toBeVisible()
  await expect(page.getByText('org.ow2.asm:asm', { exact: true }).first()).toBeVisible()

  // 运行时/开发分区计数（表格标题旁计数徽标）+ 表头列
  await expect(page.getByText('运行时依赖').first()).toBeVisible()
  await expect(page.getByText('开发依赖').first()).toBeVisible()

  await page.screenshot({ path: '../.tmp/acceptancesingle-machine-licenses-list.png', fullPage: false })

  // 行内展开 → 许可证全文。react 名列渲染为外链 <a>（点击会 stopPropagation），
  // 故先由「精确文本 react 的名列外链」定位其所在行，再点该行首列（展开图标）触发行 onClick。
  const reactRow = page.getByRole('link', { name: 'react', exact: true }).first().locator('xpath=ancestor::tr[1]')
  await reactRow.locator('td').first().click()
  await expect(page.getByText(/MIT License/).first()).toBeVisible()

  // 搜索过滤（按包名收敛）
  await page.getByPlaceholder('按包名过滤…').fill('gin-gonic/gin')
  await expect(page.getByText('github.com/gin-gonic/gin').first()).toBeVisible()
  await expect(page.getByText('vitest', { exact: true })).toHaveCount(0)
  await page.screenshot({ path: '../.tmp/acceptancesingle-machine-licenses-filtered.png', fullPage: false })
  await page.getByRole('button', { name: '返回', exact: true }).click()
  await expect(about).toBeVisible()
  await expect(tab).toHaveAttribute('aria-current', 'true')
})
