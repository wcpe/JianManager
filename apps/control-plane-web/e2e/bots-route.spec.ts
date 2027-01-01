import { expect, test } from '@playwright/test'
import { devMockModuleURL, login } from './helpers'

for (const width of [1440, 390]) {
  test.describe('代理入口 ' + width, () => {
    test.use({ viewport: { width, height: width > 640 ? 900 : 844 }, hasTouch: width < 640 })
    test('从目标子服核对 BC 转发、选择转服并观察实际落点', async ({ page }) => {
      test.setTimeout(120_000)
      await login(page)
      await page.goto('/instances/1?tab=' + (width > 640 ? 'terminal&side=bot' : 'bot'))
      const command = page.getByTestId('console-command-input')
      if (width > 640) await command.fill('list')
      await page.getByTestId('active-runs').waitFor()
      await page.evaluate(async ({ path, client }) => {
        const { db } = await import(path)
        const instances = db('instances')
        instances.insert({ ...instances.get(1), id: 9001, name: 'demo-gateway', role: 'proxy', serverPort: 25577, status: 'RUNNING' })
        db('registrations').insert({ id: 901, proxyId: 9001, backendId: 1, alias: 'zone', enabled: true,
          priority: 1, restricted: false, forcedHost: '', backend: instances.get(1) })
        const { queryClient } = await import(client)
        await queryClient.invalidateQueries({ queryKey: ['topology'] })
      }, { path: devMockModuleURL('db/index.ts'), client: '/src/lib/shared/query-client.ts' })
      await page.getByRole('button', { name: '快速压测' }).click()
      const dialog = page.getByTestId('quick-load')
      await expect(dialog).toContainText('子服已注册代理')
      await dialog.getByTestId('bot-entry').click()
      await page.getByRole('option', { name: /demo-gateway:25577/ }).click()
      await expect(dialog.getByTestId('route-result')).toContainText('首选落点为 lobby')
      await expect(dialog.getByLabel('端口')).toHaveValue('25577')
      await expect(dialog.getByLabel('服务器地址')).toHaveValue('mc.example.com')
      const transfer = dialog.getByRole('checkbox', { name: /server zone/ })
      await expect(transfer).not.toBeChecked()
      await transfer.check()
      await dialog.getByRole('button', { name: '保存并预检' }).click()
      await expect(dialog).toContainText('/server zone')
      await dialog.getByRole('button', { name: '确认启动' }).click()
      const active = page.getByTestId('active-runs')
      await expect(active).toContainText('等待中')
      await page.evaluate(async path => {
        const { db } = await import(path)
        const session = db('botStressSessions').list().at(-1)
        if (session.instanceId !== 1 || session.config.proxyId !== 9001 || session.config.port !== 25577 ||
          session.commandSchedule.commands[0].command !== '/server zone') throw Error('代理请求与确认内容不符')
        const bots = db('bots')
        const bot = bots.find((b: { stressSessionId: number }) => b.stressSessionId === session.id)
        bots.update(bot.id, { name: 'Bob', status: 'connected' })
      }, devMockModuleURL('db/index.ts'))
      await expect(active).toContainText('当前在 survival，未到目标服')
      await page.evaluate(async path => {
        const { db } = await import(path)
        const bots = db('bots')
        bots.update(bots.find((b: { name: string }) => b.name === 'Bob').id, { name: 'Alice' })
      }, devMockModuleURL('db/index.ts'))
      await expect(active).toContainText('目标服名册已见 · lobby')
      if (width > 640) await expect(command).toHaveValue('list')
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    })
  })
}
