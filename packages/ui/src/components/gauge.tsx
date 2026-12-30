import { resourceLevel, statusColorVar, type StatusLevel } from '../lib/threshold'

/** 环形资源仪表盘：按阈值变色，用于节点/总览的 CPU/内存/磁盘占用。 */
export function ResourceGauge({
  label,
  value,
  max = 100,
  unit = '%',
  level,
  size = 92,
  thickness = 8,
  decimals = 0,
}: {
  /** 环下方的说明；省略则只渲染环，供「环 + 卡内标签」的紧凑布局复用。 */
  label?: string
  value: number
  max?: number
  unit?: string
  /** 显式等级；不传按 value/max 百分比走资源阈值。 */
  level?: StatusLevel
  size?: number
  thickness?: number
  /** 中心数值保留的小数位（默认 0；如负载倍数用 2）。 */
  decimals?: number
}) {
  // 缺数（NaN）时环按 0% 画：中心仍显示「—」，但不能把 NaN 写进 SVG 属性。
  const safeValue = Number.isFinite(value) ? value : 0
  const pct = max > 0 ? Math.min(100, Math.max(0, (safeValue / max) * 100)) : 0
  const lvl = level ?? resourceLevel(pct)
  /*
    【为何半径要减 thickness 而不只是 thickness/2】
    环的可见外沿 = r + strokeWidth/2。若取 r = (size - thickness) / 2，
    idle 时外沿恰好贴着 size/2（92 尺寸下 42+4=46，视口半宽也是 46）——
    看上去没问题，但**一点余量也没留**：调用方一旦把描边加粗（悬浮/聚焦
    时 stroke-width 8→10，见 OverviewPageView 的 hover:[&_svg_circle:last-child]、
    focus-visible:...），外沿就变成 42+5=47，超出 SVG 视口 1px 被裁掉。

    SVG 默认 overflow:hidden，描边超出的部分不会画出来——于是环的上下
    左右各少一块，看上去像「球被卡掉了一条边」。

    故按**最粗描边**预留空间：r = (size - maxStroke) / 2，maxStroke 取
    thickness 的两倍与 thickness+4 中的较大者，足以覆盖常见的加粗幅度。
    这样环永远完整，而不是「平时刚好、一 hover 就缺角」。
   */
  const maxStroke = Math.max(thickness * 2, thickness + 4)
  const r = (size - maxStroke) / 2
  const circ = 2 * Math.PI * r
  const offset = circ * (1 - pct / 100)
  const color = statusColorVar(lvl)
  return (
    <div className="jm-resource-gauge flex flex-col items-center gap-1.5" data-slot="resource-gauge">
      <div className="jm-resource-gauge-viz relative" style={{ width: size, height: size, "--gauge-color": color } as React.CSSProperties}>
        <svg width={size} height={size} className="-rotate-90" aria-hidden="true">
          <circle className="jm-resource-gauge-track" cx={size / 2} cy={size / 2} r={r} fill="none" stroke="var(--muted)" strokeWidth={thickness} />
          <circle
            className="jm-resource-gauge-value"
            cx={size / 2}
            cy={size / 2}
            r={r}
            fill="none"
            stroke={color}
            strokeWidth={thickness}
            strokeDasharray={circ}
            strokeDashoffset={offset}
            strokeLinecap="round"
            style={{ transition: 'stroke-dashoffset 0.4s ease' }}
          />
        </svg>
        <div className="jm-resource-gauge-core absolute inset-[12%] flex flex-col items-center justify-center rounded-full">
          <span
            className={'jm-resource-gauge-number font-semibold tabular-nums ' + (size < 56 ? 'text-sm' : 'text-xl')}
            style={{ color }}
          >
            {Number.isFinite(value) ? value.toFixed(decimals) : '—'}
          </span>
          {unit && <span className="jm-resource-gauge-unit text-[10px] font-medium text-muted-foreground">{unit}</span>}
        </div>
      </div>
      {label && <span className="jm-resource-gauge-label text-xs font-medium text-muted-foreground">{label}</span>}
    </div>
  )
}
