import { expect, type Locator } from '@playwright/test'

/**
 * 验证视口与所有裁剪祖先的实际交集，不代替布局测试自动滚动。
 * Chromium 的交集比例可能因为小数坐标不足 1，逐边计算能区分舍入和真实遮挡。
 */
export async function maxClippedPixels(locator: Locator): Promise<number> {
  return locator.evaluate(
    (element) => new Promise<number>((resolve) => {
      const observer = new IntersectionObserver(([entry]) => {
        observer.disconnect()
        const box = entry.boundingClientRect
        const visible = entry.intersectionRect
        if (!entry.isIntersecting || visible.width <= 0 || visible.height <= 0) {
          resolve(Number.POSITIVE_INFINITY)
          return
        }
        resolve(Math.max(
          0,
          visible.left - box.left,
          visible.top - box.top,
          box.right - visible.right,
          box.bottom - visible.bottom,
        ))
      })
      observer.observe(element)
    }),
  )
}

export async function expectFullyInViewport(locator: Locator) {
  await expect(locator).toBeVisible()
  await expect.poll(
    () => maxClippedPixels(locator),
    { message: `${locator} 的任一边被裁剪超过半个 CSS 像素` },
  ).toBeLessThanOrEqual(0.5)
}
