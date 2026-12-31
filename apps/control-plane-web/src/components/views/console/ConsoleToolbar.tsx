/* eslint-disable react-refresh/only-export-components -- 视图与随其导出的工具栏元数据/纯助手同文件（沿用原组织方式），非组件导出按仓库约定在此豁免 */
/**
 * ConsoleToolbar：终端工具栏按钮、Tooltip、拖拽预览与“更多”动作菜单。
 *
 * - 工具栏项按布局偏好渲染（图标 / 图标+文字，左/右对齐）；
 * - 最右侧“更多”菜单列出已收纳项：点击直接执行/展开子菜单，拖动手柄可排序，并显示浮起拖拽项；
 * - 工具栏设置卡片（侧栏）复用同一份布局编辑器与拖拽预览。
 */
import {
  useCallback,
  useRef,
  useState,
  type ComponentProps,
  type PointerEvent as ReactPointerEvent,
  type ReactElement,
} from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import {
  Check,
  CircleCheck,
  CircleX,
  Clock,
  Copy,
  Eye,
  EyeOff,
  GripVertical,
  History,
  Languages,
  ListFilter,
  Maximize2,
  Minimize2,
  Monitor,
  MoreHorizontal,
  PanelRight,
  Palette,
  RotateCcw,
  RotateCw,
  Search,
  Type,
  WrapText,
} from 'lucide-react'
import type { LucideIcon } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import { Tooltip, TooltipContent, TooltipTrigger } from '@jianmanager/ui/components/tooltip'
import {
  CONSOLE_TOOLBAR_ITEMS,
  moveConsoleToolbarItem,
  resetConsoleToolbarLayout,
  toggleConsoleToolbarItem,
  toggleConsoleToolbarItemDisplayMode,
  useConsoleToolbarLayout,
  type ConsoleToolbarItemId,
  type ConsoleToolbarZone,
} from '@/lib/console/console-toolbar'
import { TERMINAL_THEMES, type TerminalThemeId } from '@/lib/console/terminal-themes'

/** 工具栏项的菜单图标与文案键（与 toolbar 实际按钮使用的图标保持一致）。 */
export const CONSOLE_TOOLBAR_ITEM_META: Record<ConsoleToolbarItemId, { icon: LucideIcon; labelKey: string }> = {
  filters: { icon: ListFilter, labelKey: 'instanceDetail.consoleFilterLabel' },
  search: { icon: Search, labelKey: 'instanceDetail.terminalSearchOpen' },
  backtrack: { icon: Clock, labelKey: 'instanceDetail.consoleBacktrackMenu' },
  tools: { icon: PanelRight, labelKey: 'instanceDetail.consoleToolbarSidebar' },
  copy: { icon: Copy, labelKey: 'instanceDetail.consoleCopyMenu' },
  wrap: { icon: WrapText, labelKey: 'instanceDetail.consoleWrapToggle' },
  history: { icon: History, labelKey: 'instanceDetail.terminalHistoryTitle' },
  reconnect: { icon: RotateCcw, labelKey: 'instanceDetail.terminalReconnect' },
  redecode: { icon: Languages, labelKey: 'instanceDetail.terminalRedecode' },
  theme: { icon: Palette, labelKey: 'instanceDetail.terminalTheme' },
  fontSize: { icon: Type, labelKey: 'instanceDetail.consoleToolbarFontSize' },
  fullscreen: { icon: Maximize2, labelKey: 'instanceDetail.terminalFullscreen' },
  immersive: { icon: Monitor, labelKey: 'instanceDetail.consoleImmersiveEnter' },
}

/** 工具栏按钮的统一外观（纯图标 / 图标+文字由布局偏好切换）。 */
export function consoleToolbarButtonClass(showText: boolean, active = false, className?: string): string {
  return cn(
    'inline-flex shrink-0 items-center justify-center transition-colors',
    showText
      ? 'h-8 w-auto gap-1 rounded-md px-1.5 text-[11px] sm:h-7'
      : 'size-8 rounded-md p-0 sm:size-7',
    'text-[var(--terminal-muted)] hover:bg-[var(--terminal-active)] hover:text-[var(--terminal-fg-strong)]',
    active && 'bg-[var(--terminal-active)] text-[var(--terminal-fg-strong)]',
    className,
  )
}

