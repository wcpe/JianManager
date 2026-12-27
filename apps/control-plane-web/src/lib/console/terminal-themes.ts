import type { CSSProperties } from 'react'
import { DEFAULT_ANSI_PALETTE } from './console-ansi'

/** 终端主题标识。 */
export type TerminalThemeId = 'midnight' | 'nord' | 'dracula' | 'gruvbox' | 'solarized-light'

/** 终端主题定义：暴露给主题菜单的色板与注入根节点的 CSS 变量。 */
export interface TerminalThemeDefinition {
  id: TerminalThemeId
  /** i18n 文案键。 */
  labelKey: string
  /** 菜单里展示的三色色块（背景 / 主强调 / 文字）。 */
  swatches: readonly [string, string, string]
  /** ANSI 16 色调色板，供日志着色使用（与旧 xterm 剖面对齐或按主题协调）。 */
  ansi: readonly string[]
  /** CSS 自定义属性表（值均为合法 CSS 颜色/阴影）。 */
  vars: Readonly<Record<string, string>>
}

/** 旧 xterm 默认 Tango 调色板，保持默认主题下 ANSI 着色不变。 */
export const TANGO_ANSI_PALETTE = DEFAULT_ANSI_PALETTE

const NORD_ANSI = [
  '#3b4252', '#bf616a', '#a3be8c', '#ebcb8b', '#81a1c1', '#b48ead', '#88c0d0', '#e5e9f0',
  '#4c566a', '#bf616a', '#a3be8c', '#ebcb8b', '#81a1c1', '#b48ead', '#8fbcbb', '#eceff4',
] as const

const DRACULA_ANSI = [
  '#21222c', '#ff5555', '#50fa7b', '#f1fa8c', '#bd93f9', '#ff79c6', '#8be9fd', '#f8f8f2',
  '#6272a4', '#ff6e6e', '#69ff94', '#ffffa5', '#d6acff', '#ff92df', '#a4ffff', '#ffffff',
] as const

const GRUVBOX_ANSI = [
  '#282828', '#cc241d', '#98971a', '#d79921', '#458588', '#b16286', '#689d6a', '#a89984',
  '#928374', '#fb4934', '#b8bb26', '#fabd2f', '#83a598', '#d3869b', '#8ec07c', '#ebdbb2',
] as const

const SOLARIZED_ANSI = [
  '#073642', '#dc322f', '#859900', '#b58900', '#268bd2', '#d33682', '#2aa198', '#eee8d5',
  '#002b36', '#cb4b16', '#586e75', '#657b83', '#839496', '#6c71c4', '#93a1a1', '#fdf6e3',
] as const

