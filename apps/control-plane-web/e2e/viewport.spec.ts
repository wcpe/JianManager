import { expect, test } from '@playwright/test'
import { expectFullyInViewport, maxClippedPixels } from './viewport'

test('可见性判据容许亚像素取整，能发现祖先容器裁掉的一整像素', async ({ page }) => {
  await page.setContent(
    '<div style="width:100px;height:32px;overflow:hidden">' +
    '<button style="display:block;width:100.03125px;height:32px;border:0;padding:0">批准</button></div>',
  )
  const button = page.getByRole('button', { name: '批准' })
  await expectFullyInViewport(button)
  await button.evaluate((el) => { el.style.width = '101px' })
  expect(await maxClippedPixels(button)).toBe(1)
  await button.evaluate((el) => { el.style.width = '100px'; el.style.height = '33px' })
  expect(await maxClippedPixels(button)).toBe(1)
  await button.evaluate((el) => { el.style.transform = 'translateX(150px)' })
  expect(await maxClippedPixels(button)).toBe(Number.POSITIVE_INFINITY)
})
