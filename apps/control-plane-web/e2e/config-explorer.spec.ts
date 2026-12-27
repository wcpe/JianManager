import { test, expect, type Page } from '@playwright/test'
import { login } from './helpers'

async function expectInputValue(page: Page, value: string): Promise<void> {
  await expect
    .poll(async () => page.locator('input').evaluateAll((inputs, expected) => inputs.some((input) => (input as HTMLInputElement).value === expected), value))
    .toBe(true)
}

/** 配置文件管理引擎在真实浏览器 + MSW mock 模式下的关键链路。 */
test.describe('配置文件管理引擎（mock 模式）', () => {
  test.beforeEach(async ({ page }) => {
    await login(page)
  })

  test('插件直达已发现的配置，手机选文件后编辑草稿，取消切换可继续编辑', async ({ page }) => {
    await page.goto('/instances/1?tab=plugins')
    await expect(page.getByText('EssentialsX.jar', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: '配置 EssentialsX.jar' })).toHaveCount(0)
    await page.getByRole('button', { name: '配置 WorldEdit.jar' }).click()
    await expect(page).toHaveURL(/tab=config/)
    const segment = page.getByTestId('config-segment')
    await expect(segment.locator('.cm-content')).toContainText('max-blocks-changed')
    await expect(segment.getByRole('button', { name: 'plugins/WorldEdit/config.yml' })).toBeVisible()

    await page.setViewportSize({ width: 390, height: 844 })
    const pick = async (file: string) => {
      await segment.getByRole('button', { name: '切换配置文件' }).click()
      const picker = page.getByRole('dialog', { name: '选择配置文件' })
      await picker.getByRole('searchbox').fill(file)
      await picker.getByRole('button', { name: file, exact: true }).click()
    }
    await pick('server.properties')
    const motd = segment.getByTestId('config-field-row-motd').locator('input')
    await expect(motd).toHaveValue('A Mock Minecraft Server')
    await motd.fill('Draft message')
    await pick('plugins/WorldEdit/config.yml')
    await page.getByRole('dialog').getByRole('button', { name: '取消' }).click()
    await expect(motd).toHaveValue('Draft message')
    await segment.getByRole('button', { name: '历史版本' }).click()
    const history = page.getByRole('dialog', { name: '历史版本' })
    await expect(history.getByText('初始化配置')).toBeVisible()
    await expect(history.getByText('请先保存或撤销当前修改，再回滚版本。')).toBeVisible()
    await expect(history.getByRole('button', { name: '回滚', exact: true }).first()).toBeDisabled()
    await history.locator('li').filter({ hasText: '#1' }).getByRole('button', { name: '从', exact: true }).click()
    await history.locator('li').filter({ hasText: '#2' }).getByRole('button', { name: '到', exact: true }).click()
    await expect(history.getByText('差异 #1 → #2')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(motd).toHaveValue('Draft message')
    await segment.getByRole('button', { name: '撤销', exact: true }).click()
    await page.getByRole('dialog').getByRole('button', { name: '放弃修改', exact: true }).click()
    await expect(motd).toHaveValue('A Mock Minecraft Server')
    await motd.fill('Saved message')
    await segment.getByRole('textbox', { name: '版本说明（选填）' }).fill('更新欢迎语')
    await segment.getByRole('button', { name: '保存配置' }).click()
    await expect(segment.getByRole('button', { name: '保存配置' })).toBeDisabled()
    await segment.getByRole('button', { name: '历史版本' }).click()
    await expect(history.getByText('更新欢迎语')).toBeVisible()
    await expect(history.getByRole('button', { name: '回滚', exact: true }).first()).toBeEnabled()
    await page.keyboard.press('Escape')
    await segment.getByRole('button', { name: '原文', exact: true }).click()
    await expect(segment.locator('.cm-content')).toContainText('motd=Saved message')
  })

  test('文件配置页可打开 schema 文件、切表单、校验并查看版本 diff/回滚入口', async ({ page }) => {
    await page.goto('/instances/1')
    // 标题为实例名，无「服务器控制台 /」前缀
    await expect(page.getByRole('heading', { name: 'survival-1', exact: true })).toBeVisible()
    await expect(page.locator('[data-page="instance-console"]')).toBeVisible()

    // 实例分区为 role=tab（tablist「实例页签」）
    await page.getByRole('tab', { name: '文件配置', exact: true }).click()
    await expect(page.getByRole('button', { name: /已发现配置/ })).toBeVisible()
    await expect(page.getByText('server.properties').first()).toBeVisible()

    const serverPropertiesRow = page.locator('[title="server.properties"]').filter({ hasText: 'server.properties' }).first()
    await serverPropertiesRow.getByRole('button').first().click()

    await expect(page.getByRole('button', { name: '表单', exact: true })).toBeEnabled()
    await page.getByRole('button', { name: '表单', exact: true }).click()
    await expectInputValue(page, 'A Mock Minecraft Server')
    await expectInputValue(page, '20')
    // 用 testid 定位编辑器自己的校验徽标。
    //
    // 不能写成 getByText('valid')：页面上资源列表等处也有相同文案，实测会命中 5 个
    // 元素 ⇒ Playwright 严格模式报错。这不是超时问题，仅增 timeout 也治不好；
    // 原写法能过是运气（列表恰好未渲染出那些单元格）。
    await expect(page.getByTestId('config-validation-badge')).toHaveText('valid')

    await page.getByRole('button', { name: '校验', exact: true }).click()
    await expect(page.getByText('跨实例一致性校验通过')).toBeVisible()

    await page.getByRole('button', { name: '历史版本', exact: true }).click()
    await expect(page.getByText('改 motd 与玩家上限')).toBeVisible()
    await expect(page.getByText('初始化配置')).toBeVisible()

    const version1 = page.locator('li').filter({ hasText: '#1' })
    const version2 = page.locator('li').filter({ hasText: '#2' })
    await version1.getByRole('button', { name: '从', exact: true }).click()
    await version2.getByRole('button', { name: '到', exact: true }).click()
    await expect(page.getByText('差异 #1 → #2')).toBeVisible()
    await expect(page.getByText(/A Mock Minecraft Server/)).toBeVisible()

    await version1.getByRole('button', { name: '回滚', exact: true }).click()
    await expect(page.getByText('回滚配置版本')).toBeVisible()
    await expect(page.getByText(/确定将 server\.properties 回滚到版本 #1/)).toBeVisible()
  })
})