/** 终端内置主题（5 套：终端黑 / 极夜蓝 / 德古拉 / 暖棕复古 / 日晒浅色）。 */
export const TERMINAL_THEMES: readonly TerminalThemeDefinition[] = [
  {
    id: 'midnight',
    labelKey: 'instanceDetail.terminalThemeMidnight',
    swatches: ['#000000', '#ffffff', '#f5f5f5'],
    ansi: TANGO_ANSI_PALETTE,
    vars: {
      '--terminal-bg': '#000000',
      '--terminal-panel': '#050505',
      '--terminal-panel-2': '#111111',
      '--terminal-input': '#080808',
      '--terminal-border': 'rgba(255, 255, 255, 0.16)',
      '--terminal-fg': '#f5f5f5',
      '--terminal-fg-strong': '#ffffff',
      '--terminal-muted': '#bdbdbd',
      '--terminal-subtle': '#858585',
      '--terminal-accent': '#ffffff',
      '--terminal-chrome': '#d7d7d7',
      '--terminal-chrome-fg': '#171717',
      '--terminal-chrome-muted': '#5f5f5f',
      '--terminal-status': '#16803c',
      '--terminal-status-fg': '#ffffff',
      '--terminal-command': '#7dcfff',
      '--terminal-source': '#bb9af7',
      '--terminal-success': '#9ece6a',
      '--terminal-warning': '#e0af68',
      '--terminal-error': '#f7768e',
      '--terminal-info': '#7dcfff',
      '--terminal-hover': 'rgba(255, 255, 255, 0.06)',
      '--terminal-active': 'rgba(255, 255, 255, 0.12)',
      '--terminal-success-soft': 'rgba(158, 206, 106, 0.14)',
      '--terminal-warning-soft': 'rgba(224, 175, 104, 0.12)',
      '--terminal-error-soft': 'rgba(247, 118, 142, 0.12)',
      '--terminal-accent-soft': 'rgba(122, 162, 247, 0.14)',
      '--terminal-selection': 'rgba(56, 139, 253, 0.28)',
      '--terminal-shadow': '0 -8px 20px rgba(0, 0, 0, 0.16)',
    },
  },
  {
    id: 'nord',
    labelKey: 'instanceDetail.terminalThemeNord',
    swatches: ['#2e3440', '#88c0d0', '#d8dee9'],
    ansi: NORD_ANSI,
    vars: {
      '--terminal-bg': '#2e3440',
      '--terminal-panel': '#242933',
      '--terminal-panel-2': '#3b4252',
      '--terminal-input': '#1f2430',
      '--terminal-border': 'rgba(216, 222, 233, 0.14)',
      '--terminal-chrome': '#e5e9f0',
      '--terminal-chrome-fg': '#2e3440',
      '--terminal-chrome-muted': '#616b7d',
      '--terminal-status': '#3f8f5b',
      '--terminal-status-fg': '#ffffff',
      '--terminal-fg': '#d8dee9',
      '--terminal-fg-strong': '#eceff4',
      '--terminal-muted': '#9aa7bd',
      '--terminal-subtle': '#6d7b93',
      '--terminal-accent': '#88c0d0',
      '--terminal-command': '#88c0d0',
      '--terminal-source': '#b48ead',
      '--terminal-success': '#a3be8c',
      '--terminal-warning': '#ebcb8b',
      '--terminal-error': '#bf616a',
      '--terminal-info': '#81a1c1',
      '--terminal-hover': 'rgba(216, 222, 233, 0.07)',
      '--terminal-active': 'rgba(136, 192, 208, 0.18)',
      '--terminal-success-soft': 'rgba(163, 190, 140, 0.16)',
      '--terminal-warning-soft': 'rgba(235, 203, 139, 0.14)',
      '--terminal-error-soft': 'rgba(191, 97, 106, 0.16)',
      '--terminal-accent-soft': 'rgba(136, 192, 208, 0.16)',
      '--terminal-selection': 'rgba(136, 192, 208, 0.28)',
      '--terminal-shadow': '0 -8px 20px rgba(0, 0, 0, 0.22)',
    },
  },
  {
    id: 'dracula',
    labelKey: 'instanceDetail.terminalThemeDracula',
    swatches: ['#282a36', '#bd93f9', '#f8f8f2'],
    ansi: DRACULA_ANSI,
    vars: {
      '--terminal-bg': '#282a36',
      '--terminal-panel': '#21222c',
      '--terminal-panel-2': '#343746',
      '--terminal-input': '#191a21',
      '--terminal-border': 'rgba(248, 248, 242, 0.12)',
      '--terminal-chrome': '#f8f8f2',
      '--terminal-chrome-fg': '#282a36',
      '--terminal-chrome-muted': '#6272a4',
      '--terminal-status': '#3aa565',
      '--terminal-status-fg': '#ffffff',
      '--terminal-fg': '#f8f8f2',
      '--terminal-fg-strong': '#ffffff',
      '--terminal-muted': '#b9b9cc',
      '--terminal-subtle': '#6272a4',
      '--terminal-accent': '#8be9fd',
      '--terminal-command': '#8be9fd',
      '--terminal-source': '#bd93f9',
      '--terminal-success': '#50fa7b',
      '--terminal-warning': '#f1fa8c',
      '--terminal-error': '#ff5555',
      '--terminal-info': '#8be9fd',
      '--terminal-hover': 'rgba(248, 248, 242, 0.06)',
      '--terminal-active': 'rgba(189, 147, 249, 0.20)',
      '--terminal-success-soft': 'rgba(80, 250, 123, 0.14)',
      '--terminal-warning-soft': 'rgba(241, 250, 140, 0.14)',
      '--terminal-error-soft': 'rgba(255, 85, 85, 0.16)',
      '--terminal-accent-soft': 'rgba(139, 233, 253, 0.14)',
      '--terminal-selection': 'rgba(68, 71, 90, 0.75)',
      '--terminal-shadow': '0 -8px 20px rgba(0, 0, 0, 0.28)',
    },
  },
  {
    id: 'gruvbox',
    labelKey: 'instanceDetail.terminalThemeGruvbox',
    swatches: ['#282828', '#fabd2f', '#ebdbb2'],
    ansi: GRUVBOX_ANSI,
    vars: {
      '--terminal-bg': '#282828',
      '--terminal-panel': '#1d2021',
      '--terminal-panel-2': '#3c3836',
      '--terminal-input': '#141617',
      '--terminal-border': 'rgba(235, 219, 178, 0.14)',
      '--terminal-chrome': '#d5c4a1',
      '--terminal-chrome-fg': '#282828',
      '--terminal-chrome-muted': '#665c54',
      '--terminal-status': '#689d6a',
      '--terminal-status-fg': '#ffffff',
      '--terminal-fg': '#ebdbb2',
      '--terminal-fg-strong': '#fbf1c7',
      '--terminal-muted': '#bdae93',
      '--terminal-subtle': '#928374',
      '--terminal-accent': '#fabd2f',
      '--terminal-command': '#83a598',
      '--terminal-source': '#d3869b',
      '--terminal-success': '#b8bb26',
      '--terminal-warning': '#fabd2f',
      '--terminal-error': '#fb4934',
      '--terminal-info': '#83a598',
      '--terminal-hover': 'rgba(235, 219, 178, 0.07)',
      '--terminal-active': 'rgba(250, 189, 47, 0.18)',
      '--terminal-success-soft': 'rgba(184, 187, 38, 0.16)',
      '--terminal-warning-soft': 'rgba(250, 189, 47, 0.14)',
      '--terminal-error-soft': 'rgba(251, 73, 52, 0.16)',
      '--terminal-accent-soft': 'rgba(250, 189, 47, 0.14)',
      '--terminal-selection': 'rgba(80, 73, 69, 0.85)',
      '--terminal-shadow': '0 -8px 20px rgba(0, 0, 0, 0.26)',
    },
  },
  {
    id: 'solarized-light',
    labelKey: 'instanceDetail.terminalThemeSolarizedLight',
    swatches: ['#fdf6e3', '#268bd2', '#586e75'],
    ansi: SOLARIZED_ANSI,
    vars: {
      '--terminal-bg': '#fdf6e3',
      '--terminal-panel': '#eee8d5',
      '--terminal-panel-2': '#e4ddc9',
      '--terminal-input': '#ffffff',
      '--terminal-border': 'rgba(88, 110, 117, 0.18)',
      '--terminal-chrome': '#e4ddc9',
      '--terminal-chrome-fg': '#073642',
      '--terminal-chrome-muted': '#657b83',
      '--terminal-status': '#859900',
      '--terminal-status-fg': '#ffffff',
      '--terminal-fg': '#586e75',
      '--terminal-fg-strong': '#073642',
      '--terminal-muted': '#657b83',
      '--terminal-subtle': '#93a1a1',
      '--terminal-accent': '#268bd2',
      '--terminal-command': '#268bd2',
      '--terminal-source': '#6c71c4',
      '--terminal-success': '#859900',
      '--terminal-warning': '#b58900',
      '--terminal-error': '#dc322f',
      '--terminal-info': '#2aa198',
      '--terminal-hover': 'rgba(88, 110, 117, 0.08)',
      '--terminal-active': 'rgba(38, 139, 210, 0.16)',
      '--terminal-success-soft': 'rgba(133, 153, 0, 0.14)',
      '--terminal-warning-soft': 'rgba(181, 137, 0, 0.14)',
      '--terminal-error-soft': 'rgba(220, 50, 47, 0.12)',
      '--terminal-accent-soft': 'rgba(38, 139, 210, 0.12)',
      '--terminal-selection': 'rgba(38, 139, 210, 0.20)',
      '--terminal-shadow': '0 -8px 20px rgba(7, 54, 66, 0.10)',
    },
  },
]

