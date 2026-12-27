/**
 * 侧栏宽度布局纯函数与常量。
 *
 * 宽度真源只在这里：store 持久化、拖动/键盘调整与外壳 CSS 变量都经
 * {@link clampSidebarWidth} 归一，避免三处各写一份上下限而漂移。
 */

/** 侧栏展开态默认宽度（px），与原型 `.sidebar` 的 246px 对齐。 */
export const SIDEBAR_WIDTH_DEFAULT = 246

/** 侧栏展开态最小宽度（px）：再窄会挤压资源面板的搜索框与双行行内容。 */
export const SIDEBAR_WIDTH_MIN = 200

/** 侧栏展开态最大宽度（px）：再宽会侵占主内容区。 */
export const SIDEBAR_WIDTH_MAX = 420

/**
 * 把任意数值归一为合法侧栏宽度：取整后夹到 [MIN, MAX]。
 * 非有限数（NaN / ±Infinity / 非数值）回退默认宽度，避免把 NaN 写进 CSS 变量。
 */
export function clampSidebarWidth(width: number): number {
  if (typeof width !== 'number' || !Number.isFinite(width)) return SIDEBAR_WIDTH_DEFAULT
  const rounded = Math.round(width)
  if (rounded < SIDEBAR_WIDTH_MIN) return SIDEBAR_WIDTH_MIN
  if (rounded > SIDEBAR_WIDTH_MAX) return SIDEBAR_WIDTH_MAX
  return rounded
}

/**
 * 由指针位置计算新的侧栏宽度：起点宽度 + 指针横向位移，再经 clamp 归一。
 * 抽成纯函数便于单测，也让拖动与键盘共用同一套边界规则。
 */
export function widthFromPointer(startWidth: number, startX: number, currentX: number): number {
  return clampSidebarWidth(startWidth + (currentX - startX))
}
