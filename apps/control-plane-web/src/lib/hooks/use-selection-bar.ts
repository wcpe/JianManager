import { useEffect, useLayoutEffect, useRef, useState } from 'react'

/** 侧栏宽度可以拖动。操作收进对话框的时机由可用宽度决定。 */
export function useSelectionBar(compact: boolean, clear: () => void, busy: boolean) {
  const ref = useRef<HTMLDivElement>(null)
  const [narrow, setNarrow] = useState(false)
  const inlineWidth = useRef(0)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || compact || typeof ResizeObserver === 'undefined') return
    // 英文动作和三位数计数比中文宽。只在展开态测量整组真实宽度，
    // 收起后保留该值，避免两种布局互相触发尺寸观察。
    const observer = new ResizeObserver(() => {
      const width = el.clientWidth
      if (!width) return
      if (!narrow) {
        const gap = parseFloat(getComputedStyle(el).columnGap) || 0
        const children = Array.from(el.children)
        inlineWidth.current = children.reduce((sum, child) => sum + child.scrollWidth, gap * (children.length - 1)) + 8
      }
      setNarrow(width < Math.max(680, inlineWidth.current))
    })
    observer.observe(el)
    for (const child of el.children) observer.observe(child)
    return () => observer.disconnect()
  }, [compact, narrow])

  useEffect(() => {
    if (busy) return
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return
      if (event.target instanceof Element && event.target.closest('input, textarea, [contenteditable=true]')) return
      if (document.querySelector('[role="dialog"],[role="alertdialog"],[role="menu"],[role="listbox"]')) return
      clear()
    }
    window.addEventListener('keydown', escape)
    return () => window.removeEventListener('keydown', escape)
  }, [clear, busy])

  return { ref, useDialog: compact || narrow }
}
