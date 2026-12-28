import { test, expect } from '@playwright/test'
import { login } from './helpers'

/** 在线玩家批量操作入口与实时事件订阅。 */

test('在线玩家批量踢封+子服筛选 与 实时事件暂停/过滤/清空', async ({ page }) => {
  await login(page)
  await page.goto('/players')

  await expect(page.getByRole('heading', { name: '玩家管理' })).toBeVisible()
  // 在线玩家：子服筛选 + 批量踢/封（默认禁用）+ 行勾选
  await expect(page.getByText('按子服筛选')).toBeVisible()
  await expect(page.getByRole('button', { name: '批量踢出' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '批量封禁' })).toBeDisabled()
  await expect(page.getByRole('checkbox', { name: /选择玩家 Alice/ })).toBeVisible()
  // 勾选一行 → 批量按钮启用
  await page.getByRole('checkbox', { name: /选择玩家 Alice/ }).check()
  await expect(page.getByRole('button', { name: '批量踢出' })).toBeEnabled()
  if (process.env.PW_EVIDENCE) await page.screenshot({ path: '../.tmp/acceptancesingle-machine-players-online.png', fullPage: true })

  // 实时事件：暂停 + 类型过滤 + 清空
  // 页内 Tab 已补 tab 语义（role=tab）并入 URL，故按 tab 角色定位。
  await page.getByRole('tab', { name: '实时事件' }).click()
  await expect(page).toHaveURL(/\?tab=live$/)
  const event = page.getByRole('listitem').filter({ has: page.getByText('Bob', { exact: true }) })
  await expect(event).toBeVisible()
  await expect(page.getByRole('row', { name: 'Alice lobby' })).toBeVisible()
  await expect(page.getByRole('row', { name: 'Bob survival' })).toBeVisible()
  await page.getByRole('button', { name: '暂停' }).click()
  await expect(page.getByRole('button', { name: '继续' })).toBeVisible()
  const filter = page.getByRole('combobox', { name: '事件类型' })
  await filter.click()
  await page.getByRole('option', { name: '离开', exact: true }).click()
  await expect(page.getByText('暂无事件')).toBeVisible()
  await filter.click()
  await page.getByRole('option', { name: '进入', exact: true }).click()
  await expect(event).toBeVisible()
  await page.getByRole('button', { name: '继续' }).click()
  await page.getByRole('button', { name: '清空' }).click()
  await expect(page.getByText('暂无事件')).toBeVisible()
  await expect(page.getByRole('row', { name: 'Bob survival' })).toBeVisible()
})