/** 快速 Tooltip：组合任意可转发 ref 的触发器（Button / DropdownMenuTrigger）。 */
export function ConsoleTooltip({ label, children }: { label: string; children: ReactElement }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent
        side="bottom"
        sideOffset={6}
        className="z-[500] max-w-[min(18rem,calc(100vw-16px))] px-2 py-1 text-[11px] leading-snug"
      >
        {label}
      </TooltipContent>
    </Tooltip>
  )
}

export interface ConsoleToolbarButtonProps
  extends Omit<ComponentProps<typeof Button>, 'type' | 'size' | 'variant'> {
  /** Tooltip 与 aria-label。 */
  label: string
  /** 图标+文字模式下的按钮文字；缺省同 label。 */
  text?: string
  /** 图标+文字模式（来自工具栏显示设置）。 */
  showText?: boolean
  /** 开关态/当前选中态。 */
  active?: boolean
  icon: ReactElement
}

/** 标准工具栏按钮：纯图标或图标+文字，统一带快速 Tooltip。 */
export function ConsoleToolbarButton({
  label,
  text,
  showText = false,
  active = false,
  icon,
  className,
  ...props
}: ConsoleToolbarButtonProps) {
  return (
    <ConsoleTooltip label={label}>
      <Button
        type="button"
        size="auto"
        variant="ghost"
        aria-label={label}
        className={consoleToolbarButtonClass(showText, active, className)}
        {...props}
      >
        {icon}
        {showText && <span className="whitespace-nowrap">{text ?? label}</span>}
      </Button>
    </ConsoleTooltip>
  )
}

function itemLabel(id: ConsoleToolbarItemId, t: (key: string) => string): string {
  return t(CONSOLE_TOOLBAR_ITEM_META[id].labelKey)
}

/** 拖拽中跟随指针浮起的预览项（证明正在拖动哪一项）。 */
export function ConsoleToolbarDragPreview({
  id,
  x,
  y,
}: {
  id: ConsoleToolbarItemId
  x: number
  y: number
}) {
  const { t } = useTranslation()
  const Icon = CONSOLE_TOOLBAR_ITEM_META[id].icon
  return createPortal(
    <div
      data-testid="console-toolbar-drag-preview"
      style={{ left: x, top: y }}
      className="pointer-events-none fixed z-[600] flex -translate-x-1/2 -translate-y-1/2 items-center gap-2 rounded-md border bg-popover px-2.5 py-1.5 text-xs text-popover-foreground shadow-lg"
    >
      <GripVertical className="size-3.5 text-muted-foreground" aria-hidden="true" />
      <Icon className="size-3.5 text-muted-foreground" aria-hidden="true" />
      <span className="max-w-40 truncate">{itemLabel(id, t)}</span>
    </div>,
    document.body,
  )
}

interface LayoutDrag {
  id: ConsoleToolbarItemId
  zone: ConsoleToolbarZone
  index: number
  x: number
  y: number
}

