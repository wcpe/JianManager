import { expect, test } from '@playwright/test'
import { devMockModuleURL, login } from './helpers'

for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }, { width: 320, height: 568 }]) {
  test.describe(`实例表格 ${viewport.width}px`, () => {
    test.use({ viewport, hasTouch: viewport.width < 600 })

    test('长 PID、端口和资源读数完整可见，行操作不丢选择', async ({ page }) => {
      await login(page)
      await page.goto('/instances?view=list&groupBy=none')
      const table = page.getByTestId('instances-table-virtual')
      await expect(table).toBeVisible()
      // 只补充种子实例缺失的 PID，通过搜索重新请求该行，资源读数走原有批量指标接口。
      const pid = viewport.width === 320 ? 2147483647 : 3987654
      await page.evaluate(async ({ path, pid }) => {
        const { db } = await import(path)
        db('instances').update(1, { pid })
      }, { path: devMockModuleURL('db/index.ts'), pid })
      await page.getByRole('searchbox', { name: '搜索实例' }).fill('survival-1')
      await expect(table).toHaveAttribute('data-total-count', '1')
      const runtime = table.getByTestId('instance-row-runtime')
      await expect(runtime).toContainText(`PID ${pid}`)
      await expect(runtime).toContainText(/内存\s*\d/)
      await runtime.evaluate(el => el.scrollIntoView({ block: 'center' }))
      expect(await runtime.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)

      const expected = { pid: `PID ${pid}`, port: '端口 25565', cpu: /^CPU\s*\d+(?:\.\d+)?%$/, memory: /^内存\s*[\d.]+[GMK]$/ }
      for (const [field, value] of Object.entries(expected)) {
        await expect(runtime.locator(`[data-field="${field}"]`)).toHaveText(value)
      }

      // textContent 即使被省略号截断也完整。测量真实文字行框，两端命中自身才没有被祖先裁剪或固定列遮挡。
      await expect.poll(() => runtime.evaluate(el => {
        const fields = Array.from(el.querySelectorAll<HTMLElement>('[data-field]'))
        const boxes = fields.map(field => field.getBoundingClientRect())
        return fields.filter((field, i) => {
          const box = boxes[i]!
          if (boxes.slice(i + 1).some(b => b.left < box.right && b.right > box.left && b.top < box.bottom && b.bottom > box.top)) return true
          const range = document.createRange()
          range.selectNodeContents(field)
          const lines = Array.from(range.getClientRects())
          return !lines.length || lines.some(line => {
            const y = (line.top + line.bottom) / 2
            return line.left < box.left - 1 || line.right > box.right + 1 ||
              !field.contains(document.elementFromPoint(line.left + 1, y)) ||
              !field.contains(document.elementFromPoint(line.right - 1, y))
          })
        }).map(field => field.dataset.field)
      })).toEqual([])

      const row = table.locator('tr[data-instance-id="1"]')
      const checkbox = row.getByRole('checkbox', { name: 'survival-1', exact: true })
      await checkbox.check()
      await expect(row.getByRole('button', { name: '停止', exact: true })).toBeEnabled()
      await row.getByRole('button', { name: '更多操作' }).click()
      const menu = page.getByRole('menu')
      await expect(menu).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(menu).toBeHidden()
      await expect(checkbox).toBeChecked()
    })
  })
}
