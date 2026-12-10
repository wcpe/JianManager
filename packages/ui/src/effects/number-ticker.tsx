/**
 * NumberTicker —— 源码集成自 Magic UI（magicui.design/registry number-ticker）。
 *
 * 与上游的差异（逐条论证，非魔改）：
 * ① cn 路径改包内 lib/utils（上游 @/lib/utils 是其站点别名）；
 * ② 接入 useReducedMotion：偏好减少动效时直接落终值——上游不做无障碍降级，
 *    而数值翻滚对前庭敏感用户是典型刺激源；
 * ③ 数值格式化千分位交给调用方（value 仍是 number），行为不变；
 * ④ 终值语义修正：上游 direction='down' 时滚动终值停在 startValue，
 *    与 reduced-motion 降级落 value 互相矛盾；本件统一为「终值恒是真实值 value」，
 *    direction 退化为表达性标记（倒数写法 startValue>value 自然下滚）。
 */
'use client'

import { useEffect, useRef, type ComponentPropsWithoutRef } from 'react'
import { useInView, useMotionValue, useSpring } from 'motion/react'

import { cn } from '../lib/utils'
import { useReducedMotion } from '../hooks/useReducedMotion'

interface NumberTickerProps extends ComponentPropsWithoutRef<'span'> {
  value: number
  startValue?: number
  direction?: 'up' | 'down'
  delay?: number
  decimalPlaces?: number
}

export function NumberTicker({
  value,
  startValue = 0,
  direction = 'up',
  delay = 0,
  decimalPlaces = 0,
  className,
  ...props
}: NumberTickerProps) {
  const ref = useRef<HTMLSpanElement>(null)
  // 终值恒为 value（与上游分歧，见文件头注释③）：initial 恒 startValue，
  // direction 不再改变方向语义，只是调用方的表达性标记。
  const motionValue = useMotionValue(startValue)
  const springValue = useSpring(motionValue, {
    damping: 60,
    stiffness: 100,
  })
  const isInView = useInView(ref, { once: true, margin: '0px' })
  const reducedMotion = useReducedMotion()

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | null = null

    if (isInView) {
      timer = setTimeout(
        () => {
          motionValue.set(value)
        },
        reducedMotion ? 0 : delay * 1000,
      )
    }

    return () => {
      if (timer !== null) {
        clearTimeout(timer)
      }
    }
  }, [motionValue, isInView, delay, value, direction, startValue, reducedMotion])

  useEffect(() => {
    if (reducedMotion) return
    const unsubscribe = springValue.on('change', (latest) => {
      if (ref.current) {
        ref.current.textContent = Intl.NumberFormat('en-US', {
          minimumFractionDigits: decimalPlaces,
          maximumFractionDigits: decimalPlaces,
        }).format(Number(latest.toFixed(decimalPlaces)))
      }
    })
    return unsubscribe
  }, [springValue, decimalPlaces, reducedMotion])

  // reduced-motion：绕开整段 spring 异步链，首帧即终值（等宽数字不抖动）。
  // 正常模式首帧渲染 startValue——既消灭空帧闪烁，也覆盖 value===startValue 时
  // spring 不产生 change 事件、textContent 永远写不进来的零值空白死角。
  const fmt = (n: number) =>
    Intl.NumberFormat('en-US', {
      minimumFractionDigits: decimalPlaces,
      maximumFractionDigits: decimalPlaces,
    }).format(n)
  const finalText = reducedMotion ? fmt(value) : fmt(startValue)

  return (
    <span
      ref={ref}
      className={cn('inline-block tabular-nums tracking-wider', className)}
      {...props}
    >
      {finalText}
    </span>
  )
}
