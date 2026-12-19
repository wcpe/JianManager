/**
 * BlurFade —— 源码集成自 Magic UI（registry blur-fade）。
 *
 * 与上游的差异：① cn 用不到（本件不拼类）故无改；② useReducedMotion 降级为
 * 直接呈现（跳过模糊/位移插值）；③ 默认 duration 取 lib/motion-tokens 的
 * 入场档常量而非散落定值。
 */
'use client'

import { useRef } from 'react'
import {
  AnimatePresence,
  motion,
  useInView,
  type MotionProps,
  type UseInViewOptions,
  type Variants,
} from 'motion/react'

import { motionDurationEntrance } from '../lib/motion-tokens'
import { useReducedMotion } from '../hooks/useReducedMotion'

type MarginType = UseInViewOptions['margin']

interface BlurFadeProps extends MotionProps {
  children: React.ReactNode
  className?: string
  variant?: {
    hidden: { y: number }
    visible: { y: number }
  }
  duration?: number
  delay?: number
  offset?: number
  direction?: 'up' | 'down' | 'left' | 'right'
  inView?: boolean
  inViewMargin?: MarginType
  blur?: string
}

const getFilter = (v: Variants[string]) => (typeof v === 'function' ? undefined : v.filter)

export function BlurFade({
  children,
  className,
  variant,
  duration = motionDurationEntrance,
  delay = 0,
  offset = 6,
  direction = 'down',
  inView = false,
  inViewMargin = '-50px',
  blur = '6px',
  ...props
}: BlurFadeProps) {
  const ref = useRef(null)
  const inViewResult = useInView(ref, { once: true, margin: inViewMargin })
  const isInView = !inView || inViewResult
  const reducedMotion = useReducedMotion()
  const defaultVariants: Variants = {
    hidden: {
      [direction === 'left' || direction === 'right' ? 'x' : 'y']:
        direction === 'right' || direction === 'down' ? -offset : offset,
      opacity: 0,
      filter: `blur(${blur})`,
    },
    visible: {
      [direction === 'left' || direction === 'right' ? 'x' : 'y']: 0,
      opacity: 1,
      filter: `blur(0px)`,
    },
  }
  const combinedVariants = variant ?? defaultVariants

  const hiddenFilter = getFilter(combinedVariants.hidden)
  const visibleFilter = getFilter(combinedVariants.visible)

  const shouldTransitionFilter =
    hiddenFilter != null && visibleFilter != null && hiddenFilter !== visibleFilter

  return (
    <AnimatePresence>
      <motion.div
        ref={ref}
        initial={reducedMotion ? 'visible' : 'hidden'}
        animate={reducedMotion || isInView ? 'visible' : 'hidden'}
        exit="hidden"
        variants={combinedVariants}
        transition={{
          delay: 0.04 + delay,
          // reduced-motion：时长归零即瞬时到位，不插值
          duration: reducedMotion ? 0 : duration,
          ease: 'easeOut',
          ...(shouldTransitionFilter ? { filter: { duration: reducedMotion ? 0 : duration } } : {}),
        }}
        className={className}
        {...props}
      >
        {children}
      </motion.div>
    </AnimatePresence>
  )
}
