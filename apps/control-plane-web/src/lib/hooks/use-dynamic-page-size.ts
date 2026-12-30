import { useEffect, useState } from 'react'

/**
 * 动态分页大小：按「表格当前能放下多少行」算出每页条数。
 *
 * 【为什么需要动态】固定 20 行/页在两种情况下都不对：
 * - 节点只有 2 台时，一页 20 行意味着容器铺满但内容只占两行，下方一片空白；
 * - 小屏（如 768 高）时，一页 20 行放不下，用户每页都得滚一次——分页就失去了
 *   「一屏看完一页」的意义。
 * 动态算出来后，翻一页正好换一屏内容，分页才真正等价于「换屏」。
 *
 * 【怎么算】用 `ResizeObserver` 观测表格容器的**真实高度**，减去表头与分页条，
 * 再除以单行高度（含边框）。全部为实测值，不做跨设备估算。
 *
 * 【为什么留 1 行余量】表格底部常有半行被裁（浏览器按小数像素布局），
 * 不留余量时最后一行会「露一半」，视觉上像截断。宁可每页少一行。
 */
export function useDynamicPageSize({
  container,
  rowHeight,
  headerHeight,
  footerHeight,
  min = 5,
  max = 100,
}: {
  /** 表格滚动容器（高度由布局决定）。 */
  container: HTMLElement | null
  /** 单行高度（含分隔线）。 */
  rowHeight: number
  /** 表头高度。 */
  headerHeight: number
  /** 分页条高度（若分页条在容器外，传 0）。 */
  footerHeight: number
  min?: number
  max?: number
}): number {
  const [size, setSize] = useState(min)

  // 回调 ref 在表格挂载、切换布局和卸载时更新 container。卡片与详情页无需逐帧等待表格。
  useEffect(() => {
    if (!container) return
    const compute = () => {
      const available = container.clientHeight - headerHeight - footerHeight
      const rows = Math.floor(available / rowHeight) - 1
      setSize(Math.max(min, Math.min(max, rows)))
    }
    compute()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(compute)
    observer.observe(container)
    return () => observer.disconnect()
  }, [container, rowHeight, headerHeight, footerHeight, min, max])

  return size
}
