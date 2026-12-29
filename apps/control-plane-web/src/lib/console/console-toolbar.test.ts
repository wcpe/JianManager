import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  CONSOLE_TOOLBAR_ITEMS,
  CONSOLE_TOOLBAR_LAYOUT_KEY,
  DEFAULT_CONSOLE_TOOLBAR_LAYOUT,
  getConsoleToolbarLayout,
  moveConsoleToolbarItem,
  resetConsoleToolbarLayout,
  getConsoleToolbarItemDisplayMode,
  setConsoleToolbarAlign,
  setConsoleToolbarDisplayMode,
  setConsoleToolbarItemDisplayMode,
  toggleConsoleToolbarItem,
} from './console-toolbar'

function createMemoryStorage(): Storage {
  const data = new Map<string, string>()
  return {
    get length() { return data.size },
    clear: () => data.clear(),
    getItem: (key) => data.get(key) ?? null,
    key: (index) => [...data.keys()][index] ?? null,
    removeItem: (key) => { data.delete(key) },
    setItem: (key, value) => { data.set(key, String(value)) },
  }
}

describe('控制台工具栏布局偏好', () => {
  beforeEach(() => {
    vi.stubGlobal('localStorage', createMemoryStorage())
    localStorage.removeItem(CONSOLE_TOOLBAR_LAYOUT_KEY)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('默认只显示高频项，收纳其余项，且两区并集覆盖全部工具栏项', () => {
    const layout = getConsoleToolbarLayout()
    expect(layout.shown).toEqual([...DEFAULT_CONSOLE_TOOLBAR_LAYOUT.shown])
    expect(layout.shown).toEqual(['fontSize', 'filters', 'search', 'backtrack', 'tools', 'reconnect', 'copy', 'fullscreen'])
    expect(layout.stowed).toEqual(expect.arrayContaining(['wrap', 'history', 'redecode', 'theme', 'immersive']))
    expect([...layout.shown, ...layout.stowed].sort()).toEqual([...CONSOLE_TOOLBAR_ITEMS].sort())
  })

  it('显示/收纳切换会持久化，并可跨区移动', () => {
    toggleConsoleToolbarItem('fontSize')
    expect(getConsoleToolbarLayout().shown).not.toContain('fontSize')
    expect(JSON.parse(localStorage.getItem(CONSOLE_TOOLBAR_LAYOUT_KEY) ?? '{}').stowed).toContain('fontSize')
    toggleConsoleToolbarItem('fontSize')
    expect(getConsoleToolbarLayout().shown).toContain('fontSize')
    expect(JSON.parse(localStorage.getItem(CONSOLE_TOOLBAR_LAYOUT_KEY) ?? '{}').shown).toContain('fontSize')

    toggleConsoleToolbarItem('wrap')
    expect(getConsoleToolbarLayout().shown).toContain('wrap')
    moveConsoleToolbarItem('wrap', 'stowed', 0)
    const layout = getConsoleToolbarLayout()
    expect(layout.shown).not.toContain('wrap')
    expect(layout.stowed[0]).toBe('wrap')
  })

  it('同区拖动可调整显示顺序且不会重复或丢失条目', () => {
    moveConsoleToolbarItem('fullscreen', 'shown', 0)
    const layout = getConsoleToolbarLayout()
    expect(layout.shown[0]).toBe('fullscreen')
    expect(layout.shown.filter((id) => id === 'fullscreen')).toHaveLength(1)
    expect([...layout.shown, ...layout.stowed].sort()).toEqual([...CONSOLE_TOOLBAR_ITEMS].sort())
  })

  it('非法/缺项存储会归一化补齐，恢复默认会重置为默认布局', () => {
    localStorage.setItem(
      CONSOLE_TOOLBAR_LAYOUT_KEY,
      JSON.stringify({ shown: ['copy', 'copy', 'unknown'], stowed: ['search'] }),
    )
    const layout = getConsoleToolbarLayout()
    expect(layout.shown).toEqual(['copy', 'tools'])
    expect(layout.stowed[0]).toBe('search')
    expect([...layout.shown, ...layout.stowed].sort()).toEqual([...CONSOLE_TOOLBAR_ITEMS].sort())

    resetConsoleToolbarLayout()
    expect(getConsoleToolbarLayout()).toEqual(DEFAULT_CONSOLE_TOOLBAR_LAYOUT)
  })

  it('能持久化对齐方向与显示模式，并在旧存储缺省时回退默认值', () => {
    expect(getConsoleToolbarLayout()).toMatchObject({ align: 'left', displayMode: 'icon' })
    setConsoleToolbarAlign('right')
    setConsoleToolbarDisplayMode('icon-text')
    expect(getConsoleToolbarLayout()).toMatchObject({ align: 'right', displayMode: 'icon-text' })
    const stored = JSON.parse(localStorage.getItem(CONSOLE_TOOLBAR_LAYOUT_KEY) ?? '{}')
    expect(stored).toMatchObject({ align: 'right', displayMode: 'icon-text' })

    localStorage.setItem(CONSOLE_TOOLBAR_LAYOUT_KEY, JSON.stringify({ shown: ['copy'], stowed: ['search'] }))
    expect(getConsoleToolbarLayout()).toMatchObject({ align: 'left', displayMode: 'icon' })
  })

  it('支持单个工具样式覆盖；全局切换样式会清空单项覆盖', () => {
    expect(getConsoleToolbarItemDisplayMode('search')).toBe('icon')
    setConsoleToolbarItemDisplayMode('search', 'icon-text')
    expect(getConsoleToolbarItemDisplayMode('search')).toBe('icon-text')
    expect(getConsoleToolbarItemDisplayMode('reconnect')).toBe('icon')
    expect(getConsoleToolbarLayout().itemDisplayModes).toEqual({ search: 'icon-text' })

    setConsoleToolbarDisplayMode('icon-text')
    expect(getConsoleToolbarLayout().itemDisplayModes).toEqual({})
    setConsoleToolbarItemDisplayMode('search', 'icon')
    expect(getConsoleToolbarLayout().itemDisplayModes).toEqual({ search: 'icon' })
    expect(getConsoleToolbarItemDisplayMode('search')).toBe('icon')
    expect(getConsoleToolbarItemDisplayMode('reconnect')).toBe('icon-text')
  })

  it('损坏 JSON 回退默认布局', () => {
    localStorage.setItem(CONSOLE_TOOLBAR_LAYOUT_KEY, '{bad json')
    expect(getConsoleToolbarLayout()).toEqual(DEFAULT_CONSOLE_TOOLBAR_LAYOUT)
  })
})
