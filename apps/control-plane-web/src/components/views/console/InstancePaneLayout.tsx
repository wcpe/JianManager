import { useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Columns2, PanelLeftOpen, X } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { TAB_ICON, TAB_LABEL_KEY, type TabKey } from '@/lib/instances/instance-console-tabs'
import { InstanceTabBar, type InstanceTabBarProps } from './InstanceTabBar'

import { paneWidth, readLayout, rememberLayout } from '@/lib/instances/instance-layout'

// 等比网格扣除栏间距后再分配宽度，窄栏至少保留 35%。
const columns: Record<number, string> = {
  35: 'grid-cols-[minmax(0,35fr)_minmax(0,65fr)]',
  40: 'grid-cols-[minmax(0,40fr)_minmax(0,60fr)]',
  45: 'grid-cols-[minmax(0,45fr)_minmax(0,55fr)]',
  50: 'grid-cols-2',
  55: 'grid-cols-[minmax(0,55fr)_minmax(0,45fr)]',
  60: 'grid-cols-[minmax(0,60fr)_minmax(0,40fr)]',
  65: 'grid-cols-[minmax(0,65fr)_minmax(0,35fr)]',
}

export interface PaneControls {
  layoutId?: string
  sideTabs?: TabKey[]
  onMoveTab?: (direction: 'left' | 'right' | 'merge', tab?: TabKey) => void
}

type Props = InstanceTabBarProps & PaneControls & { children: ReactNode }
type Target = 'left' | 'right'

