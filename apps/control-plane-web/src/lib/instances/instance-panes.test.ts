import { describe, expect, it } from 'vitest'
import { changePane, readSideTabs } from './instance-panes'
import { TAB_KEYS } from './instance-console-tabs'

describe('实例左右分栏', () => {
  it('过滤未知、重复和被能力画像隐藏的页签，不重复挂载左侧页签', () => {
    const params = new URLSearchParams('side=players,bot,terminal,bot,unknown,monitor')
    expect(readSideTabs(params, 'terminal', ['terminal', 'bot', 'monitor'])).toEqual(['bot', 'monitor'])
  })

  it('拖入当前页签后保留可用的左栏，切换右栏不影响左栏', () => {
    const original = new URLSearchParams('tab=bot&filter=abc')
    const split = changePane(original, 'bot', [], TAB_KEYS, 'right', 'bot')
    expect(split.get('tab')).toBe('terminal')
    expect(split.get('side')).toBe('bot')
    const both = changePane(split, 'terminal', ['bot'], TAB_KEYS, 'right', 'players')
    expect(both.get('side')).toBe('players,bot')
    const switchBack = changePane(both, 'terminal', ['players', 'bot'], TAB_KEYS, 'right', 'bot')
    expect(switchBack.get('side')).toBe('bot,players')
    const back = changePane(switchBack, 'terminal', ['bot', 'players'], TAB_KEYS, 'left', 'bot')
    expect(back.get('tab')).toBe('bot')
    expect(back.get('side')).toBe('players')
    const merged = changePane(back, 'bot', ['players'], TAB_KEYS, 'merge')
    expect(merged.toString()).toBe(original.toString())
  })

  it('移动监控或设置时，二级分区随页签一起移动，不污染另一个页签', () => {
    const original = new URLSearchParams('tab=monitor&section=metrics')
    const split = changePane(original, 'monitor', [], TAB_KEYS, 'right', 'monitor')
    expect(split.has('section')).toBe(false)
    expect(split.get('sideSection')).toBe('metrics')
    const back = changePane(split, 'terminal', ['monitor'], TAB_KEYS, 'left', 'monitor')
    expect(back.toString()).toBe(original.toString())
    const settings = changePane(split, 'terminal', ['monitor'], TAB_KEYS, 'right', 'settings')
    expect(settings.has('sideSection')).toBe(false)
  })

  it('拒绝移动最后一个左侧页签或不可见的页签', () => {
    const original = new URLSearchParams('tab=terminal&side=bot')
    for (const tab of ['terminal', 'plugins'] as const) {
      expect(changePane(original, 'terminal', ['bot'], ['terminal', 'bot'], 'right', tab).toString()).toBe(original.toString())
    }
  })
})
