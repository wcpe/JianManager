import { useEffect, useState, type RefObject } from 'react'

/** 窗口断点只用于首次测量前的估算，以及未传入容器的旧布局。 */
export function readCardColumns(): number {
  if (typeof window === 'undefined') return 4
  if (window.innerWidth >= 1280) return 4
  if (window.innerWidth >= 1024) return 3
  if (window.innerWidth >= 640) return 2
  return 1
}

/** 卡片的启停、重启、文件和终端操作需要的最小宽度。行模型与 CSS 都使用返回的列数。 */
export function columnsForCardArea(width: number, gap: number): number {
  const minWidth = 232
  return Math.max(1, Math.min(4, Math.floor((width + gap) / (minWidth + gap))))
}

/** 侧栏展开和收起会改变内容区宽度，只有跨过可排下整列的边界才更新虚拟行。 */
export function useCardColumns(area?: RefObject<HTMLDivElement | null>, gap = 8): number {
  const [columns, setColumns] = useState(readCardColumns)

  useEffect(() => {
    const element = area?.current
    if (element && typeof ResizeObserver !== 'undefined') {
      const observer = new ResizeObserver(([entry]) => {
        if (entry && entry.contentRect.width > 0) setColumns(columnsForCardArea(entry.contentRect.width, gap))
      })
      observer.observe(element)
      return () => observer.disconnect()
    }
    const update = () => setColumns(readCardColumns())
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [area, gap])

  return columns
}
