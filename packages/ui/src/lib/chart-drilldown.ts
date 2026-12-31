/**
 * 图表十字轴钻取的纯逻辑：吸附、主值选取、钉住状态机。无 React 依赖，便于 vitest 单测。
 */

import { hoverSnapshotAt, type HoverSnapshot, type SampleRow } from './chart-hover'

/**
 * 钻取快照：在 hoverSnapshotAt 之上补「吸附语义」的显式表达——
 * 十字线锁定的永远是最接近的真实采样行，显示值是该采样时刻的精确读数而非插值。
 */
export function drilldownSnapshotAt(
  rows: SampleRow[],
  series: { key: string; name: string }[],
  targetTs: string,
): HoverSnapshot | null {
  return hoverSnapshotAt(rows, series, targetTs)
}

/**
 * 横向参考线的主值：取快照里第一条非缺测序列的值。
 * 多序列图每序列各画一条横线会互相糊住（量纲常不一致——TPS 20 与内存 8GiB 共享纵轴时
 * 横线毫无意义甚至误导），故只画一条并标明属于哪条序列；调用方排序即表达主次。
 */
export function crosshairPrimaryValue(snapshot: HoverSnapshot): { key: string; value: number } | null {
  for (const entry of snapshot.entries) {
    if (entry.value != null && Number.isFinite(entry.value)) {
      return { key: entry.key, value: entry.value }
    }
  }
  return null
}

/**
 * 钉住状态机（纯函数版，组件用 useState 承载）：
 * - 未钉时点击 → 钉住该时间点；
 * - 已钉时点击另一时间点 → 钉子移动过去（对比阅读时不需要先解除再钉）；
 * - 已钉时点击同一时间点 → 解除（toggle 语义）；
 * - Esc/解除按钮 → 组件侧直接置 null，不走本函数。
 */
export function nextPinnedTs(current: string | null, clickedTs: string): string | null {
  if (current === clickedTs) return null
  return clickedTs
}

// 触屏首次点击先触发模拟 mousemove，Recharts 在下一帧才解析出采样点。
// 将点击回调也放到这一帧，避免读取空标签或上次触摸的时间。
const touchChartEvents = ['mousemove', 'touchmove', 'pointermove', 'scroll', 'wheel', 'click'] as const

export function chartTapOptions() {
  return typeof navigator !== 'undefined' && navigator.maxTouchPoints > 0
    ? { throttledEvents: touchChartEvents }
    : {}
}
