/**
 * 控制台工具栏布局偏好：图标按钮的显示/收纳与顺序。
 *
 * 采用「显示区 / 收纳区」双列表模型（与侧栏工具收纳同款交互）：
 * - 显示区按数组顺序渲染在终端工具栏；
 * - 收纳区不占工具栏位置，在「更多」菜单中列出，可拖拽或点击移回；
 * - 两区并集恒等于全部工具栏项，避免新增项被旧偏好吞掉。
 *
 * 偏好存 localStorage 并带模块级订阅，跨组件/实例共享，刷新后保留。
 */
import { useSyncExternalStore } from 'react'

export const CONSOLE_TOOLBAR_ITEMS = [
  'filters',
  'search',
  'backtrack',
  'tools',
  'copy',
  'wrap',
  'history',
  'reconnect',
  'redecode',
  'theme',
  'fontSize',
  'fullscreen',
  'immersive',
] as const

export type ConsoleToolbarItemId = (typeof CONSOLE_TOOLBAR_ITEMS)[number]

export type ConsoleToolbarZone = 'shown' | 'stowed'

export type ConsoleToolbarAlign = 'left' | 'right'
export type ConsoleToolbarDisplayMode = 'icon' | 'icon-text'

export interface ConsoleToolbarLayout {
  shown: ConsoleToolbarItemId[]
  stowed: ConsoleToolbarItemId[]
  /** 工具栏图标组的水平对齐方向。 */
  align: ConsoleToolbarAlign
  /** 全局按钮显示模式（未单独配置的工具沿用此模式）。 */
  displayMode: ConsoleToolbarDisplayMode
  /** 单个工具的按钮样式覆盖（键为工具 id，缺省沿用 displayMode）。 */
  itemDisplayModes: Partial<Record<ConsoleToolbarItemId, ConsoleToolbarDisplayMode>>
}

/** localStorage 键；`jm.console.*` 与侧栏 `jm.sidebar.*` 命名空间对齐。 */
export const CONSOLE_TOOLBAR_LAYOUT_KEY = 'jm.console.toolbarLayout'

const DEFAULT_SHOWN: readonly ConsoleToolbarItemId[] = [
  'fontSize', 'filters', 'search', 'backtrack', 'tools', 'reconnect', 'copy', 'fullscreen',
]

/** 默认只保留高频入口；其余全部收纳进「更多」菜单，用户可拖回工具栏。 */
export const DEFAULT_CONSOLE_TOOLBAR_LAYOUT: Readonly<ConsoleToolbarLayout> = {
  shown: [...DEFAULT_SHOWN],
  stowed: CONSOLE_TOOLBAR_ITEMS.filter((id) => !DEFAULT_SHOWN.includes(id)),
  align: 'left',
  displayMode: 'icon',
  itemDisplayModes: {},
}

const listeners = new Set<() => void>()
let cache: { raw: string | null; layout: ConsoleToolbarLayout } | null = null

function isToolbarItemId(value: unknown): value is ConsoleToolbarItemId {
  return typeof value === 'string' && (CONSOLE_TOOLBAR_ITEMS as readonly string[]).includes(value)
}

function cloneDefault(): ConsoleToolbarLayout {
  return {
    shown: [...DEFAULT_CONSOLE_TOOLBAR_LAYOUT.shown],
    stowed: [...DEFAULT_CONSOLE_TOOLBAR_LAYOUT.stowed],
    align: DEFAULT_CONSOLE_TOOLBAR_LAYOUT.align,
    displayMode: DEFAULT_CONSOLE_TOOLBAR_LAYOUT.displayMode,
    itemDisplayModes: {},
  }
}

/** 归一化：去重、丢弃非法项、把缺失项补进收纳区，保证两区并集完整。 */
export function normalizeConsoleToolbarLayout(value: unknown): ConsoleToolbarLayout {
  const record = value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
  const rawShown = Array.isArray(record.shown) ? record.shown : []
  const rawStowed = Array.isArray(record.stowed) ? record.stowed : []
  const seen = new Set<ConsoleToolbarItemId>()
  const shown: ConsoleToolbarItemId[] = []
  const stowed: ConsoleToolbarItemId[] = []
  for (const item of [...rawShown, ...rawStowed]) {
    if (!isToolbarItemId(item) || seen.has(item)) continue
    seen.add(item)
    if (rawShown.includes(item)) shown.push(item)
    else stowed.push(item)
  }
  for (const item of CONSOLE_TOOLBAR_ITEMS) {
    if (seen.has(item)) continue
    // 新增的「工具侧栏」入口对旧存储做一次性迁移，默认放回显示区；其余新项进收纳区。
    if (item === 'tools' && !rawStowed.includes(item) && !rawShown.includes(item)) shown.push(item)
    else stowed.push(item)
  }
  const itemDisplayModes: Partial<Record<ConsoleToolbarItemId, ConsoleToolbarDisplayMode>> = {}
  if (record.itemDisplayModes && typeof record.itemDisplayModes === 'object') {
    for (const [key, value] of Object.entries(record.itemDisplayModes as Record<string, unknown>)) {
      if (isToolbarItemId(key) && (value === 'icon' || value === 'icon-text')) {
        itemDisplayModes[key] = value
      }
    }
  }
  return {
    shown,
    stowed,
    align: record.align === 'right' ? 'right' : 'left',
    displayMode: record.displayMode === 'icon-text' ? 'icon-text' : 'icon',
    itemDisplayModes,
  }
}

