import { useEffect, type RefObject } from 'react'

/** 原生拖拽期间滚轮事件不可靠。按边缘距离连续滚动，让虚拟列表照常处理 scroll。 */
export function useSidebarDragScroll(ref: RefObject<HTMLDivElement | null>, dragging: boolean) {
  useEffect(() => {
    const list = ref.current
    if (!dragging || !list) return

    let frame = 0
    let last = 0
    let speed = 0
    const stop = () => {
      if (frame) cancelAnimationFrame(frame)
      frame = 0
      speed = 0
    }
    const scroll = (now: number) => {
      // 当前帧的时间戳可能早于本帧内的拖动事件。等时钟前进后再判断是否到达边界。
      if (now <= last) {
        frame = requestAnimationFrame(scroll)
        return
      }
      const before = list.scrollTop
      list.scrollTop += Math.sign(speed) * Math.ceil(Math.abs(speed) * Math.min(40, now - last))
      last = now
      frame = list.scrollTop === before ? 0 : requestAnimationFrame(scroll)
    }
    const track = (event: DragEvent) => {
      const rect = list.getBoundingClientRect()
      const { clientX: x, clientY: y } = event
      if (x < rect.left || x > rect.right || y < rect.top || y > rect.bottom) return stop()
      const edge = Math.min(64, rect.height / 3)
      if (!edge) return stop()
      const direction = Math.max(0, edge - (rect.bottom - y)) - Math.max(0, edge - (y - rect.top))
      if (!direction) return stop()
      speed = 1.15 * direction / edge
      if (!frame) {
        last = performance.now()
        frame = requestAnimationFrame(scroll)
      }
    }
    const leave = (event: DragEvent) => {
      if (!event.relatedTarget) stop()
    }
    // 行和文件夹各自处理落点并可能停止冒泡，在捕获阶段统一跟踪指针。
    document.addEventListener('dragenter', track, true)
    document.addEventListener('dragover', track, true)
    document.addEventListener('dragleave', leave, true)
    document.addEventListener('drop', stop, true)
    document.addEventListener('dragend', stop, true)
    window.addEventListener('blur', stop)
    return () => {
      stop()
      document.removeEventListener('dragenter', track, true)
      document.removeEventListener('dragover', track, true)
      document.removeEventListener('dragleave', leave, true)
      document.removeEventListener('drop', stop, true)
      document.removeEventListener('dragend', stop, true)
      window.removeEventListener('blur', stop)
    }
  }, [dragging, ref])
}
