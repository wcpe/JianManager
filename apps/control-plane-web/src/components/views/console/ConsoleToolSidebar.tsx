/* eslint-disable react-refresh/only-export-components -- 视图与随其导出的工具页签常量/类型同文件（沿用原组织方式），非组件导出按仓库约定在此豁免 */
/**
 * ConsoleToolSidebar：终端右侧工具侧栏。
 *
 * 采用可关闭页签 + 卡片的形态：历史命令、排版、工具栏设置分别作为工具页签；
 * 页签支持右键菜单（关闭当前/左侧/右侧/全部），移动端覆盖在终端区域上方。
 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import {
  AlignLeft,
  AlignRight,
  CornerDownLeft,
  History,
  Star,
  Settings2,
  Type,
  X,
} from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { ConsoleToolbarLayoutEditor } from '@/components/views/console/ConsoleToolbar'
import {
  setConsoleToolbarAlign,
  setConsoleToolbarDisplayMode,
  useConsoleToolbarLayout,
} from '@/lib/console/console-toolbar'

export type ConsoleToolTabId = 'history' | 'typography' | 'toolbar'

export const DEFAULT_CONSOLE_TOOL_TABS: readonly ConsoleToolTabId[] = ['history', 'typography', 'toolbar']

const TOOL_TAB_META: Record<ConsoleToolTabId, { icon: typeof History; labelKey: string; descriptionKey: string }> = {
  history: { icon: History, labelKey: 'instanceDetail.consoleToolHistory', descriptionKey: 'instanceDetail.consoleToolHistoryDesc' },
  typography: { icon: Type, labelKey: 'instanceDetail.consoleToolTypography', descriptionKey: 'instanceDetail.consoleToolTypographyDesc' },
  toolbar: { icon: Settings2, labelKey: 'instanceDetail.consoleToolToolbar', descriptionKey: 'instanceDetail.consoleToolToolbarDesc' },
}

export interface ConsoleToolSidebarProps {
  openTabs: readonly ConsoleToolTabId[]
  activeTab: ConsoleToolTabId
  onActiveTabChange: (tab: ConsoleToolTabId) => void
  onCloseTab: (tab: ConsoleToolTabId) => void
  onCloseTabsLeft: (tab: ConsoleToolTabId) => void
  onCloseTabsRight: (tab: ConsoleToolTabId) => void
  onCloseAllTabs: () => void
  onClose: () => void
  history: readonly string[]
  pinned?: readonly string[]
  onPin?: (command: string) => void
  /** 普通点击只填入命令栏草稿，不直接下发。 */
  onFillCommand: (command: string) => void
  /** 右键菜单中的显式动作：立即执行历史命令。 */
  onExecuteCommand?: (command: string) => void
  fontSize: number
  onFontSizeChange: (size: number) => void
  wrapText: boolean
  onWrapTextChange: (value: boolean) => void
}

interface TabContextMenuState {
  x: number
  y: number
  tab: ConsoleToolTabId
}

interface CommandContextMenuState {
  x: number
  y: number
  command: string
}

