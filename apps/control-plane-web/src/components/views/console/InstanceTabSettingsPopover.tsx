import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { ChevronDown, ChevronUp, GripVertical, Settings2 } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@jianmanager/ui/components/popover'
import { TAB_ICON, TAB_LABEL_KEY, type TabKey } from '@/lib/instances/instance-console-tabs'
import type { InstanceTabPreferenceMode } from '@/lib/instances/instance-tab-preferences'

interface InstanceTabSettingsPopoverProps {
  /** 当前实例画像可见的页签全集。 */
  visibleTabs: TabKey[]
  /** 当前激活页签，用于「固定当前」入口。 */
  activeTab: TabKey
  /** 用户偏好中的完整页签顺序（可能包含当前实例不可见页签）。 */
  tabOrder: TabKey[]
  tabPreferenceMode: InstanceTabPreferenceMode
  onFollowLastTab?: () => void
  onFixDefaultTab?: (tab: TabKey) => void
  onTabOrderChange: (tabOrder: TabKey[]) => void
}

interface TabDragState {
  tab: TabKey
  startX: number
  startY: number
  x: number
  y: number
  dropIndex: number
  moved: boolean
}

/**
 * 页签设置：拖拽调整顺序，拖动时显示浮起预览与插入落点；
 * 「更多」由标签栏按实际宽度自动收纳，不再需要手工分区。
 */
