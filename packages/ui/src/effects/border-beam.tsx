/**
 * BorderBeam —— 源码集成自 Magic UI（registry border-beam）。
 *
 * 与上游的差异：① cn 路径改包内；② 默认色改 token（上游默认 #ffaa40/#9c40ff
 * 硬编码色值违反包内禁硬编码红线，改 primary/accent 语义 token）；③ 默认时长
 * 取 lib/motion-tokens；④ useReducedMotion 开启时不渲染光束（持续循环动效
 * 是前庭刺激源，降级即无动效）。
 */
'use client'

import { motion, type MotionStyle, type Transition } from 'motion/react'

import { cn } from '../lib/utils'
import { motionDurationBeamLoop } from '../lib/motion-tokens'
import { useReducedMotion } from '../hooks/useReducedMotion'

interface BorderBeamProps {
  /** 光束尺寸（px）。 */
  size?: number
  /** 环绕一周时长（秒）。 */
  duration?: number
  /** 起始延迟（秒）。 */
  delay?: number
  /** 光束渐变色起点，默认 primary token。 */
  colorFrom?: string
  /** 光束渐变色终点，默认 accent token。 */
  colorTo?: string
  /** motion transition 覆盖。 */
  transition?: Transition
  className?: string
  style?: React.CSSProperties
  /** 反向环绕。 */
  reverse?: boolean
  /** 初始偏移（0-100）。 */
  initialOffset?: number
  /** 光束边框宽度（px）。 */
  borderWidth?: number
}

export function BorderBeam({
  className,
  size = 50,
  delay = 0,
  duration = motionDurationBeamLoop,
  colorFrom = 'var(--primary)',
  colorTo = 'var(--accent)',
  transition,
  style,
  reverse = false,
  initialOffset = 0,
  borderWidth = 1,
}: BorderBeamProps) {
  const reducedMotion = useReducedMotion()
  if (reducedMotion) return null

  return (
    <div
      className="pointer-events-none absolute inset-0 rounded-[inherit] border-(length:--border-beam-width) border-transparent mask-[linear-gradient(transparent,transparent),linear-gradient(black,black)] mask-intersect [mask-clip:padding-box,border-box]"
      style={
        {
          '--border-beam-width': `${borderWidth}px`,
        } as React.CSSProperties
      }
    >
      <motion.div
        className={cn(
          'absolute aspect-square',
          'bg-linear-to-l from-(--color-from) via-(--color-to) to-transparent',
          className,
        )}
        style={
          {
            width: size,
            offsetPath: `rect(0 auto auto 0 round ${size}px)`,
            '--color-from': colorFrom,
            '--color-to': colorTo,
            ...style,
          } as MotionStyle
        }
        initial={{ offsetDistance: `${initialOffset}%` }}
        animate={{
          offsetDistance: reverse
            ? [`${100 - initialOffset}%`, `${-initialOffset}%`]
            : [`${initialOffset}%`, `${100 + initialOffset}%`],
        }}
        transition={{
          repeat: Infinity,
          ease: 'linear',
          duration,
          delay: -delay,
          ...transition,
        }}
      />
    </div>
  )
}