/** 工具栏布局编辑器（侧栏「工具栏」卡片使用）：双区拖拽排序 + 显示/收纳切换 + 预览。 */
export function ConsoleToolbarLayoutEditor() {
  const { t } = useTranslation()
  const layout = useConsoleToolbarLayout()
  const [drag, setDrag] = useState<LayoutDrag | null>(null)
  const dragRef = useRef<LayoutDrag | null>(null)
  const rootRef = useRef<HTMLDivElement | null>(null)

  const updateDrag = (next: LayoutDrag | null) => {
    dragRef.current = next
    setDrag(next)
  }

  const resolveDrop = useCallback((zone: ConsoleToolbarZone, clientY: number, excludeId: ConsoleToolbarItemId): number => {
    const root = rootRef.current
    if (!root) return 0
    const rows = [...root.querySelectorAll<HTMLElement>(`[data-layout-zone="${zone}"] [data-toolbar-row-id]`)]
      .filter((element) => element.dataset.toolbarRowId !== excludeId)
      .map((element) => ({ rect: element.getBoundingClientRect() }))
      .sort((a, b) => a.rect.top - b.rect.top)
    for (let index = 0; index < rows.length; index += 1) {
      const rect = rows[index]!.rect
      if (clientY < rect.top + rect.height / 2) return index
    }
    return rows.length
  }, [])

  const handlePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    const current = dragRef.current
    const root = rootRef.current
    if (!current || !root) return
    const bounds = root.getBoundingClientRect()
    const clientY = Math.max(bounds.top + 1, Math.min(event.clientY, Math.max(bounds.top + 1, bounds.bottom - 1)))
    const shownRect = root.querySelector<HTMLElement>('[data-layout-zone="shown"]')?.getBoundingClientRect()
    const stowedRect = root.querySelector<HTMLElement>('[data-layout-zone="stowed"]')?.getBoundingClientRect()
    let zone: ConsoleToolbarZone = current.zone
    if (shownRect && stowedRect) {
      zone = clientY < (shownRect.bottom + stowedRect.top) / 2 ? 'shown' : 'stowed'
    }
    const index = resolveDrop(zone, event.clientY, current.id)
    updateDrag({ ...current, zone, index, x: event.clientX, y: event.clientY })
  }

  const finishDrag = () => {
    const current = dragRef.current
    if (current) moveConsoleToolbarItem(current.id, current.zone, current.index)
    updateDrag(null)
  }

  const renderRow = (id: ConsoleToolbarItemId, zone: ConsoleToolbarZone) => {
    const Icon = CONSOLE_TOOLBAR_ITEM_META[id].icon
    const label = itemLabel(id, t)
    const dragging = drag?.id === id
    const actionLabel = zone === 'shown' ? t('instanceDetail.consoleToolbarHide') : t('instanceDetail.consoleToolbarShow')
    const itemMode = layout.itemDisplayModes[id] ?? layout.displayMode
    const styleLabel = itemMode === 'icon-text'
      ? t('instanceDetail.consoleToolbarSwitchToIcon')
      : t('instanceDetail.consoleToolbarSwitchToIconText')
    const index = zone === 'shown' ? layout.shown.indexOf(id) : layout.stowed.indexOf(id)
    return (
      <div
        key={id}
        data-toolbar-row-id={id}
        data-index={index}
        data-testid={`console-toolbar-row-${zone}-${id}`}
        className={cn(
          'flex items-center gap-1.5 rounded-md px-1.5 py-1 text-xs transition-colors hover:bg-accent/60',
          dragging && 'border border-dashed border-primary/40 bg-primary/5 opacity-40',
        )}
      >
        <span
          data-testid={`console-toolbar-grip-${zone}-${id}`}
          aria-hidden="true"
          onPointerDown={(event) => {
            if (event.button !== 0) return
            event.preventDefault()
            event.currentTarget.setPointerCapture?.(event.pointerId)
            updateDrag({ id, zone, index, x: event.clientX, y: event.clientY })
          }}
          className="flex size-5 shrink-0 cursor-grab touch-none items-center justify-center rounded text-muted-foreground/50 hover:bg-accent hover:text-muted-foreground active:cursor-grabbing"
        >
          <GripVertical className="size-3.5" />
        </span>
        <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate">{label}</span>
        <ConsoleTooltip label={styleLabel}>
          <Button
            type="button"
            variant="invisible"
            size="auto"
            aria-label={styleLabel}
            data-testid={`console-toolbar-style-${zone}-${id}`}
            onClick={() => toggleConsoleToolbarItemDisplayMode(id)}
            className={cn(
              'h-5 shrink-0 rounded border px-1 text-[10px] font-normal transition-colors',
              itemMode === 'icon-text'
                ? 'border-primary/50 bg-primary/10 text-primary'
                : 'border-border text-muted-foreground hover:bg-accent hover:text-foreground',
            )}
          >
            {itemMode === 'icon-text'
              ? t('instanceDetail.consoleToolbarItemStyleIconText')
              : t('instanceDetail.consoleToolbarItemStyleIcon')}
          </Button>
        </ConsoleTooltip>
        <ConsoleTooltip label={actionLabel}>
          <Button
            type="button"
            variant="invisible"
            size="icon"
            aria-label={actionLabel}
            data-testid={`console-toolbar-toggle-${zone}-${id}`}
            onClick={() => toggleConsoleToolbarItem(id)}
            className="size-5 shrink-0 rounded text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            {zone === 'shown' ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
          </Button>
        </ConsoleTooltip>
      </div>
    )
  }

  const renderZone = (zone: ConsoleToolbarZone, title: string, ids: ConsoleToolbarItemId[]) => (
    <div
      data-layout-zone={zone}
      data-slot={`console-toolbar-layout-zone-${zone}`}
      className={cn('rounded-md', drag?.zone === zone && 'bg-accent/30')}
    >
      <div className="px-2 py-1.5 text-[11px] font-medium text-muted-foreground">{title}</div>
      {ids.length === 0 ? (
        <div className="px-2 pb-1.5 text-[11px] text-muted-foreground/60">
          {zone === 'shown' ? t('instanceDetail.consoleToolbarEmptyShown') : t('instanceDetail.consoleToolbarEmptyStowed')}
        </div>
      ) : ids.map((id) => renderRow(id, zone))}
    </div>
  )

  return (
    <div
      ref={rootRef}
      data-testid="console-toolbar-layout-editor"
      onPointerMove={handlePointerMove}
      onPointerUp={finishDrag}
      onPointerCancel={() => updateDrag(null)}
    >
      {renderZone('shown', t('instanceDetail.consoleToolbarShown'), layout.shown)}
      <div className="mx-2 my-1 h-px bg-border" role="separator" />
      {renderZone('stowed', t('instanceDetail.consoleToolbarStowed'), layout.stowed)}
      <div className="border-t border-border/60 px-2 pt-1.5 text-[10px] leading-4 text-muted-foreground/60">
        {t('instanceDetail.consoleToolbarDragHint')}
      </div>
      <Button
        type="button"
        variant="ghost"
        size="sm"
        onClick={() => resetConsoleToolbarLayout()}
        className="mt-0.5 h-7 w-full justify-start gap-1.5 px-2 text-[11px] font-normal text-muted-foreground"
      >
        <RotateCw className="size-3" />
        {t('instanceDetail.consoleToolbarReset')}
      </Button>
      {drag && <ConsoleToolbarDragPreview id={drag.id} x={drag.x} y={drag.y} />}
    </div>
  )
}