function parse(raw: string | null): ConsoleToolbarLayout | null {
  if (raw === null) return null
  try {
    const value: unknown = JSON.parse(raw)
    if (!value || typeof value !== 'object') return null
    const record = value as Record<string, unknown>
    if (!Array.isArray(record.shown) || !Array.isArray(record.stowed)) return null
    return normalizeConsoleToolbarLayout(record)
  } catch {
    return null
  }
}

/** 读取当前工具栏布局（无存储时返回默认布局）。 */
export function getConsoleToolbarLayout(): ConsoleToolbarLayout {
  const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(CONSOLE_TOOLBAR_LAYOUT_KEY)
  if (cache && cache.raw === raw) return cache.layout
  const layout = parse(raw) ?? cloneDefault()
  cache = { raw, layout }
  return layout
}

function write(next: ConsoleToolbarLayout): void {
  const normalized = normalizeConsoleToolbarLayout(next)
  const raw = JSON.stringify(normalized)
  const current = typeof localStorage === 'undefined' ? null : localStorage.getItem(CONSOLE_TOOLBAR_LAYOUT_KEY)
  if (current === raw) {
    if (cache?.raw !== raw) cache = { raw, layout: normalized }
    return
  }
  if (typeof localStorage !== 'undefined') localStorage.setItem(CONSOLE_TOOLBAR_LAYOUT_KEY, raw)
  cache = { raw, layout: normalized }
  for (const listener of listeners) listener()
}

/** 整体替换布局（拖拽提交或恢复默认时使用）。 */
export function setConsoleToolbarLayout(next: ConsoleToolbarLayout): void {
  write(next)
}

/** 在显示区 / 收纳区之间切换单项。 */
export function toggleConsoleToolbarItem(id: ConsoleToolbarItemId): void {
  const layout = getConsoleToolbarLayout()
  if (layout.shown.includes(id)) {
    write({
      ...layout,
      shown: layout.shown.filter((item) => item !== id),
      stowed: [...layout.stowed, id],
    })
    return
  }
  write({
    ...layout,
    shown: [...layout.shown, id],
    stowed: layout.stowed.filter((item) => item !== id),
  })
}

/** 把单项移动到目标区指定位置（同区排序 / 跨区收纳）。 */
export function moveConsoleToolbarItem(
  id: ConsoleToolbarItemId,
  zone: ConsoleToolbarZone,
  index: number,
): void {
  const layout = getConsoleToolbarLayout()
  const shown = layout.shown.filter((item) => item !== id)
  const stowed = layout.stowed.filter((item) => item !== id)
  const target = zone === 'shown' ? shown : stowed
  const at = Math.max(0, Math.min(index, target.length))
  target.splice(at, 0, id)
  write({ ...layout, shown, stowed })
}

/** 设置工具栏水平对齐方向。 */
export function setConsoleToolbarAlign(align: ConsoleToolbarAlign): void {
  const layout = getConsoleToolbarLayout()
  write({ ...layout, align })
}

/** 设置全局按钮显示模式（纯图标 / 图标+文字），同时清空单项覆盖。 */
export function setConsoleToolbarDisplayMode(displayMode: ConsoleToolbarDisplayMode): void {
  const layout = getConsoleToolbarLayout()
  write({ ...layout, displayMode, itemDisplayModes: {} })
}

/** 读取某工具最终生效的按钮样式（单项覆盖优先，其次全局）。 */
export function getConsoleToolbarItemDisplayMode(
  id: ConsoleToolbarItemId,
  layout: ConsoleToolbarLayout = getConsoleToolbarLayout(),
): ConsoleToolbarDisplayMode {
  return layout.itemDisplayModes[id] ?? layout.displayMode
}

/** 设置单个工具的按钮样式；与全局模式一致时清除覆盖，保持存储最小。 */
export function setConsoleToolbarItemDisplayMode(
  id: ConsoleToolbarItemId,
  mode: ConsoleToolbarDisplayMode,
): void {
  const layout = getConsoleToolbarLayout()
  const next = { ...layout.itemDisplayModes }
  if (mode === layout.displayMode) delete next[id]
  else next[id] = mode
  write({ ...layout, itemDisplayModes: next })
}

/** 切换单个工具的按钮样式（仅图标 <-> 图标+文字）。 */
export function toggleConsoleToolbarItemDisplayMode(id: ConsoleToolbarItemId): void {
  const layout = getConsoleToolbarLayout()
  const current = getConsoleToolbarItemDisplayMode(id, layout)
  setConsoleToolbarItemDisplayMode(id, current === 'icon' ? 'icon-text' : 'icon')
}

/** 恢复默认工具栏布局。 */
export function resetConsoleToolbarLayout(): void {
  write(cloneDefault())
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** 响应式订阅当前工具栏布局。 */
export function useConsoleToolbarLayout(): ConsoleToolbarLayout {
  return useSyncExternalStore(subscribe, getConsoleToolbarLayout)
}