export function ConsoleToolSidebar({
  openTabs,
  activeTab,
  onActiveTabChange,
  onCloseTab,
  onCloseTabsLeft,
  onCloseTabsRight,
  onCloseAllTabs,
  onClose,
  history,
  pinned = [],
  onPin,
  onFillCommand,
  onExecuteCommand,
  fontSize,
  onFontSizeChange,
  wrapText,
  onWrapTextChange,
}: ConsoleToolSidebarProps) {
  const { t } = useTranslation()
  const layout = useConsoleToolbarLayout()
  const [search, setSearch] = useState('')
  const recent = [...history].reverse().filter(cmd => !pinned.includes(cmd))
  const commands = [...pinned, ...recent].filter(cmd => cmd.toLowerCase().includes(search.trim().toLowerCase()))
  const [tabMenu, setTabMenu] = useState<TabContextMenuState | null>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(null)
  const [commandMenu, setCommandMenu] = useState<CommandContextMenuState | null>(null)
  const commandMenuRef = useRef<HTMLDivElement>(null)
  const [commandMenuPos, setCommandMenuPos] = useState<{ left: number; top: number } | null>(null)

  useEffect(() => {
    if (!tabMenu && !commandMenu) return
    const close = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      setTabMenu(null)
      setCommandMenu(null)
    }
    window.addEventListener('keydown', close)
    return () => window.removeEventListener('keydown', close)
  }, [commandMenu, tabMenu])

  useLayoutEffect(() => {
    if (!tabMenu || !menuRef.current) {
      setMenuPos(null)
    } else {
      const rect = menuRef.current.getBoundingClientRect()
      setMenuPos({
        left: Math.max(8, Math.min(tabMenu.x, window.innerWidth - rect.width - 8)),
        top: Math.max(8, Math.min(tabMenu.y, window.innerHeight - rect.height - 8)),
      })
    }
    if (!commandMenu || !commandMenuRef.current) {
      setCommandMenuPos(null)
    } else {
      const rect = commandMenuRef.current.getBoundingClientRect()
      setCommandMenuPos({
        left: Math.max(8, Math.min(commandMenu.x, window.innerWidth - rect.width - 8)),
        top: Math.max(8, Math.min(commandMenu.y, window.innerHeight - rect.height - 8)),
      })
    }
  }, [commandMenu, tabMenu])

  const activeMeta = TOOL_TAB_META[activeTab]
  const ActiveIcon = activeMeta.icon
  const tabIndex = tabMenu ? openTabs.indexOf(tabMenu.tab) : -1

  const menuItem = (
    label: string,
    disabled: boolean,
    onSelect: () => void,
    testId: string,
  ) => (
    <button
      type="button"
      role="menuitem"
      data-testid={testId}
      disabled={disabled}
      onClick={() => {
        if (disabled) return
        onSelect()
        setTabMenu(null)
      }}
      className={cn(
        'block w-full rounded px-2 py-1.5 text-left text-xs transition-colors',
        disabled
          ? 'cursor-not-allowed text-muted-foreground/40'
          : 'text-popover-foreground hover:bg-accent hover:text-accent-foreground',
      )}
    >
      {label}
    </button>
  )

  return (
    <aside
      data-testid="console-tool-sidebar"
      className="absolute inset-0 z-30 flex min-h-0 w-full flex-col overflow-hidden rounded-lg border border-border bg-card text-card-foreground shadow-sm sm:static sm:z-auto sm:h-[clamp(640px,80dvh,760px)] sm:w-80 sm:shrink-0"
    >
      {/* 页签栏：可关闭页签；右键打开关闭菜单。 */}
      <div
        role="tablist"
        aria-label={t('instanceDetail.consoleToolsTabsLabel')}
        className="scrollbar-none flex h-9 shrink-0 items-end gap-0.5 overflow-x-auto border-b border-border bg-muted/50 px-1 pt-1"
      >
        {openTabs.map((tab) => {
          const meta = TOOL_TAB_META[tab]
          const Icon = meta.icon
          const active = tab === activeTab
          return (
            <div
              key={tab}
              data-testid={`console-tool-tab-wrap-${tab}`}
              onContextMenu={(event) => {
                event.preventDefault()
                setTabMenu({ x: event.clientX, y: event.clientY, tab })
              }}
              className={cn(
                'flex h-8 shrink-0 items-center rounded-t-md border border-b-0 transition-colors',
                active
                  ? 'border-border bg-card text-foreground'
                  : 'border-transparent text-muted-foreground hover:bg-accent/60',
              )}
            >
              <button
                type="button"
                role="tab"
                id={`console-tool-tab-${tab}`}
                aria-selected={active}
                aria-controls={`console-tool-panel-${tab}`}
                data-testid={`console-tool-tab-${tab}`}
                onClick={() => onActiveTabChange(tab)}
                className="flex h-full items-center gap-1.5 px-2 text-[11px] font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring/40"
              >
                <Icon className="size-3.5" aria-hidden="true" />
                <span className="whitespace-nowrap">{t(meta.labelKey)}</span>
              </button>
              <button
                type="button"
                aria-label={t('instanceDetail.consoleToolTabClose', { name: t(meta.labelKey) })}
                data-testid={`console-tool-tab-close-${tab}`}
                onClick={() => onCloseTab(tab)}
                className="mr-1 flex size-5 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                <X className="size-3" />
              </button>
            </div>
          )
        })}
      </div>

      <div className="flex h-10 shrink-0 items-center justify-between border-b border-border px-3">
        <span className="flex items-center gap-2 text-xs font-semibold text-foreground">
          <ActiveIcon className="size-4 text-muted-foreground" aria-hidden="true" />
          {t(activeMeta.labelKey)}
        </span>
        <button
          type="button"
          aria-label={t('instanceDetail.consoleToolSidebarClose')}
          data-testid="console-tool-sidebar-close"
          onClick={onClose}
          className="flex size-6 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          <X className="size-3.5" />
        </button>
      </div>

      <div
        role="tabpanel"
        id={`console-tool-panel-${activeTab}`}
        aria-labelledby={`console-tool-tab-${activeTab}`}
        className="min-h-0 flex-1 overflow-y-auto px-3 py-3"
      >
        {activeTab === 'history' && (
          <section data-testid="console-tool-card-history" className="space-y-2.5">
            <p className="text-[11px] leading-relaxed text-muted-foreground">
              {t('instanceDetail.consoleToolHistoryDesc')}
            </p>
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-foreground">
                {t('instanceDetail.consoleToolHistoryList')}
              </span>
              <span className="rounded-full bg-muted px-1.5 font-mono text-[10px] text-muted-foreground">
                {commands.length}
              </span>
            </div>
            <input type="search" value={search} onChange={event => setSearch(event.target.value)}
              aria-label={t('opsDetail.filterCommands')} placeholder={t('opsDetail.filterCommands')}
              className="h-9 w-full rounded-md border bg-background px-2 text-xs" />
            {commands.length === 0 ? (
              <div className="rounded-md border border-dashed border-border px-3 py-5 text-center text-[11px] text-muted-foreground">
                {t('instanceDetail.terminalHistoryEmpty')}
              </div>
            ) : (
              <div className="space-y-1">
                {commands.map((cmd, index) => (
                  <div key={`${index}-${cmd}`} className="flex items-center gap-1">
                  {onPin && <Button type="button" variant="ghost" size="icon-sm" aria-pressed={pinned.includes(cmd)}
                    title={t('opsDetail.pinCommand')} aria-label={t('opsDetail.pinCommand')} onClick={() => onPin(cmd)}>
                    <Star className={pinned.includes(cmd) ? 'size-4 fill-current text-status-warning' : 'size-4'} />
                  </Button>}
                  <Button
                    type="button"
                    variant="invisible"
                    size="auto"
                    onClick={() => onFillCommand(cmd)}
                    onContextMenu={(event) => {
                      event.preventDefault()
                      setCommandMenu({ x: event.clientX, y: event.clientY, command: cmd })
                    }}
                    aria-label={cmd}
                    title={cmd}
                    className="group flex min-w-0 flex-1 items-center gap-2 rounded-md border border-border bg-background/60 px-2 py-1.5 text-left text-[12px] font-normal transition-colors hover:border-primary/50 hover:bg-accent"
                  >
                    <span className="w-4 shrink-0 text-right font-mono text-[10px] text-muted-foreground">
                      {index + 1}
                    </span>
                    <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-foreground">
                      {cmd}
                    </span>
                    <CornerDownLeft className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" />
                  </Button>
                  </div>
                ))}
              </div>
            )}
          </section>
        )}

        {activeTab === 'typography' && (
          <section data-testid="console-tool-card-typography" className="space-y-5">
            <p className="text-[11px] leading-relaxed text-muted-foreground">
              {t('instanceDetail.consoleToolTypographyDesc')}
            </p>
            <div className="space-y-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-foreground">
                  {t('instanceDetail.consoleToolFontSize')}
                </span>
                <span className="rounded-full bg-primary/10 px-2 py-0.5 font-mono text-[10px] text-primary">
                  {fontSize}px
                </span>
              </div>
              <p className="text-[10px] leading-relaxed text-muted-foreground">
                {t('instanceDetail.consoleToolFontSizeDesc')}
              </p>
              <input
                type="range"
                min={11}
                max={20}
                step={1}
                value={fontSize}
                aria-label={t('instanceDetail.consoleToolFontSize')}
                data-testid="console-tool-font-size"
                onChange={(event) => onFontSizeChange(Number(event.target.value))}
                className="h-1.5 w-full cursor-pointer accent-primary"
              />
              <div className="flex justify-between text-[10px] text-muted-foreground">
                <span>11px</span>
                <span>{fontSize}px</span>
                <span>20px</span>
              </div>
            </div>

            <div className="flex items-start justify-between gap-3 rounded-md border border-border bg-background/50 p-2.5">
              <div className="min-w-0">
                <div className="text-xs font-medium text-foreground">
                  {t('instanceDetail.consoleToolWrap')}
                </div>
                <p className="mt-0.5 text-[10px] leading-relaxed text-muted-foreground">
                  {t('instanceDetail.consoleToolWrapDesc')}
                </p>
                <p data-testid="console-tool-wrap-status" className="mt-1 text-[10px] font-medium text-primary">
                  {wrapText ? t('instanceDetail.consoleWrapOn') : t('instanceDetail.consoleWrapOff')}
                </p>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={wrapText}
                aria-label={t('instanceDetail.consoleToolWrap')}
                data-testid="console-tool-wrap-switch"
                onClick={() => onWrapTextChange(!wrapText)}
                className={cn(
                  'relative mt-0.5 inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors',
                  wrapText ? 'bg-primary' : 'bg-muted',
                )}
              >
                <span
                  className={cn(
                    'inline-block size-3.5 rounded-full bg-background shadow-sm transition-transform',
                    wrapText ? 'translate-x-[18px]' : 'translate-x-[3px]',
                  )}
                />
              </button>
            </div>
          </section>
        )}

        {activeTab === 'toolbar' && (
          <section data-testid="console-tool-card-toolbar" className="space-y-5">
            <p className="text-[11px] leading-relaxed text-muted-foreground">
              {t('instanceDetail.consoleToolToolbarDesc')}
            </p>

            <div className="space-y-2">
              <div className="text-xs font-medium text-foreground">
                {t('instanceDetail.consoleToolAlign')}
              </div>
              <div role="group" aria-label={t('instanceDetail.consoleToolAlign')} className="grid grid-cols-2 gap-1">
                {([
                  { value: 'left' as const, icon: AlignLeft, label: t('instanceDetail.consoleToolAlignLeft') },
                  { value: 'right' as const, icon: AlignRight, label: t('instanceDetail.consoleToolAlignRight') },
                ]).map((option) => {
                  const Icon = option.icon
                  const active = layout.align === option.value
                  return (
                    <Button
                      key={option.value}
                      type="button"
                      size="sm"
                      variant="invisible"
                      aria-pressed={active}
                      data-testid={`console-tool-align-${option.value}`}
                      onClick={() => setConsoleToolbarAlign(option.value)}
                      className={cn(
                        'h-8 gap-1.5 rounded-md border text-[11px]',
                        active
                          ? 'border-primary bg-primary text-primary-foreground hover:bg-primary'
                          : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-foreground',
                      )}
                    >
                      <Icon className="size-3.5" />
                      {option.label}
                    </Button>
                  )
                })}
              </div>
            </div>

            <div className="space-y-2">
              <div className="text-xs font-medium text-foreground">
                {t('instanceDetail.consoleToolMode')}
              </div>
              <div role="group" aria-label={t('instanceDetail.consoleToolMode')} className="grid grid-cols-2 gap-1">
                {([
                  { value: 'icon' as const, label: t('instanceDetail.consoleToolModeIcon') },
                  { value: 'icon-text' as const, label: t('instanceDetail.consoleToolModeIconText') },
                ]).map((option) => {
                  const active = layout.displayMode === option.value
                  return (
                    <Button
                      key={option.value}
                      type="button"
                      size="sm"
                      variant="invisible"
                      aria-pressed={active}
                      data-testid={`console-tool-mode-${option.value}`}
                      onClick={() => setConsoleToolbarDisplayMode(option.value)}
                      className={cn(
                        'h-8 rounded-md border text-[11px]',
                        active
                          ? 'border-primary bg-primary text-primary-foreground hover:bg-primary'
                          : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-foreground',
                      )}
                    >
                      {option.label}
                    </Button>
                  )
                })}
              </div>
            </div>

            <p className="text-[10px] leading-relaxed text-muted-foreground">
              {t('instanceDetail.consoleToolModeHint')}
            </p>

            <div className="space-y-1">
              <div className="text-xs font-medium text-foreground">
                {t('instanceDetail.consoleToolLayout')}
              </div>
              <div className="rounded-md border border-border bg-muted/30 p-1">
                <ConsoleToolbarLayoutEditor />
              </div>
            </div>
          </section>
        )}
      </div>

      {commandMenu &&
        createPortal(
          <>
            <div
              className="fixed inset-0 z-[590]"
              onClick={() => setCommandMenu(null)}
              onContextMenu={(event) => {
                event.preventDefault()
                setCommandMenu(null)
              }}
            />
            <div
              ref={commandMenuRef}
              role="menu"
              aria-label={t('instanceDetail.consoleCommandContextMenu')}
              data-testid="console-command-context-menu"
              style={{
                left: commandMenuPos?.left ?? commandMenu.x,
                top: commandMenuPos?.top ?? commandMenu.y,
              }}
              className="fixed z-[600] min-w-44 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg"
            >
              <button
                type="button"
                role="menuitem"
                data-testid="console-command-context-fill"
                onClick={() => {
                  onFillCommand(commandMenu.command)
                  setCommandMenu(null)
                }}
                className="block w-full rounded px-2 py-1.5 text-left text-xs hover:bg-accent hover:text-accent-foreground"
              >
                {t('instanceDetail.consoleCommandFillInput')}
              </button>
              <button
                type="button"
                role="menuitem"
                disabled={!onExecuteCommand}
                data-testid="console-command-context-execute"
                onClick={() => {
                  onExecuteCommand?.(commandMenu.command)
                  setCommandMenu(null)
                }}
                className="block w-full rounded px-2 py-1.5 text-left text-xs enabled:hover:bg-accent enabled:hover:text-accent-foreground disabled:cursor-not-allowed disabled:opacity-50"
              >
                {t('instanceDetail.consoleCommandExecuteNow')}
              </button>
            </div>
          </>,
          document.body,
        )}

      {tabMenu &&
        createPortal(
          <>
            <div
              className="fixed inset-0 z-[590]"
              onClick={() => setTabMenu(null)}
              onContextMenu={(event) => {
                event.preventDefault()
                setTabMenu(null)
              }}
            />
            <div
              ref={menuRef}
              role="menu"
              aria-label={t('instanceDetail.consoleToolTabMenu')}
              data-testid="console-tool-tab-context-menu"
              style={{
                left: menuPos?.left ?? tabMenu.x,
                top: menuPos?.top ?? tabMenu.y,
              }}
              className="fixed z-[600] min-w-44 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg"
            >
              {menuItem(t('instanceDetail.consoleToolTabCloseOne'), false, () => onCloseTab(tabMenu.tab), 'console-tool-tab-menu-close')}
              {menuItem(
                t('instanceDetail.consoleToolTabCloseLeft'),
                tabIndex <= 0,
                () => onCloseTabsLeft(tabMenu.tab),
                'console-tool-tab-menu-close-left',
              )}
              {menuItem(
                t('instanceDetail.consoleToolTabCloseRight'),
                tabIndex < 0 || tabIndex >= openTabs.length - 1,
                () => onCloseTabsRight(tabMenu.tab),
                'console-tool-tab-menu-close-right',
              )}
              <div className="my-1 h-px bg-border" role="separator" />
              {menuItem(
                t('instanceDetail.consoleToolTabCloseAll'),
                openTabs.length === 0,
                () => onCloseAllTabs(),
                'console-tool-tab-menu-close-all',
              )}
            </div>
          </>,
          document.body,
        )}
    </aside>
  )
}