export interface ConsoleToolbarMoreActions {
  mobileMore?: ConsoleToolbarItemId[]
  levelFilter?: 'all' | 'warn' | 'error'
  onLevelFilterChange?: (value: 'all' | 'warn' | 'error') => void
  wrapText?: boolean
  onWrapToggle?: () => void
  searchVisible?: boolean
  onSearchToggle?: () => void
  onReconnect?: () => void
  onRedecode?: (encoding: 'gbk' | 'utf8') => void
  themeId?: TerminalThemeId
  onThemeChange?: (id: TerminalThemeId) => void
  fontSize?: number
  onFontSizeChange?: (size: number) => void
  fullscreen?: boolean
  onFullscreenChange?: (next: boolean) => void
  onEnterImmersive?: () => void
  onOpenHistory?: () => void
  onOpenTools?: () => void
  onOpenToolbarSettings?: () => void
  onCopyViewport?: () => void
  onCopyBuffer?: () => void
  onCopyErrors?: () => void
  onSaveLog?: () => void
  onJumpStartup?: () => void
  onJumpTime?: () => void
  jumpDisabled?: boolean
  memoryCount?: number
  databaseCount?: number
  oldestTime?: string | null
}

interface MoreDrag {
  id: ConsoleToolbarItemId
  index: number
  x: number
  y: number
}

