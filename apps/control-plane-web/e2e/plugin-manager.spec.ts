import { test, expect } from '@playwright/test'
import { login } from './helpers'

/** 桌面和手机走同一组真实控件，确保分类、行操作和上传弹窗不会被容器裁掉。 */
for (const width of [1280, 375]) {
  test(`插件管理：切换目录、筛选、取消禁用与上传目标（${width}px）`, async ({ page }) => {
    await page.setViewportSize({ width, height: 820 })
    await login(page)
    await page.goto('/instances/1?tab=plugins')
    const panel = page.getByRole('region', { name: '插件管理' })
    await expect(panel.getByRole('tab', { name: /插件\s*2/, selected: true })).toBeVisible()
    await expect(panel.getByText('2.21.0', { exact: true }).filter({ visible: true })).toBeVisible()
    await expect(panel.getByText('EssentialsX.jar', { exact: true })).toBeVisible()
    await expect(panel.getByText('HighResPack.zip')).toHaveCount(0)
    await expect(panel.getByText('启禁、删除和覆盖类变更通常需要重启实例后生效。')).toBeVisible()
    await expect(panel.getByRole('button', { name: '批量部署' })).toBeVisible()
    await expect(panel.getByText('插件市场')).toHaveCount(0)
    await expect(panel.getByRole('button', { name: '配置 WorldEdit.jar' })).toBeVisible()
    await expect(panel.getByRole('button', { name: '配置 EssentialsX.jar' })).toHaveCount(0)
    expect(await panel.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
    const table = panel.getByRole('table')
    expect(await table.evaluate((element) => element.scrollWidth - element.parentElement!.clientWidth)).toBeLessThanOrEqual(1)
    // 只有第二行有配置入口，状态和大小仍应处在同一列。
    for (const index of [2, 3]) {
      const positions = await table.locator('tbody tr').evaluateAll((rows, column) =>
        rows.map((row) => row.children[column]!.getBoundingClientRect().x), index)
      expect(positions).toHaveLength(2)
      expect(positions[0]).toBe(positions[1])
    }
    await page.screenshot({ path: `../../.tmp/acceptance/plugin-manager-${width}.png`, fullPage: true })

    await panel.getByRole('button', { name: 'EssentialsX.jar 更多操作' }).click()
    await page.getByRole('menuitem', { name: '禁用' }).click()
    await page.getByRole('dialog', { name: '确认禁用文件？' }).getByRole('button', { name: '取消' }).click()
    await expect(panel.getByText('启用 2 · 禁用 0')).toBeVisible()
    await panel.getByRole('searchbox').fill('enginehub')
    await expect(panel.getByText('1 个文件 · 2.0 MB')).toBeVisible()
    await panel.getByRole('tab', { name: /模组\s*1/ }).click()
    await expect(panel.getByRole('searchbox')).toHaveValue('')
    await expect(panel.getByText('fabric-api')).toBeVisible()
    await panel.getByRole('tab', { name: /资源包\s*1/ }).click()
    await expect(panel.getByText('HighResPack.zip')).toBeVisible()
    await panel.getByRole('tab', { name: /数据包\s*1/ }).click()
    await expect(panel.getByText('SpawnTweaks.zip')).toBeVisible()
    await panel.getByRole('button', { name: '上传数据包' }).click()
    const upload = page.getByRole('dialog', { name: '上传文件' })
    await expect(upload.getByTestId('plugin-dropzone')).toContainText('拖入文件上传到数据包（允许 .zip）')
    await expect(upload.getByRole('button', { name: '选择文件' })).toBeInViewport()
    if (width === 375) {
      // 模拟服务会拒绝文件名中的连续点；同一弹层重试成功后应跳到目标目录。
      await upload.getByRole('combobox').click()
      await page.getByRole('option', { name: /资源包/ }).click()
      const put = (name: string) => upload.locator('input[type=file]').setInputFiles({
        name, mimeType: 'application/zip', buffer: Buffer.from('mock'),
      })
      await put('Test..Pack.zip')
      await expect(page.getByText(/非法的插件文件名/).first()).toBeVisible()
      await expect(upload).toBeVisible()
      await expect(upload.getByRole('button', { name: '选择文件' })).toBeEnabled()
      await put('TestPack.zip')
      await expect(upload).toHaveCount(0)
      await expect(panel.getByRole('tab', { selected: true, name: /资源包\s*2/ })).toBeVisible()
      await expect(panel.getByText('TestPack.zip', { exact: true })).toBeVisible()
    }
  })
}
