/** 字节 → 紧凑可读（G/M/K）。 */
export function fmtBytes(b: number): string {
  if (!Number.isFinite(b) || b <= 0) return '0'
  if (b >= 1e9) return `${(b / 1024 / 1024 / 1024).toFixed(1)}G`
  if (b >= 1e6) return `${(b / 1024 / 1024).toFixed(0)}M`
  return `${(b / 1024).toFixed(0)}K`
}

/** 数值 → 定长小数展示；`null` 统一显示 `--`（缺测量与「零」必须可区分）。 */
export function displayNumber(value: number | null | undefined, suffix = ''): string {
  return value == null || !Number.isFinite(value) ? '--' : `${value.toFixed(suffix === '%' ? 1 : 0)}${suffix}`
}
