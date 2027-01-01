import { mkdirSync } from 'node:fs'
import path from 'node:path'
import { test, expect, type Locator, type Page } from '@playwright/test'
import { login } from './helpers'

const artifactsDir = process.cwd().endsWith(`${path.sep}web`)
  ? path.resolve(process.cwd(), '..', '.tmp')
  : path.resolve(process.cwd(), '.tmp')

/**
 * 分组卡：`BotWorktableCard` 渲染为 ui 包的 `Card`（`data-slot="card"`）。
 * 不再按 `div.bg-card` 定位——卡片底色已收敛到 `cardSurface` 常量（`bg-card/95`），
 * `bg-card` 这个裸类名已从工作台卡上消失。
 */
function botGroupCard(page: Page, name: string): Locator {
  return page.locator('[data-slot="card"]').filter({ has: page.getByRole('button', { name, exact: true }) }).first()
}

/** 真浏览器纵切：Bot 聚合摘要、分页窥视与批量 API。 */
test.describe('Bot 规模化后端 API（mock 模式真浏览器）', () => {
  test.beforeEach(async ({ page }) => {
    mkdirSync(artifactsDir, { recursive: true })
    await login(page)
  })

  test('Bot 规模化 API：摘要聚合 → 分页窥视 → 批量设行为', async ({ page }) => {
    await page.goto('/bots')
    await expect(page.getByRole('heading', { name: 'Bot 管理' })).toBeVisible()
    await expect(page.getByText('2 实例 · 2 节点')).toBeVisible()
    await expect(page.getByText('舰队健康')).toBeVisible()
    await expect(page.getByRole('button', { name: '生存服', exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: '空岛服', exact: true })).toBeVisible()
    await page.screenshot({ path: path.join(artifactsDir, 'fleet-scale-overview.png'), fullPage: true })

    const survival = botGroupCard(page, '生存服')
    await survival.getByRole('button', { name: '生存服', exact: true }).click()
    await expect(survival.getByText('GuardBot')).toBeVisible()
    await expect(survival.getByText('FollowBot')).toBeVisible()
    await expect(survival.getByText('共 2 个 Bot')).toBeVisible()
    await page.screenshot({ path: path.join(artifactsDir, 'fleet-scale-group-peek.png'), fullPage: true })

    await survival.getByRole('combobox').click()
    await page.getByText('设为跟随', { exact: true }).click()
    const target = page.getByRole('dialog')
    await expect(target.getByRole('button', { name: '保存' })).toBeDisabled()
    await target.getByLabel('跟随目标').fill('Steve')
    await target.getByRole('button', { name: '保存' }).click()
    await expect(page.getByText('成功 2 · 失败 0')).toBeVisible()
    await expect(survival.getByText('GuardBot')).toBeVisible()
    await page.screenshot({ path: path.join(artifactsDir, 'fleet-scale-batch-result.png'), fullPage: true })
  })
})