/** 右侧「更多」菜单：收纳项可直接点击执行/展开子菜单，也可拖拽排序并显示浮起预览。 */
export function ConsoleToolbarMoreMenu(actions: ConsoleToolbarMoreActions) {
  const { t } = useTranslation()
  const layout = useConsoleToolbarLayout()
  const showText = !actions.mobileMore && layout.displayMode === 'icon-text'
  const [open, setOpen] = useState(false)
  const [drag, setDrag] = useState<MoreDrag | null>(null)
  const dragRef = useRef<MoreDrag | null>(null)
  const menuRef = useRef<HTMLDivElement | null>(null)

  const updateDrag = (next: MoreDrag | null) => {
    dragRef.current = next
    setDrag(next)
  }

  const resolveDrop = useCallback((clientY: number, excludeId: ConsoleToolbarItemId): number => {
    const root = menuRef.current
    if (!root) return 0
    const rows = [...root.querySelectorAll<HTMLElement>('[data-more-row-id]')]
      .filter((element) => element.dataset.moreRowId !== excludeId)
      .map((element) => ({ rect: element.getBoundingClientRect() }))
      .sort((a, b) => a.rect.top - b.rect.top)
    for (let index = 0; index < rows.length; index += 1) {
      const rect = rows[index]!.rect
      if (clientY < rect.top + rect.height / 2) return index
    }
    return rows.length
  }, [])

  const handlePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    const current = dragRef.current
    if (!current) return
    const index = resolveDrop(event.clientY, current.id)
    updateDrag({ ...current, index, x: event.clientX, y: event.clientY })
  }

  const finishDrag = () => {
    const current = dragRef.current
    if (current) moveConsoleToolbarItem(current.id, 'stowed', current.index)
    updateDrag(null)
  }

  const stowed = actions.mobileMore ?? layout.stowed
  const submenuTriggerClass =
    'flex-1 gap-2 rounded-sm px-1.5 py-1 text-xs font-normal focus:bg-accent focus:text-accent-foreground'
  const itemClass = 'flex-1 gap-2 rounded-sm px-1.5 py-1 text-xs font-normal'
  const rowClass = (id: ConsoleToolbarItemId) =>
    cn(
      'flex items-center gap-1 rounded-sm transition-colors hover:bg-accent/60',
      drag?.id === id && 'border border-dashed border-primary/40 bg-primary/5 opacity-50',
    )

  const renderSubmenu = (id: ConsoleToolbarItemId, label: string, Icon: LucideIcon, disabled: boolean) => (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger disabled={disabled} className={submenuTriggerClass}>
        <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate">{label}</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="min-w-44">
        {id === 'filters' && (
          <>
            {(['all', 'warn', 'error'] as const).map((level) => (
              <DropdownMenuItem
                key={level}
                data-testid={`console-toolbar-more-filter-${level}`}
                onSelect={() => actions.onLevelFilterChange?.(level)}
                className="gap-2 text-xs"
              >
                <span className="flex-1">
                  {t(
                    level === 'all'
                      ? 'instanceDetail.consoleFilterAll'
                      : level === 'warn'
                        ? 'instanceDetail.consoleFilterWarn'
                        : 'instanceDetail.consoleFilterError',
                  )}
                </span>
                {actions.levelFilter === level && <Check className="size-3.5" />}
              </DropdownMenuItem>
            ))}
          </>
        )}
        {id === 'backtrack' && (
          <>
            <div className="px-2 py-1 text-[11px] leading-relaxed text-muted-foreground">
              <div>
                {t('instanceDetail.consoleBacktrackLayers', {
                  memory: actions.memoryCount ?? 0,
                  database: actions.databaseCount ?? 0,
                })}
              </div>
              {actions.oldestTime && (
                <div>
                  {t('instanceDetail.consoleBacktrackOldest', {
                    time: new Date(actions.oldestTime).toLocaleString(),
                  })}
                </div>
              )}
              <div className="text-[10px] opacity-70">{t('instanceDetail.consoleBacktrackHint')}</div>
            </div>
            <DropdownMenuItem
              disabled={actions.jumpDisabled || !actions.onJumpStartup}
              onSelect={() => actions.onJumpStartup?.()}
              className="text-xs"
            >
              {t('instanceDetail.consoleJumpToStartup')}
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={actions.jumpDisabled || !actions.onJumpTime}
              onSelect={() => actions.onJumpTime?.()}
              className="text-xs"
            >
              {t('instanceDetail.consoleJumpToTime')}
            </DropdownMenuItem>
          </>
        )}
        {id === 'copy' && (
          <>
            <DropdownMenuItem disabled={!actions.onCopyViewport} onSelect={() => actions.onCopyViewport?.()} className="text-xs">
              {t('instanceDetail.consoleCopyViewport')}
            </DropdownMenuItem>
            <DropdownMenuItem disabled={!actions.onCopyBuffer} onSelect={() => actions.onCopyBuffer?.()} className="text-xs">
              {t('instanceDetail.consoleCopyBuffer')}
            </DropdownMenuItem>
            <DropdownMenuItem disabled={!actions.onCopyErrors} onSelect={() => actions.onCopyErrors?.()} className="text-xs">
              {t('instanceDetail.consoleCopyErrors')}
            </DropdownMenuItem>
            <DropdownMenuItem disabled={!actions.onSaveLog} onSelect={() => actions.onSaveLog?.()} className="text-xs">
              {t('instanceDetail.consoleSaveLog')}
            </DropdownMenuItem>
          </>
        )}
        {id === 'redecode' && (
          <>
            <DropdownMenuItem
              data-testid="console-toolbar-more-redecode-gbk"
              disabled={!actions.onRedecode}
              onSelect={() => actions.onRedecode?.('gbk')}
              className="text-xs"
            >
              {t('instanceDetail.terminalRedecodeGbk')}
            </DropdownMenuItem>
            <DropdownMenuItem
              data-testid="console-toolbar-more-redecode-utf8"
              disabled={!actions.onRedecode}
              onSelect={() => actions.onRedecode?.('utf8')}
              className="text-xs"
            >
              {t('instanceDetail.terminalRedecodeUtf8')}
            </DropdownMenuItem>
          </>
        )}
        {id === 'theme' &&
          TERMINAL_THEMES.map((theme) => (
            <DropdownMenuItem
              key={theme.id}
              data-testid={`console-toolbar-more-theme-${theme.id}`}
              disabled={!actions.onThemeChange}
              onSelect={() => actions.onThemeChange?.(theme.id)}
              className="gap-2 text-xs"
            >
              <span className="inline-flex shrink-0 overflow-hidden rounded border border-border">
                {theme.swatches.map((color) => (
                  <span key={color} className="size-2.5" style={{ backgroundColor: color }} />
                ))}
              </span>
              <span className="flex-1 truncate">{t(theme.labelKey)}</span>
              {actions.themeId === theme.id && <Check className="size-3.5 shrink-0" />}
            </DropdownMenuItem>
          ))}
        {id === 'fontSize' && (
          <>
            <div className="px-2 py-1 font-mono text-[11px] text-muted-foreground">{actions.fontSize ?? 14}px</div>
            <DropdownMenuItem
              disabled={!actions.onFontSizeChange}
              onSelect={() => actions.onFontSizeChange?.(Math.max(11, (actions.fontSize ?? 14) - 1))}
              className="text-xs"
            >
              {t('instanceDetail.terminalFontDown')}
            </DropdownMenuItem>
            <DropdownMenuItem
              disabled={!actions.onFontSizeChange}
              onSelect={() => actions.onFontSizeChange?.(Math.min(20, (actions.fontSize ?? 14) + 1))}
              className="text-xs"
            >
              {t('instanceDetail.terminalFontUp')}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  )

  const renderRow = (id: ConsoleToolbarItemId) => {
    const meta = CONSOLE_TOOLBAR_ITEM_META[id]
    const label = id === 'fullscreen'
      ? actions.fullscreen
        ? t('instanceDetail.terminalExitFullscreen')
        : t('instanceDetail.terminalFullscreen')
      : id === 'wrap'
        ? `${t('instanceDetail.consoleWrapToggle')}：${actions.wrapText ? t('instanceDetail.consoleWrapOn') : t('instanceDetail.consoleWrapOff')}`
        : itemLabel(id, t)
    const Icon = id === 'fullscreen' && actions.fullscreen ? Minimize2 : meta.icon
    const icon = id === 'wrap' ? (
      <span className="relative inline-flex size-4 items-center justify-center">
        <WrapText className={actions.wrapText ? 'size-3.5 text-emerald-500' : 'size-3.5 text-muted-foreground'} />
        {actions.wrapText ? (
          <CircleCheck className="absolute -right-1 -top-1 size-2.5 fill-background text-emerald-500" />
        ) : (
          <CircleX className="absolute -right-1 -top-1 size-2.5 fill-background text-muted-foreground" />
        )}
      </span>
    ) : <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
    const index = stowed.indexOf(id)
    const hasSubmenu = ['filters', 'backtrack', 'copy', 'redecode', 'theme', 'fontSize'].includes(id)

    const directAction = (): (() => void) | undefined => {
      switch (id) {
        case 'wrap':
          return actions.onWrapToggle
        case 'history':
          return actions.onOpenHistory
        case 'tools':
          return actions.onOpenTools
        case 'search':
          return actions.onSearchToggle
        case 'reconnect':
          return actions.onReconnect
        case 'fullscreen':
          return actions.onFullscreenChange ? () => actions.onFullscreenChange?.(!actions.fullscreen) : undefined
        case 'immersive':
          return actions.onEnterImmersive
        default:
          return undefined
      }
    }

    return (
      <div
        key={id}
        data-more-row-id={id}
        data-testid={`console-toolbar-more-row-${id}`}
        className={rowClass(id)}
      >
        {!actions.mobileMore && <span
          data-testid={`console-toolbar-more-grip-${id}`}
          aria-hidden="true"
          onPointerDown={(event) => {
            if (event.button !== 0) return
            event.preventDefault()
            event.stopPropagation()
            event.currentTarget.setPointerCapture?.(event.pointerId)
            updateDrag({ id, index, x: event.clientX, y: event.clientY })
          }}
          className="flex size-5 shrink-0 cursor-grab touch-none items-center justify-center rounded text-muted-foreground/50 hover:bg-accent hover:text-muted-foreground active:cursor-grabbing"
        >
          <GripVertical className="size-3.5" />
        </span>}
        {hasSubmenu ? (
          renderSubmenu(id, label, Icon, false)
        ) : (
          <DropdownMenuItem
            disabled={!directAction()}
            onSelect={() => directAction()?.()}
            className={itemClass}
          >
            {icon}
            <span className="min-w-0 flex-1 truncate">{label}</span>
          </DropdownMenuItem>
        )}
      </div>
    )
  }

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <ConsoleTooltip label={t('instanceDetail.consoleToolbarMoreTip')}>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            size="auto"
            variant="ghost"
            aria-label={t('instanceDetail.consoleToolbarMore')}
            data-testid="console-toolbar-more"
            className={consoleToolbarButtonClass(showText)}
          >
            <MoreHorizontal className="size-4" />
            {showText && <span className="whitespace-nowrap">{t('instanceDetail.consoleToolbarMore')}</span>}
          </Button>
        </DropdownMenuTrigger>
      </ConsoleTooltip>
      <DropdownMenuContent align="end" side="bottom" sideOffset={6} className="w-[min(17rem,calc(100vw-16px))] p-0">
        <div
          ref={menuRef}
          onPointerMove={handlePointerMove}
          onPointerUp={finishDrag}
          onPointerCancel={() => updateDrag(null)}
          className="max-h-[min(70dvh,460px)] overflow-y-auto p-1"
        >
          {stowed.length === 0 ? (
            <div className="px-2 py-2 text-[11px] text-muted-foreground/70">
              {t('instanceDetail.consoleToolbarEmptyStowed')}
            </div>
          ) : (
            stowed.map(renderRow)
          )}
          <div className="mx-2 my-1 h-px bg-border" role="separator" />
          <DropdownMenuItem
            data-testid="console-toolbar-open-settings"
            disabled={!actions.onOpenToolbarSettings}
            onSelect={() => actions.onOpenToolbarSettings?.()}
            className="gap-2 text-xs"
          >
            <PanelRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
            {t('instanceDetail.consoleToolbarSettings')}
          </DropdownMenuItem>
          {!actions.mobileMore && (
            <div className="px-2 pt-1 text-[10px] leading-4 text-muted-foreground/60">
              {t('instanceDetail.consoleToolbarMoreHint')}
            </div>
          )}
        </div>
      </DropdownMenuContent>
      {drag && <ConsoleToolbarDragPreview id={drag.id} x={drag.x} y={drag.y} />}
    </DropdownMenu>
  )
}

/** 供外部检查布局菜单是否覆盖了全部工具栏项（测试/调试）。 */
export function consoleToolbarItemIds(): readonly ConsoleToolbarItemId[] {
  return CONSOLE_TOOLBAR_ITEMS
}
