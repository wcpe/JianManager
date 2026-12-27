import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_TERMINAL_THEME,
  TERMINAL_THEMES,
  TERMINAL_THEME_KEY,
  getTerminalTheme,
  readTerminalTheme,
  terminalThemeVars,
  writeTerminalTheme,
} from './terminal-themes'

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

describe('终端内置主题', () => {
  beforeEach(() => {
    vi.stubGlobal('localStorage', createMemoryStorage())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('内置多套主题且每套都具备完整 CSS 变量与 ANSI 调色板', () => {
    expect(TERMINAL_THEMES.length).toBeGreaterThanOrEqual(4)
    const ids = new Set(TERMINAL_THEMES.map((theme) => theme.id))
    expect(ids.size).toBe(TERMINAL_THEMES.length)
    for (const theme of TERMINAL_THEMES) {
      expect(theme.ansi).toHaveLength(16)
      expect(theme.swatches).toHaveLength(3)
      for (const key of [
        '--terminal-bg',
        '--terminal-panel',
        '--terminal-fg',
        '--terminal-border',
        '--terminal-chrome',
        '--terminal-chrome-fg',
        '--terminal-status',
        '--terminal-status-fg',
      ]) {
        expect(theme.vars[key]).toBeTruthy()
      }
    }
  })

  it('读取/写入本地偏好，非法值回退默认主题', () => {
    expect(readTerminalTheme()).toBe(DEFAULT_TERMINAL_THEME)
    writeTerminalTheme('nord')
    expect(localStorage.getItem(TERMINAL_THEME_KEY)).toBe('nord')
    expect(readTerminalTheme()).toBe('nord')

    localStorage.setItem(TERMINAL_THEME_KEY, 'not-a-theme')
    expect(readTerminalTheme()).toBe(DEFAULT_TERMINAL_THEME)
  })

  it('默认主题使用黑底白字，并提供页签栏与状态条变量', () => {
    const midnight = getTerminalTheme('midnight')
    expect(midnight.vars['--terminal-bg']).toBe('#000000')
    expect(midnight.vars['--terminal-fg']).toBe('#f5f5f5')
    expect(midnight.vars['--terminal-chrome']).toBe('#d7d7d7')
    expect(midnight.vars['--terminal-status']).toBe('#16803c')
  })

  it('getTerminalTheme / terminalThemeVars 对未知 id 安全回退', () => {
    expect(getTerminalTheme('unknown').id).toBe(DEFAULT_TERMINAL_THEME)
    const vars = terminalThemeVars('solarized-light') as Record<string, string>
    expect(vars['--terminal-bg']).toBe('#fdf6e3')
    expect(vars['--terminal-fg']).toBe('#586e75')
  })
})