/** 页签内容始终是同一层的有键子项，换栏只改变网格位置，不重新连接终端或重建编辑器。 */
export function InstancePaneLayout({ children, layoutId, sideTabs = [], onMoveTab, ...bar }: Props) {
  const { t } = useTranslation()
  const frame = useRef<HTMLDivElement>(null)
  const [preview, setPreview] = useState<{ target: Target; over: boolean } | null>(null)
  const primaryTabs = bar.visibleTabs.filter(tab => !sideTabs.includes(tab))
  const secondary = sideTabs[0]
  const movable = primaryTabs.length > 1
  const [resize, setResize] = useState<{ id?: string; width: number }>()
  const width = resize && resize.id === layoutId ? resize.width : layoutId ? readLayout(layoutId).width : 50
  const adjust = (value: number) => {
    const next = paneWidth(value)
    if (next === width) return
    setResize({ id: layoutId, width: next })
    if (layoutId) rememberLayout(layoutId, { width: next })
  }
  const onPaneDrag: InstanceTabBarProps['onPaneDrag'] = (tab, x, y, phase) => {
    const root = frame.current
    if (!root || !onMoveTab || phase === 'cancel') {
      setPreview(null)
      return false
    }
    const rect = root.getBoundingClientRect()
    const target = sideTabs.includes(tab) ? 'left' : 'right'
    const inFrame = x >= rect.left && x <= rect.right && y >= rect.top && y <= rect.bottom
    const onStrip = y >= rect.top && y <= (root.firstElementChild?.getBoundingClientRect().bottom ?? rect.top)
    const over = inFrame && (target === 'right' ? x > rect.left + rect.width * width / 100 : x <= rect.left + rect.width * width / 100)
      && (target === 'left' || movable) && (!onStrip || !!secondary)
    if (phase === 'drop') {
      setPreview(null)
      if (over) onMoveTab(target, tab)
    } else if (target === 'left' || movable) {
      setPreview(prev => prev?.target === target && prev.over === over ? prev : { target, over })
    }
    // 只在原栏的页签条内排序。拖出工作区或在内容空白处释放时取消。
    return over || !inFrame || !onStrip
  }

  const splitAction = onMoveTab && movable ? (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button size="icon-sm" variant="invisible" className="size-7 text-muted-foreground"
          title={t('serverConsole.openRight')} aria-label={t('serverConsole.openRight')} data-testid="instance-split-menu">
          <Columns2 className="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="max-h-[60dvh] overflow-y-auto">
        {primaryTabs.map(tab => {
          const Icon = TAB_ICON[tab]
          return (
            <DropdownMenuItem key={tab} onSelect={() => onMoveTab('right', tab)}>
              <Icon className="size-4" />{t(TAB_LABEL_KEY[tab])}
            </DropdownMenuItem>
          )
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  ) : undefined

  // 合并时只改列数。保活面板从双列 grid 切换成 flex 时，Chromium 在收起指标后重绘可能崩溃。
  return (
    <div ref={frame} data-testid="instance-pane-layout" data-split={!!secondary}
      className={cn('relative grid min-h-0 min-w-0 flex-1 grid-rows-[auto_minmax(0,1fr)] gap-x-2 gap-y-1.5',
        secondary ? [columns[width], 'overflow-hidden'] : 'grid-cols-1')}>
      <InstanceTabBar {...bar} visibleTabs={primaryTabs} allTabs={bar.visibleTabs}
        actions={splitAction} onPaneDrag={onPaneDrag} />
      {secondary && (
        <InstanceTabBar {...bar} secondary visibleTabs={sideTabs} activeTab={secondary}
          allTabs={bar.visibleTabs} onPaneDrag={onPaneDrag}
          actions={<>
            <Button size="icon-sm" variant="invisible" className="size-7 text-muted-foreground"
              title={t('serverConsole.moveLeft')} aria-label={t('serverConsole.moveLeft')}
              onClick={() => onMoveTab?.('left', secondary)}>
              <PanelLeftOpen className="size-4" />
            </Button>
            <Button size="icon-sm" variant="invisible" className="size-7 text-muted-foreground"
              title={t('serverConsole.mergePanes')} aria-label={t('serverConsole.mergePanes')}
              onClick={() => onMoveTab?.('merge')}>
              <X className="size-4" />
            </Button>
          </>} />
      )}
      {children}
      {secondary && (
        <div role="separator" aria-orientation="vertical" aria-label={t('opsDetail.divider')}
          aria-valuemin={35} aria-valuemax={65} aria-valuenow={width} tabIndex={0}
          data-testid="instance-pane-divider" title={t('opsDetail.resize')}
          className="absolute inset-y-0 -right-2 z-20 col-start-1 col-end-2 flex w-2 touch-none cursor-col-resize items-center justify-center rounded hover:bg-primary/15 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary"
          onPointerDown={event => {
            if (event.button !== 0) return
            event.preventDefault()
            event.currentTarget.setPointerCapture(event.pointerId)
          }}
          onPointerMove={event => {
            if (!event.currentTarget.hasPointerCapture(event.pointerId)) return
            const rect = frame.current?.getBoundingClientRect()
            if (rect?.width) adjust((event.clientX - rect.left) * 100 / rect.width)
          }}
          onDoubleClick={() => adjust(50)}
          onKeyDown={event => {
            const steps: Record<string, number> = { ArrowLeft: width - 5, ArrowRight: width + 5, Home: 35, End: 65, Enter: 50 }
            if (steps[event.key] == null) return
            event.preventDefault()
            adjust(steps[event.key]!)
          }}>
          <span className="h-12 w-1 rounded-full bg-muted-foreground/45" />
        </div>
      )}
      {preview && (
        <div data-testid="instance-pane-drop" data-over={preview.over}
          className={cn('pointer-events-none absolute inset-y-0 z-30 flex items-center justify-center rounded-lg border-2 border-dashed transition-colors',
            secondary
              ? preview.target === 'right' ? 'inset-x-0 col-start-2 col-end-3' : 'inset-x-0 col-start-1 col-end-2'
              : 'left-1/2 right-0',
            preview.over ? 'border-primary bg-primary/15' : 'border-primary/45 bg-primary/5')}>
          <span className="flex items-center gap-2 rounded-md border bg-popover px-3 py-2 text-sm font-medium text-popover-foreground shadow-md">
            <Columns2 className="size-4 text-primary" />
            {t(preview.target === 'right' ? 'serverConsole.dropRight' : 'serverConsole.dropLeft')}
          </span>
        </div>
      )}
    </div>
  )
}
