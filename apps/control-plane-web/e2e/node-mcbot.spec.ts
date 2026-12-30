import { test, expect } from '@playwright/test'
import { login } from './helpers'

test('节点 mcbot 检查、取消、确认与重新检查', async ({ page }) => {
  test.setTimeout(150_000)
  await login(page)
  await page.goto('/nodes?node=1&tab=runtime&sub=mcbot')
  await expect(page.getByTestId('runtime-sub-mcbot')).toHaveText('mcbot 机器人引擎')
  const check = page.getByRole('button', { name: '检查更新', exact: true })
  const update = page.getByRole('button', { name: '更新 mcbot', exact: true })
  await check.click()
  await expect(page.getByText('v1.0.0', { exact: true })).toBeVisible()
  await update.click()
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await expect(page.getByText('v1.0.0', { exact: true })).toBeVisible()
  await update.click()
  await page.getByRole('button', { name: '确认更新', exact: true }).click()
  await expect(page.getByText(/所有 Bot 分片均已就绪/)).toBeVisible()
  await check.click()
  await expect(page.getByText(/没有可用的新版本/)).toBeVisible()
  await expect(update).toHaveCount(0)
})
