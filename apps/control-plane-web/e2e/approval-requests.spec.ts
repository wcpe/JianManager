import { expectFullyInViewport } from './viewport'
import { expect, test } from '@playwright/test'
import { login } from './helpers'

test('从我的令牌核对待审回执并撤回，刷新后终态不再显示撤回入口', async ({ page }) => {
  await login(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/my-tokens')
  await page.getByRole('link', { name: '我的申请' }).click()
  const row = page.getByRole('row').filter({ hasText: 'instance_stop' })
  // 表格内部横滑也会藏住回执。点击前先核对位置，避免自动滚动掩盖问题。
  await expectFullyInViewport(row.getByText(/申请已提交，操作尚未执行/))
  await expectFullyInViewport(row.getByRole('button', { name: '撤回' }))
  await row.getByRole('button', { name: 'instance_stop' }).click()
  await expect(page.getByText(/ticketId 2 · requestId apv-0002/)).toBeVisible()
  await expect(page.getByText(/approval_get/)).toContainText('approval_get({"id":2})')
  await expectFullyInViewport(page.getByText(/approval_withdraw/))
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(1)
  await row.getByRole('button', { name: '撤回' }).click()
  await page.getByRole('dialog').getByRole('button', { name: '撤回' }).click()
  await expect(page.getByText(/票据 #2 已撤回/)).toBeVisible()
  await page.getByRole('button', { name: '刷新', exact: true }).click()
  await expect(row.getByText('已撤回')).toBeVisible()
  await expect(row.getByRole('button', { name: '撤回' })).toHaveCount(0)
  await expect(row.getByRole('button', { name: '批准' })).toHaveCount(0)
})
