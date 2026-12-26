import { expect, test } from '@playwright/test'
import { login } from './helpers'

test('节点诊断同时显示在线心跳与单元失败，并指向本节点的实例排查', async ({ page }) => {
  await login(page)
  await page.goto('/nodes?node=1&tab=overview')
  await page.getByRole('button', { name: '操作', exact: true }).click()
  await page.getByRole('menuitem', { name: '查看诊断日志' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('button', { name: '检查 Worker 托管' }).click()
  await expect(dialog.getByText('Worker 在线')).toBeVisible()
  await expect(dialog.getByText(/上次心跳/)).toBeVisible()
  await expect(dialog.getByText('failed', { exact: true })).toBeVisible()
  await expect(dialog.getByText(/维护窗口/)).toBeVisible()
  const instances = dialog.getByRole('link', { name: '查看本节点实例' })
  await expect(instances).toHaveAttribute('href', '/instances?nodeId=1')
  await instances.click()
  await expect(page).toHaveURL(/\/instances\?.*nodeId=1/)
})