export const DEFAULT_TERMINAL_THEME: TerminalThemeId = 'midnight'

/** localStorage 持久化键（终端偏好，跨实例复用）。 */
export const TERMINAL_THEME_KEY = 'console.terminalTheme'

export function isTerminalThemeId(value: string | null | undefined): value is TerminalThemeId {
  return TERMINAL_THEMES.some((theme) => theme.id === value)
}

export function getTerminalTheme(id: string | null | undefined): TerminalThemeDefinition {
  return TERMINAL_THEMES.find((theme) => theme.id === id) ?? TERMINAL_THEMES[0]!
}

export function readTerminalTheme(): TerminalThemeId {
  try {
    const stored = localStorage.getItem(TERMINAL_THEME_KEY)
    return isTerminalThemeId(stored) ? stored : DEFAULT_TERMINAL_THEME
  } catch {
    return DEFAULT_TERMINAL_THEME
  }
}

export function writeTerminalTheme(id: TerminalThemeId): void {
  try {
    localStorage.setItem(TERMINAL_THEME_KEY, id)
  } catch {
    // 隐私模式/禁用存储时忽略，当前会话仍生效。
  }
}

/** 转成可直接挂到根节点的 CSS 自定义属性对象。 */
export function terminalThemeVars(id: TerminalThemeId | string | null | undefined): CSSProperties {
  return { ...getTerminalTheme(id).vars } as CSSProperties
}
