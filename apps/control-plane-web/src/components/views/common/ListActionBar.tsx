import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'

interface ListActionBarProps {
  storageKey: string
  page: number
  pageSize: number
  total: number
  disabled?: boolean
  onPage: (page: number) => void
  selectPage?: ReactNode
  children?: ReactNode
}

/** 结果区占一行。选择操作替换范围和快速翻页，保持鼠标下的第一行位置不变。 */
export function ListActionBar({ storageKey, page, pageSize, total, disabled, onPage, selectPage, children }: ListActionBarProps) {
  const { t } = useTranslation()
  const bar = useRef<HTMLDivElement>(null)
  const selected = Boolean(children)
  const scrollMetrics = useRef({ scrollTop: 0, scrollHeight: 0, clientHeight: 0, atBottom: false, selected: false })
  const first = total ? (page - 1) * pageSize + 1 : 0
  const last = Math.min(page * pageSize, total)
  const pages = Math.max(1, Math.ceil(total / pageSize))

  // 选择栏是同一行内容的替换，不应让用户在列表底部丢失当前阅读位置。
  // 浏览器的 scroll anchoring 在工作区显式关闭时不会自动补偿，尤其是清空选择后
  // 选择栏内部内容收起的瞬间。记录滚动容器的最新状态，在这一行收起后恢复原锚点。
  useLayoutEffect(() => {
    const el = bar.current
    const root = el?.closest<HTMLElement>('[data-workspace-scroll]')
    if (!root) return
    const record = () => {
      const max = Math.max(0, root.scrollHeight - root.clientHeight)
      scrollMetrics.current = {
        scrollTop: root.scrollTop,
        scrollHeight: root.scrollHeight,
        clientHeight: root.clientHeight,
        atBottom: max > 0 && root.scrollTop >= max - 2,
        selected: scrollMetrics.current.selected,
      }
    }
    record()
    root.addEventListener('scroll', record, { passive: true })
    return () => root.removeEventListener('scroll', record)
  }, [])

  useLayoutEffect(() => {
    const el = bar.current
    const root = el?.closest<HTMLElement>('[data-workspace-scroll]')
    const previous = scrollMetrics.current
    if (root && previous.selected && !selected) {
      const delta = root.scrollHeight - previous.scrollHeight
      if (previous.atBottom) {
        root.scrollTop = Math.max(0, root.scrollHeight - root.clientHeight)
      } else if (delta !== 0) {
        root.scrollTop = Math.max(0, previous.scrollTop + delta)
      }
    }
    if (root) {
      const max = Math.max(0, root.scrollHeight - root.clientHeight)
      scrollMetrics.current = {
        scrollTop: root.scrollTop,
        scrollHeight: root.scrollHeight,
        clientHeight: root.clientHeight,
        atBottom: max > 0 && root.scrollTop >= max - 2,
        selected,
      }
    }
  }, [selected])

  // 页面只有一个纵向滚动容器。详情返回恢复列表位置，换页或修改条件从新结果开头阅读。
  const previous = useRef(storageKey)
  useLayoutEffect(() => {
    const el = bar.current
    const root = el?.closest<HTMLElement>('[data-workspace-scroll]')
    if (!el || !root) return
    let saved: number
    try {
      saved = Number(sessionStorage.getItem(storageKey))
    } catch {
      // 隐私模式不提供存储时，仍可在页面内正常浏览和翻页。
      root.scrollTop = 0
      return
    }
    const restore = previous.current === storageKey && Number.isFinite(saved) && saved > 0
    previous.current = storageKey
    root.scrollTop = restore ? saved : 0
    let timer: number | undefined
    const persist = (position: number) => {
      try {
        if (position > 0) sessionStorage.setItem(storageKey, String(position))
        else sessionStorage.removeItem(storageKey)
      } catch {
        // 存储已满时不影响滚动。
      }
    }
    const save = () => {
      window.clearTimeout(timer)
      if (root.scrollTop > 0) {
        persist(Math.round(root.scrollTop))
      } else {
        // 导航离开时浏览器也会把 scrollTop 归零，不能覆盖上一次阅读位置。
        timer = window.setTimeout(() => persist(0), 150)
      }
    }
    root.addEventListener('scroll', save, { passive: true })
    return () => {
      window.clearTimeout(timer)
      root.removeEventListener('scroll', save)
    }
  }, [storageKey])

  return (
    <div className="jm-list-actions" ref={bar} data-selected={selected} data-slot="list-actions">
      {selectPage}
      {children || (
        <>
          <span className="jm-result-count min-w-0 truncate text-xs tabular-nums text-muted-foreground">
            {total ? t('operations.results', { first, last, total: total.toLocaleString() }) : t('operations.empty')}
          </span>
          {pages > 1 && (
            <div className="ml-auto flex shrink-0 items-center gap-1">
              <Button size="icon" variant="ghost" className="size-9" aria-label={t('operations.prev')} disabled={page <= 1 || disabled} onClick={() => onPage(page - 1)}>
                <ChevronLeft className="size-4" />
              </Button>
              <span className="min-w-10 text-center text-xs tabular-nums">{page} / {pages}</span>
              <Button size="icon" variant="ghost" className="size-9" aria-label={t('operations.next')} disabled={page >= pages || disabled} onClick={() => onPage(page + 1)}>
                <ChevronRight className="size-4" />
              </Button>
            </div>
          )}
        </>
      )}
    </div>
  )
}