export function InstanceTabSettingsPopover({
  visibleTabs,
  activeTab,
  tabOrder,
  tabPreferenceMode,
  onFollowLastTab,
  onFixDefaultTab,
  onTabOrderChange,
}: InstanceTabSettingsPopoverProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [drag, setDrag] = useState<TabDragState | null>(null)
  const dragRef = useRef<TabDragState | null>(null)
  const dragCentersRef = useRef<number[]>([])
  const ghostRef = useRef<HTMLDivElement>(null)
  const rowRefs = useRef(new Map<string, HTMLDivElement>())
  const panelRef = useRef<HTMLDivElement>(null)
  const removeDragListeners = useRef<(() => void) | null>(null)

  useEffect(() => () => {
    removeDragListeners.current?.()
    removeDragListeners.current = null
    dragRef.current = null
  }, [])

  const currentOrder = [
    ...tabOrder.filter((tab) => visibleTabs.includes(tab)),
    ...visibleTabs.filter((tab) => !tabOrder.includes(tab)),
  ]

  const computeDropCenters = (excludeTab: TabKey): number[] => (
    [...rowRefs.current.entries()]
      .filter(([key]) => key !== excludeTab)
      .map(([, element]) => element)
      .sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top)
      .map((element) => {
        const rect = element.getBoundingClientRect()
        return rect.top + rect.height / 2
      })
  )

  const dropIndexAt = (centers: number[], clientY: number): number => {
    let index = 0
    while (index < centers.length && clientY >= centers[index]!) index += 1
    return index
  }

  const commitDrag = (state: TabDragState) => {
    const visibleOrder = currentOrder.filter((tab) => tab !== state.tab)
    const insertAt = Math.max(0, Math.min(state.dropIndex, visibleOrder.length))
    visibleOrder.splice(insertAt, 0, state.tab)
    const hiddenOrder = tabOrder.filter((tab) => !visibleTabs.includes(tab))
    onTabOrderChange([...visibleOrder, ...hiddenOrder])
  }

  const stepTab = (tab: TabKey, step: number) => {
    const index = currentOrder.indexOf(tab)
    const target = index + step
    if (target < 0 || target >= currentOrder.length) return
    const next = [...currentOrder]
    next.splice(index, 1)
    next.splice(target, 0, tab)
    onTabOrderChange([...next, ...tabOrder.filter((key) => !visibleTabs.includes(key))])
  }
  const remainingOrder = drag ? currentOrder.filter((tab) => tab !== drag.tab) : currentOrder
  const dropBeforeTab = drag && drag.moved && drag.dropIndex < remainingOrder.length
    ? remainingOrder[drag.dropIndex]
    : null
  const dropAtEnd = drag && drag.moved && drag.dropIndex >= remainingOrder.length
  const updateDrag = (event: { clientX: number; clientY: number }, tab: TabKey) => {
    const current = dragRef.current
    if (!current || current.tab !== tab) return
    const moved = current.moved || Math.hypot(event.clientX - current.startX, event.clientY - current.startY) > 3
    const dropIndex = dropIndexAt(dragCentersRef.current, event.clientY)
    if (!current.moved && moved) {
      const next = { ...current, x: event.clientX, y: event.clientY, dropIndex, moved }
      dragRef.current = next
      setDrag(next)
      return
    }
    if (current.dropIndex !== dropIndex) {
      const next = { ...current, x: event.clientX, y: event.clientY, dropIndex, moved }
      dragRef.current = next
      setDrag(next)
      return
    }
    current.x = event.clientX
    current.y = event.clientY
    if (ghostRef.current) {
      ghostRef.current.style.left = `${event.clientX}px`
      ghostRef.current.style.top = `${event.clientY}px`
    }
  }

  const finishDrag = (commit: boolean) => {
    removeDragListeners.current?.()
    removeDragListeners.current = null
    const current = dragRef.current
    if (!current) return
    dragRef.current = null
    dragCentersRef.current = []
    if (commit && current.moved) commitDrag(current)
    setDrag(null)
  }

  const DragIcon = drag ? TAB_ICON[drag.tab] : null

  return (
    <Popover open={open} onOpenChange={(next) => {
      if (!next) finishDrag(false)
      setOpen(next)
    }}>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant="invisible"
          size="auto"
          aria-label={t('serverConsole.tabSettings', '页签设置')}
          title={t('serverConsole.tabSettings', '页签设置')}
          data-testid="instance-tab-settings"
          className="flex h-7 shrink-0 items-center gap-1 max-sm:size-9 max-sm:justify-center rounded px-2 text-[11px] text-muted-foreground hover:bg-accent/60 hover:text-foreground"
        >
          <Settings2 className="size-3.5" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        side="bottom"
        sideOffset={6}
        collisionPadding={12}
        className="max-h-[min(78vh,620px)] w-[min(300px,calc(100vw-24px))] overflow-y-auto p-0"
      >
        <div ref={panelRef}>
          <PopoverHeader className="border-b px-3 py-2.5 pr-8">
            <PopoverTitle className="text-sm">{t('serverConsole.tabSettings', '页签设置')}</PopoverTitle>
            <PopoverDescription className="text-[11px] leading-relaxed">
              {t('serverConsole.tabSettingsDesc', '拖动页签调整顺序；空间不足时靠后的页签会自动收纳到「更多」。')}
            </PopoverDescription>
          </PopoverHeader>
          <div className="p-1.5">
            {currentOrder.map((tab, index) => {
              const Icon = TAB_ICON[tab]
              const label = t(TAB_LABEL_KEY[tab])
              const dragging = drag?.tab === tab
              return (
                <div key={tab}>
                  {dropBeforeTab === tab && (
                    <div data-testid="instance-tab-setting-drop-line" className="mx-1 my-0.5 h-0.5 rounded-full bg-primary" />
                  )}
                  <div
                    ref={(element) => {
                      if (element) rowRefs.current.set(tab, element)
                      else rowRefs.current.delete(tab)
                    }}
                    data-index={index}
                    data-testid={`instance-tab-setting-row-${tab}`}
                    onPointerDown={(event) => {
                      if (event.button !== 0 || dragRef.current || (event.target as Element).closest('button')) return
                      if (window.innerWidth < 640 && event.pointerType === 'touch' && !(event.target as Element).closest('[data-grip]')) return
                      const { pointerId } = event
                      event.preventDefault()
                      const centers = computeDropCenters(tab)
                      dragCentersRef.current = centers
                      const next = {
                        tab,
                        startX: event.clientX,
                        startY: event.clientY,
                        x: event.clientX,
                        y: event.clientY,
                        dropIndex: dropIndexAt(centers, event.clientY),
                        moved: false,
                      }
                      dragRef.current = next
                      setDrag(next)
                      const onMove = (ev: PointerEvent) => {
                        if (ev.pointerId === pointerId) updateDrag(ev, tab)
                      }
                      const onEnd = (ev: PointerEvent) => {
                        if (ev.pointerId === pointerId) finishDrag(ev.type === 'pointerup')
                      }
                      const onBlur = () => finishDrag(false)
                      removeDragListeners.current = () => {
                        window.removeEventListener('pointermove', onMove)
                        window.removeEventListener('pointerup', onEnd)
                        window.removeEventListener('pointercancel', onEnd)
                        window.removeEventListener('blur', onBlur)
                      }
                      window.addEventListener('pointermove', onMove)
                      window.addEventListener('pointerup', onEnd)
                      window.addEventListener('pointercancel', onEnd)
                      window.addEventListener('blur', onBlur)
                    }}
                    className={cn(
                      'flex cursor-grab touch-pan-y select-none sm:touch-none items-center gap-1.5 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent/60',
                      dragging && drag?.moved && 'border border-dashed border-primary/40 bg-primary/5 opacity-35',
                      dragging && !drag?.moved && 'bg-accent/60',
                    )}
                  >
                    <span data-grip className="inline-flex size-6 shrink-0 touch-none items-center justify-center">
                      <GripVertical className="size-3.5 text-muted-foreground" aria-hidden />
                    </span>
                    <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
                    <span className="min-w-0 flex-1 truncate">{label}</span>
                    {tab === activeTab && (
                      <span className="shrink-0 rounded bg-primary/10 px-1 text-[10px] text-primary">
                        {t('serverConsole.tabCurrent', '当前')}
                      </span>
                    )}
                    <Button variant="ghost" size="icon-sm" disabled={index === 0}
                      aria-label={t('instanceOps.moveTabUp', { name: label })} onClick={() => stepTab(tab, -1)}>
                      <ChevronUp className="size-4" />
                    </Button>
                    <Button variant="ghost" size="icon-sm" disabled={index === currentOrder.length - 1}
                      aria-label={t('instanceOps.moveTabDown', { name: label })} onClick={() => stepTab(tab, 1)}>
                      <ChevronDown className="size-4" />
                    </Button>
                  </div>
                </div>
              )
            })}
            {dropAtEnd && (
              <div data-testid="instance-tab-setting-drop-line" className="mx-1 my-0.5 h-0.5 rounded-full bg-primary" />
            )}
          </div>
          {(onFollowLastTab || onFixDefaultTab) && (
            <div className="border-t px-3 py-2.5">
              <div className="mb-1.5 flex items-center justify-between gap-2">
                <div>
                  <p className="text-xs font-medium">{t('serverConsole.tabDefaultEntry', '默认入口')}</p>
                  <p className="text-[10px] text-muted-foreground">
                    {t('serverConsole.tabDefaultEntryDesc', '决定打开实例时落在哪个页签')}
                  </p>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {onFollowLastTab && (
                  <Button
                    type="button"
                    size="xs"
                    variant={tabPreferenceMode === 'follow-last' ? 'default' : 'outline'}
                    aria-pressed={tabPreferenceMode === 'follow-last'}
                    data-testid="instance-tab-default-follow"
                    onClick={onFollowLastTab}
                  >
                    {t('serverConsole.followLastTab', '跟随上次手动选择')}
                  </Button>
                )}
                {onFixDefaultTab && (
                  <Button
                    type="button"
                    size="xs"
                    variant={tabPreferenceMode === 'fixed' ? 'default' : 'outline'}
                    aria-pressed={tabPreferenceMode === 'fixed'}
                    data-testid="instance-tab-default-fixed"
                    onClick={() => onFixDefaultTab(activeTab)}
                  >
                    {t('serverConsole.fixCurrentTab', '固定当前页签：{{tab}}', { tab: t(TAB_LABEL_KEY[activeTab]) })}
                  </Button>
                )}
              </div>
            </div>
          )}
        </div>
      </PopoverContent>
      {drag?.moved && DragIcon && typeof document !== 'undefined' && createPortal(
        <div
          ref={ghostRef}
          data-testid="instance-tab-setting-drag-ghost"
          style={{ left: drag.x, top: drag.y }}
          className="pointer-events-none fixed z-[500] flex -translate-x-1/2 -translate-y-1/2 items-center gap-1.5 rounded-md border bg-popover px-2 py-1 text-xs font-medium shadow-lg ring-2 ring-primary/20"
        >
          <GripVertical className="size-3 shrink-0 text-muted-foreground/50" aria-hidden />
          <DragIcon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          {t(TAB_LABEL_KEY[drag.tab])}
        </div>,
        document.body,
      )}
    </Popover>
  )
}
