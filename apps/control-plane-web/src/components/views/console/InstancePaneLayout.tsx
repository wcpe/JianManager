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

export interface PaneControls {
  sideTabs?: TabKey[]
  onMoveTab?: (direction: 'left' | 'right' | 'merge', tab?: TabKey) => void
}

type Props = InstanceTabBarProps & PaneControls & { children: ReactNode }
type Target = 'left' | 'right'

/** 页签内容始终是同一层的有键子项，换栏只改变网格位置，不重新连接终端或重建编辑器。 */
export function InstancePaneLayout({ children, sideTabs = [], onMoveTab, ...bar }: Props) {
  const { t } = useTranslation()
  const frame = useRef<HTMLDivElement>(null)
  const [preview, setPreview] = useState<{ target: Target; over: boolean } | null>(null)
  const primaryTabs = bar.visibleTabs.filter(tab => !sideTabs.includes(tab))
  const secondary = sideTabs[0]
  const movable = primaryTabs.length > 1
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
    const over = inFrame && (target === 'right' ? x > rect.left + rect.width / 2 : x <= rect.left + rect.width / 2)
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
        secondary ? 'grid-cols-2 overflow-hidden' : 'grid-cols-1')}>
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
      {preview && (
        <div data-testid="instance-pane-drop" data-over={preview.over}
          className={cn('pointer-events-none absolute inset-y-0 z-30 flex items-center justify-center rounded-lg border-2 border-dashed transition-colors',
            preview.target === 'right' ? 'left-1/2 right-0' : 'left-0 right-1/2',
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
