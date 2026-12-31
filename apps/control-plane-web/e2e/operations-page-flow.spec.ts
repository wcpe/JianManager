import { expect, test } from '@playwright/test'
import { login } from './helpers'

const sizes = [
  { width: 1122, height: 629 },
  { width: 390, height: 844 },
]
const lists = [
  { label: '服务器', url: '/instances?view=card&groupBy=none', surface: '[data-testid="instances-card-virtual"]', card: '[data-testid="instance-worktable-card"]', batch: 'instances-batch-bar', clear: '清空' },
  { label: '节点', url: '/nodes?layout=card&size=12', surface: '[data-testid="nodes-cards-grid"]', card: '[data-testid^="node-card-"]:not([data-testid^="node-card-select-"])', batch: 'nodes-batch-bar', clear: '取消选择' },
]

for (const item of lists) {
  for (const viewport of sizes) {
    test(item.label + ' ' + viewport.width + 'px 选中时列表不跳，整页滚动可达末项及分页', async ({ page }) => {
      test.setTimeout(120_000)
      await page.setViewportSize(viewport)
      await login(page)
      await page.goto(item.url)
      const root = page.locator('[data-workspace-scroll]')
      const surface = root.locator(item.surface)
      const first = surface.locator(item.card).first()
      const checkbox = first.getByRole('checkbox')
      await expect(checkbox).toBeInViewport()
      await expect(root.locator('[data-slot="list-pagination"]')).toBeVisible()
      // 先让路由进场动画结束，避免把页面切换的位移计入选择栏。
      await root.evaluate(async el => {
        const route = el.querySelector('[data-slot="workspace-route-transition"]')
        await Promise.allSettled((route?.getAnimations() ?? []).map(a => a.finished))
      })
      const before = await surface.boundingBox()
      await checkbox.click()
      const bar = root.getByTestId(item.batch)
      await expect(bar).toBeVisible()
      await expect(checkbox).toBeChecked()
      await expect.poll(async () => Math.abs((await surface.boundingBox())!.y - before!.y)).toBeLessThan(1)
      const checkBounds = async () => {
        const errors = await bar.evaluate(el => {
          const parent = el.closest('[data-slot="list-actions"]')!.getBoundingClientRect()
          const controls = [...el.querySelectorAll('button')].map(button => button.getBoundingClientRect()).filter(rect => rect.width)
          return controls.filter((r, i) =>
            r.left < parent.left || r.right > parent.right || r.top < parent.top || r.bottom > parent.bottom ||
            controls.slice(i + 1).some(o => r.right > o.left && o.right > r.left && r.bottom > o.top && o.bottom > r.top),
          ).length
        })
        expect(errors).toBe(0)
      }
      await checkBounds()
      if (viewport.width < 600) {
        await bar.getByRole('button', { name: '批量操作' }).click()
        const dialog = page.getByRole('dialog')
        await expect(dialog).toBeVisible()
        await expect(dialog.getByRole('button', { name: item.batch === 'nodes-batch-bar' ? '批量排空' : '批量重启' })).toBeInViewport()
        await page.keyboard.press('Escape')
        await expect(dialog).toBeHidden()
        await expect(checkbox).toBeChecked()
      }
      expect(await surface.evaluate(el => el.scrollHeight - el.clientHeight)).toBeLessThanOrEqual(1)
      expect(await root.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
      await root.evaluate(el => { el.scrollTop = el.scrollHeight })
      const last = surface.locator(item.card).last()
      await expect(last).toBeInViewport({ ratio: 0.99 })
      await expect(root.locator('[data-slot="list-pagination"]')).toBeInViewport({ ratio: 0.99 })
      await expect(bar).toBeInViewport({ ratio: 0.99 })
      await checkBounds()
      await bar.getByRole('button', { name: item.clear, exact: true }).click()
      await expect(bar).toHaveCount(0)
      await expect(last).toBeInViewport({ ratio: 0.99 })
      await expect(root.locator('[data-slot="list-pagination"]')).toBeInViewport({ ratio: 0.99 })
    })
  }
}
