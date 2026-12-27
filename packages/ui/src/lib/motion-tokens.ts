/**
 * JS 动效参数的 token 镜像。
 *
 * CSS 侧真源在 styles/theme-map.css 的 --motion-duration-* 与 --motion-easing-*（注释里星号与斜杠不得相邻，免得提前闭合块注释）；
 * motion（JS 动画库）只收数字秒，读不了 CSS 变量，故这里按 token 定义做唯一镜像，
 * 全包 JS 动效一律取这里的常量——改 token 时两边同步改，禁止组件里散落定值。
 */
export const motionDuration = {
  fast: 0.12,
  normal: 0.18,
  slow: 0.32,
  route: 0.36,
} as const

/** BlurFade 入场是比常规交互更慢的展示动效，upstream 默认 0.4s 语义上属于展示档。 */
export const motionDurationEntrance = 0.4

/** BorderBeam 环绕一周是持续型装饰动效，与时长档位不同类，单独命名常驻。 */
export const motionDurationBeamLoop = 6
