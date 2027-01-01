import { Fragment, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { MoreHorizontal } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { usePhoneScreen } from '@/lib/hooks/use-narrow-workspace'
import { InstanceTabSettingsPopover } from './InstanceTabSettingsPopover'
import { TAB_GROUP, TAB_ICON, TAB_LABEL_KEY, type TabKey } from '@/lib/instances/instance-console-tabs'
import type { InstanceTabPreferenceMode } from '@/lib/instances/instance-tab-preferences'

export interface InstanceTabBarProps {
  allTabs?: TabKey[]
  secondary?: boolean
  actions?: ReactNode
  onPaneDrag?: (tab: TabKey, x: number, y: number, phase: 'move' | 'drop' | 'cancel') => boolean
  visibleTabs: TabKey[]
  activeTab: TabKey
  onActiveTabChange: (tab: TabKey) => void
  tabOrder: TabKey[]
  onTabOrderChange?: (tabOrder: TabKey[]) => void
  tabPreferenceMode: InstanceTabPreferenceMode
  onFixDefaultTab?: (tab: TabKey) => void
  onFollowLastTab?: () => void
}

interface TabOverflowState {
  visible: TabKey[]
  hidden: TabKey[]
}

interface TabDragState {
  tab: TabKey
  x: number
  y: number
  dropIndex: number
  moved: boolean
}

const TAB_ITEM_GAP = 2
const SETTINGS_RESERVED_WIDTH = 34
const MORE_RESERVED_WIDTH = 86
const CARD_HORIZONTAL_PADDING = 16

/**
 * 实例页签栏：页签默认全部直接铺开，仅在实际宽度不足时把靠后页签动态收纳到「更多」；
 * 支持直接拖拽页签排序，拖动时显示浮起预览与插入落点。
 */
export function InstanceTabBar({
  visibleTabs,
  allTabs = visibleTabs,
  secondary = false,
  actions,
  onPaneDrag,
  activeTab,
  onActiveTabChange,
  tabOrder,
  onTabOrderChange,
  tabPreferenceMode,
  onFixDefaultTab,
  onFollowLastTab,
}: InstanceTabBarProps) {
  const { t } = useTranslation()
  const orderedTabs = useMemo(
    () => [
      ...tabOrder.filter((tab) => visibleTabs.includes(tab)),
      ...visibleTabs.filter((tab) => !tabOrder.includes(tab)),
    ],
    [tabOrder, visibleTabs],
  )
  const orderedKey = orderedTabs.join(',')

  const [overflow, setOverflow] = useState<TabOverflowState>(() => ({ visible: orderedTabs, hidden: [] }))
  const [drag, setDrag] = useState<TabDragState | null>(null)
  const barRef = useRef<HTMLDivElement>(null)
  const tabRefs = useRef(new Map<TabKey, HTMLButtonElement>())
  const measureRefs = useRef(new Map<TabKey, HTMLSpanElement>())
  const pendingDragRef = useRef<{ tab: TabKey; pointerId: number; startX: number; startY: number; active: boolean; centers: number[] } | null>(null)
  const dragStateRef = useRef<TabDragState | null>(null)
  const suppressClickRef = useRef<TabKey | null>(null)
  const ghostRef = useRef<HTMLDivElement>(null)
  const canReorder = !!onTabOrderChange
  const actionWidth = (canReorder && !secondary ? SETTINGS_RESERVED_WIDTH : 0) + (actions ? (secondary ? 66 : 34) : 0)
  const phone = usePhoneScreen()
  const trackRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const track = trackRef.current
    const tab = tabRefs.current.get(activeTab)
    if (!phone || !track || !tab) return
    const left = tab.getBoundingClientRect().left - track.getBoundingClientRect().left
    if (left < 0 || left + tab.offsetWidth > track.clientWidth) {
      track.scrollLeft += left - (track.clientWidth - tab.offsetWidth) / 2
    }
  }, [activeTab, phone, orderedKey])

  useEffect(() => {
    if (phone) return
    const compute = () => {
      const element = barRef.current
      if (!element || element.clientWidth <= 0 || orderedTabs.length === 0) {
        setOverflow((previous) => {
          if (previous.visible.join(',') === orderedTabs.join(',') && previous.hidden.length === 0) return previous
          return { visible: orderedTabs, hidden: [] }
        })
        return
      }
      const available = Math.max(0, element.clientWidth - CARD_HORIZONTAL_PADDING - actionWidth)
      const widths = new Map<TabKey, number>()
      const widthOf = (tab: TabKey) => {
        const cached = widths.get(tab)
        if (cached !== undefined) return cached
        const width = measureRefs.current.get(tab)?.offsetWidth ?? 68
        widths.set(tab, width)
        return width
      }
      const measureTabs = (tabs: TabKey[]) => tabs.reduce((total, tab, index) => total + (index > 0 ? TAB_ITEM_GAP : 0) + widthOf(tab), 0)

      let visible: TabKey[]
      if (measureTabs(orderedTabs) <= available) {
        visible = orderedTabs
      } else {
        const budget = Math.max(0, available - MORE_RESERVED_WIDTH)
        visible = []
        for (const tab of orderedTabs) {
          if (measureTabs([...visible, tab]) <= budget) visible.push(tab)
          else break
        }
        if (visible.length === 0) visible = [orderedTabs[0]!]
      }
      const visibleSet = new Set(visible)
      const hidden = orderedTabs.filter((tab) => !visibleSet.has(tab))
      const nextKey = `${visible.join(',')}|${hidden.join(',')}`
      setOverflow((previous) => (
        `${previous.visible.join(',')}|${previous.hidden.join(',')}` === nextKey ? previous : { visible, hidden }
      ))
    }

    compute()
    const element = barRef.current
    let observer: ResizeObserver | undefined
    if (element && typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(compute)
      observer.observe(element)
    }
    window.addEventListener('resize', compute)
    return () => {
      observer?.disconnect()
      window.removeEventListener('resize', compute)
    }
    // orderedKey 覆盖页签集合与顺序变化，宽度变化由 ResizeObserver 补足；切页签不再触发重算。
  }, [orderedKey, orderedTabs, actionWidth, phone])

  const visibleKeys = new Set(overflow.visible)
  const fallbackVisible = orderedTabs.filter((tab) => visibleKeys.has(tab))
  let displayedTabs = fallbackVisible.length > 0 || orderedTabs.length === 0 ? fallbackVisible : orderedTabs
  // 当前激活页签若位于「更多」，临时补进标签栏（替换末尾一项），避免切换后看不到当前页签。
  if (activeTab && visibleTabs.includes(activeTab) && !displayedTabs.includes(activeTab)) {
    const nextVisible = displayedTabs.length > 0 ? [...displayedTabs.slice(0, -1), activeTab] : [activeTab]
    displayedTabs = orderedTabs.filter((tab) => nextVisible.includes(tab))
  }
  if (phone) displayedTabs = orderedTabs
  const displayedSet = new Set(displayedTabs)
  const moreMenuTabs = phone ? orderedTabs : orderedTabs.filter((tab) => !displayedSet.has(tab))
  const remainingDisplayed = drag ? displayedTabs.filter((tab) => tab !== drag.tab) : []
  const dropBeforeTab = drag && drag.moved && drag.dropIndex >= 0 && drag.dropIndex < remainingDisplayed.length
    ? remainingDisplayed[drag.dropIndex]
    : null
  const dropAtEnd = drag && drag.moved && drag.dropIndex >= remainingDisplayed.length

  const commitTabDrag = (state: TabDragState) => {
    if (!onTabOrderChange) return
    const reorderedVisible = displayedTabs.filter((tab) => tab !== state.tab)
    const insertAt = Math.max(0, Math.min(state.dropIndex, reorderedVisible.length))
    reorderedVisible.splice(insertAt, 0, state.tab)
    const displayedSetLocal = new Set(displayedTabs)
    let cursor = 0
    const mergedOrder = orderedTabs.map((tab) => (
      displayedSetLocal.has(tab) ? reorderedVisible[cursor++]! : tab
    ))
    // 两栏共用偏好，排序仅替换本栏页签原本所在的位置。
    const fullOrder = [...tabOrder, ...allTabs.filter(tab => !tabOrder.includes(tab))]
    let index = 0
    onTabOrderChange(fullOrder.map(tab => visibleTabs.includes(tab) ? mergedOrder[index++]! : tab))
  }

  const cancelTabDrag = (pointerId: number) => {
    if (pendingDragRef.current?.pointerId !== pointerId) return
    onPaneDrag?.(pendingDragRef.current.tab, 0, 0, 'cancel')
    pendingDragRef.current = null
    dragStateRef.current = null
    suppressClickRef.current = null
    setDrag(null)
  }

  const activateSiblingTab = (current: TabKey, delta: 1 | -1) => {
    if (displayedTabs.length === 0) return
    const index = displayedTabs.indexOf(current)
    const next = displayedTabs[(index + delta + displayedTabs.length) % displayedTabs.length]
    if (next === undefined) return
    tabRefs.current.get(next)?.focus()
    onActiveTabChange(next)
  }

  const activateEdgeTab = (edge: 'first' | 'last') => {
    const key = edge === 'first' ? displayedTabs.at(0) : displayedTabs.at(-1)
    if (key === undefined) return
    tabRefs.current.get(key)?.focus()
    onActiveTabChange(key)
  }

  const DragIcon = drag ? TAB_ICON[drag.tab] : null

  return (
    <Card
      ref={barRef}
      role="tablist"
      aria-label={t(secondary ? 'serverConsole.rightTabs' : 'serverConsole.instanceTabs')}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && pendingDragRef.current) {
          const { pointerId, tab } = pendingDragRef.current
          cancelTabDrag(pointerId)
          // 指针仍被页签捕获，松开时浏览器会补发一次 click。
          suppressClickRef.current = tab
          return
        }
        // 分栏菜单和偏好弹层的按键也会冒泡到这里，只响应页签自身的导航。
        if (!(event.target instanceof HTMLElement) || event.target.getAttribute('role') !== 'tab') return
        if (event.key === 'ArrowRight') {
          event.preventDefault()
          activateSiblingTab(activeTab, 1)
        } else if (event.key === 'ArrowLeft') {
          event.preventDefault()
          activateSiblingTab(activeTab, -1)
        } else if (event.key === 'Home') {
          event.preventDefault()
          activateEdgeTab('first')
        } else if (event.key === 'End') {
          event.preventDefault()
          activateEdgeTab('last')
        }
      }}
      className="relative flex min-w-0 flex-none flex-row items-center gap-1 overflow-hidden px-1.5 py-0 pt-1 sm:px-2 sm:pt-1.5 backdrop-blur-sm"
    >
      <div ref={trackRef} data-testid="instance-tab-track"
        className="flex min-w-0 flex-1 touch-pan-x items-center gap-1 overflow-x-auto overscroll-x-contain [scrollbar-width:none] sm:contents">
      {displayedTabs.map((key) => {
        const Icon = TAB_ICON[key]
        const dragging = drag?.tab === key
        return (
          <Fragment key={key}>
            {dropBeforeTab === key && (
              <span data-testid="instance-tab-drop-marker" aria-hidden className="mx-0.5 h-5 w-0.5 shrink-0 rounded-full bg-primary" />
            )}
            <button
              ref={(el) => {
                if (el) tabRefs.current.set(key, el)
                else tabRefs.current.delete(key)
              }}
              id={`instance-tab-${key}`}
              role="tab"
              type="button"
              data-tab-group={TAB_GROUP[key]}
              aria-selected={activeTab === key}
              aria-controls={`instance-tabpanel-${key}`}
              tabIndex={activeTab === key ? 0 : -1}
              onPointerDown={(event) => {
                if (phone || !canReorder || event.button !== 0 || pendingDragRef.current) return
                suppressClickRef.current = null
                const centers = displayedTabs
                  .filter((tab) => tab !== key)
                  .map((tab) => {
                    const rect = tabRefs.current.get(tab)?.getBoundingClientRect()
                    return rect ? rect.left + rect.width / 2 : Number.POSITIVE_INFINITY
                  })
                pendingDragRef.current = { tab: key, pointerId: event.pointerId, startX: event.clientX, startY: event.clientY, active: false, centers }
                event.currentTarget.setPointerCapture(event.pointerId)
              }}
              onPointerMove={(event) => {
                const pending = pendingDragRef.current
                if (!pending || pending.tab !== key || pending.pointerId !== event.pointerId) return
                if (!pending.active) {
                  if (Math.hypot(event.clientX - pending.startX, event.clientY - pending.startY) < 6) return
                  pending.active = true
                }
                let dropIndex = 0
                while (dropIndex < pending.centers.length && event.clientX >= pending.centers[dropIndex]!) dropIndex += 1
                if (onPaneDrag?.(key, event.clientX, event.clientY, 'move')) dropIndex = -1
                const current = dragStateRef.current
                if (!current || current.dropIndex !== dropIndex) {
                  const next: TabDragState = {
                    tab: key,
                    x: event.clientX,
                    y: event.clientY,
                    dropIndex,
                    moved: true,
                  }
                  dragStateRef.current = next
                  setDrag(next)
                } else {
                  current.x = event.clientX
                  current.y = event.clientY
                  if (ghostRef.current) {
                    ghostRef.current.style.left = `${event.clientX}px`
                    ghostRef.current.style.top = `${event.clientY}px`
                  }
                }
              }}
              onPointerUp={(event) => {
                const pending = pendingDragRef.current
                if (!pending || pending.tab !== key || pending.pointerId !== event.pointerId) return
                pendingDragRef.current = null
                const current = dragStateRef.current
                dragStateRef.current = null
                setDrag(null)
                if (event.currentTarget.hasPointerCapture(event.pointerId)) {
                  event.currentTarget.releasePointerCapture(event.pointerId)
                }
                if (pending.active && current) {
                  suppressClickRef.current = key
                  const handled = onPaneDrag?.(key, event.clientX, event.clientY, 'drop')
                  if (!handled && current.dropIndex >= 0) commitTabDrag(current)
                }
              }}
              onPointerCancel={(event) => cancelTabDrag(event.pointerId)}
              onLostPointerCapture={(event) => cancelTabDrag(event.pointerId)}
              onClick={(event) => {
                const suppress = suppressClickRef.current === key && event.detail > 0
                suppressClickRef.current = null
                if (suppress) {
                  event.preventDefault()
                  return
                }
                onActiveTabChange(key)
              }}
              className={cn(
                'inline-flex min-w-0 shrink-0 items-center gap-1 whitespace-nowrap max-sm:h-10 rounded-t-[var(--radius-sm)] border-b-2 px-2 py-1.5 text-xs font-medium transition-colors sm:gap-1.5 sm:px-2.5 lg:text-[13px]',
                activeTab === key
                  ? 'border-primary text-primary'
                  : 'border-transparent text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                !phone && canReorder && 'touch-none select-none cursor-grab active:cursor-grabbing',
                dragging && 'opacity-35 ring-1 ring-primary/40 ring-dashed',
              )}
            >
              <Icon className="size-3.5 shrink-0" />
              {t(TAB_LABEL_KEY[key])}
            </button>
          </Fragment>
        )
      })}
      {dropAtEnd && (
        <span data-testid="instance-tab-drop-marker" aria-hidden className="mx-0.5 h-5 w-0.5 shrink-0 rounded-full bg-primary" />
      )}
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-0.5 sm:gap-1">
        {moreMenuTabs.length > 0 && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                type="button"
                variant="invisible"
                size="auto"
                aria-label={t('serverConsole.moreTabs', '更多页签')}
                title={t('serverConsole.moreTabs', '更多页签')}
                data-testid={secondary ? 'instance-side-more' : 'instance-tab-more'}
                className="flex h-7 items-center gap-0.5 max-sm:size-9 max-sm:justify-center rounded px-1.5 text-[11px] text-muted-foreground hover:bg-accent/60 hover:text-foreground sm:gap-1 sm:px-2"
              >
                <MoreHorizontal className="size-3.5" />
                {!phone && <>
                  {t('serverConsole.more', '更多')}
                  <span className="rounded bg-muted px-1 font-mono text-[10px]">{moreMenuTabs.length}</span>
                </>}
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-44 max-sm:w-[min(90vw,320px)] max-sm:grid max-sm:grid-cols-2">
              {moreMenuTabs.map((key) => {
                const Icon = TAB_ICON[key]
                return (
                  <DropdownMenuItem
                    key={key}
                    className={cn('max-sm:min-h-10', activeTab === key && 'bg-accent text-primary')}
                    data-testid={`instance-tab-more-${key}`}
                    onClick={() => onActiveTabChange(key)}
                  >
                    <Icon className="size-3.5" />
                    {t(TAB_LABEL_KEY[key])}
                  </DropdownMenuItem>
                )
              })}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        {actions}
        {onTabOrderChange && !secondary && (
          <InstanceTabSettingsPopover
            visibleTabs={allTabs}
            activeTab={activeTab}
            tabOrder={tabOrder}
            tabPreferenceMode={tabPreferenceMode}
            onFollowLastTab={onFollowLastTab}
            onFixDefaultTab={onFixDefaultTab}
            onTabOrderChange={onTabOrderChange}
          />
        )}
      </div>

      {/* 隐藏测量行：仅用于按真实字体与文案宽度计算动态收纳，不参与可访问树，也不计入滚动宽度。 */}
      <div aria-hidden className="invisible pointer-events-none fixed -left-[9999px] top-0 flex items-center gap-0.5 whitespace-nowrap">
        {orderedTabs.map((key) => {
          const Icon = TAB_ICON[key]
          return (
            <span
              key={key}
              ref={(el) => {
                if (el) measureRefs.current.set(key, el)
                else measureRefs.current.delete(key)
              }}
              className="inline-flex shrink-0 items-center gap-1.5 rounded-t-[var(--radius-sm)] border-b-2 border-transparent px-2.5 py-1.5 text-xs font-medium lg:text-[13px]"
            >
              <Icon className="size-3.5 shrink-0" />
              {t(TAB_LABEL_KEY[key])}
            </span>
          )
        })}
      </div>

      {drag?.moved && DragIcon && typeof document !== 'undefined' && createPortal(
        <div
          ref={ghostRef}
          data-testid="instance-tab-drag-ghost"
          style={{ left: drag.x, top: drag.y }}
          className="pointer-events-none fixed z-[500] flex -translate-x-1/2 -translate-y-1/2 items-center gap-1.5 rounded-md border bg-popover px-2 py-1 text-xs font-medium shadow-lg ring-2 ring-primary/20"
        >
          <DragIcon className="size-3.5 shrink-0 text-primary" aria-hidden />
          {t(TAB_LABEL_KEY[drag.tab])}
        </div>,
        document.body,
      )}
    </Card>
  )
}
