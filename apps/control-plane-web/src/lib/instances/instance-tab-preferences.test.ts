import { afterEach, beforeEach, vi, describe, expect, it } from 'vitest'

import {
  DEFAULT_INSTANCE_TAB_PREFERENCES,
  buildInstanceConsolePath,
  readInstanceTabPreferences,
  resolveInstanceTab,
  setInstanceTabOrder,
  writeInstanceTabPreferences,
  type InstanceTabPreferences,
} from './instance-tab-preferences'
import { TAB_KEYS, type TabKey } from './instance-console-tabs'

const store = new Map<string, string>()
beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => void store.set(key, String(value)),
    removeItem: (key: string) => void store.delete(key),
    clear: () => store.clear(),
  })
})
afterEach(() => {
  vi.unstubAllGlobals()
  store.clear()
})

const allTabs: TabKey[] = [...TAB_KEYS]

function preferences(overrides: Partial<InstanceTabPreferences> = {}): InstanceTabPreferences {
  return { ...DEFAULT_INSTANCE_TAB_PREFERENCES, ...overrides }
}

describe('实例页签偏好解析', () => {
  it('显式 ?tab= 优先于 fixed/follow-last 偏好', () => {
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams('tab=players&keep=1'),
      preferences: preferences({ mode: 'fixed', fixedTab: 'monitor', lastTab: 'terminal' }),
      visibleTabs: allTabs,
    })).toBe('players')
  })

  it('裸实例 URL 按 follow-last 使用当前用户的上次页签', () => {
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams(),
      preferences: preferences({ mode: 'follow-last', lastTab: 'monitor' }),
      visibleTabs: allTabs,
    })).toBe('monitor')
  })

  it('裸实例 URL 按 fixed 使用固定页签', () => {
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams(),
      preferences: preferences({ mode: 'fixed', fixedTab: 'players', lastTab: 'monitor' }),
      visibleTabs: allTabs,
    })).toBe('players')
  })

  it('显式或偏好页签不在能力集合时安全回退概览', () => {
    const visibleTabs: TabKey[] = ['overview', 'terminal', 'resource']
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams('tab=players'),
      preferences: preferences(),
      visibleTabs,
    })).toBe('overview')
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams(),
      preferences: preferences({ mode: 'fixed', fixedTab: 'players' }),
      visibleTabs,
    })).toBe('overview')
  })

  it('旧监控类页签和 seg=env/config 深链归一到当前页签', () => {
    const tabs: TabKey[] = [...TAB_KEYS]
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams('tab=env'),
      preferences: preferences({ mode: 'fixed', fixedTab: 'terminal' }),
      visibleTabs: tabs,
    })).toBe('settings')
    for (const tab of ['metrics', 'process', 'health'] as const) {
      expect(resolveInstanceTab({
        searchParams: new URLSearchParams(`tab=${tab}`),
        preferences: preferences({ mode: 'fixed', fixedTab: 'terminal' }),
        visibleTabs: tabs,
      })).toBe('monitor')
    }
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams('seg=env'),
      preferences: preferences({ mode: 'fixed', fixedTab: 'terminal' }),
      visibleTabs: tabs,
    })).toBe('settings')
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams('tab=resource&seg=config'),
      preferences: preferences({ mode: 'fixed', fixedTab: 'terminal' }),
      visibleTabs: tabs,
    })).toBe('settings')
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams('tab=resource&seg=files'),
      preferences: preferences({ mode: 'fixed', fixedTab: 'terminal' }),
      visibleTabs: tabs,
    })).toBe('resource')
    expect(resolveInstanceTab({
      searchParams: new URLSearchParams(),
      preferences: preferences({ mode: 'fixed', fixedTab: 'process' }),
      visibleTabs: tabs,
    })).toBe('monitor')
  })

  it('偏好按用户隔离，非法存储值回到安全默认值', () => {
    writeInstanceTabPreferences(7, { ...DEFAULT_INSTANCE_TAB_PREFERENCES, mode: 'fixed', fixedTab: 'players', lastTab: 'monitor' })
    writeInstanceTabPreferences(8, { ...DEFAULT_INSTANCE_TAB_PREFERENCES, mode: 'follow-last', fixedTab: 'overview', lastTab: 'terminal' })

    expect(readInstanceTabPreferences(7)).toEqual({ ...DEFAULT_INSTANCE_TAB_PREFERENCES, mode: 'fixed', fixedTab: 'players', lastTab: 'monitor' })
    expect(readInstanceTabPreferences(8)).toEqual({ ...DEFAULT_INSTANCE_TAB_PREFERENCES, mode: 'follow-last', fixedTab: 'overview', lastTab: 'terminal' })

    localStorage.setItem('jm.instances.consoleTabPreferences.v1.user.9', JSON.stringify({ mode: 'bad', fixedTab: 'ghost', lastTab: 'ghost' }))
    expect(readInstanceTabPreferences(9)).toEqual(DEFAULT_INSTANCE_TAB_PREFERENCES)
  })

  it('旧监控页签偏好归一监控并去重，env 顺序迁移到设置', () => {
    localStorage.setItem('jm.instances.consoleTabPreferences.v1.user.10', JSON.stringify({
      mode: 'fixed',
      fixedTab: 'process',
      lastTab: 'health',
      tabOrder: ['config', 'env', 'overview', 'metrics', 'process', 'health'],
    }))
    expect(readInstanceTabPreferences(10)).toEqual(expect.objectContaining({
      mode: 'fixed',
      fixedTab: 'monitor',
      lastTab: 'monitor',
    }))
    expect(readInstanceTabPreferences(10).tabOrder.slice(0, 4)).toEqual(['config', 'settings', 'overview', 'monitor'])
    expect(readInstanceTabPreferences(10).tabOrder.filter((tab) => tab === 'monitor')).toHaveLength(1)
    expect(readInstanceTabPreferences(10).tabOrder).toEqual(expect.arrayContaining(['config', 'settings', 'monitor']))
  })

  it('页签顺序独立持久化，缺省或新增页签自动补齐', () => {
    const current = readInstanceTabPreferences(11)
    const next = setInstanceTabOrder(11, current, ['terminal', 'overview'])
    const loaded = readInstanceTabPreferences(11)
    expect(loaded.tabOrder.slice(0, 2)).toEqual(['terminal', 'overview'])
    expect(new Set(loaded.tabOrder).size).toBe(TAB_KEYS.length)
    expect(next.tabOrder).toContain('settings')
  })

  it('跨实例入口只从实例控制台继承 query，并保持 tab 之外的参数', () => {
    expect(buildInstanceConsolePath(9, '/instances/1', '?tab=terminal&side=settings&sideSection=env', ['bot']))
      .toBe('/instances/9?tab=terminal&side=bot')
    expect(buildInstanceConsolePath(9, '/instances/1', '?tab=terminal&side=bot')).toBe('/instances/9?tab=terminal')
    expect(buildInstanceConsolePath(9, '/instances/1', '?tab=players&keep=1')).toBe('/instances/9?tab=players&keep=1')
    expect(buildInstanceConsolePath(9, '/instances/1/files', '?tab=resource&seg=env')).toBe('/instances/9')
    expect(buildInstanceConsolePath(9, '/instances', '?status=RUNNING')).toBe('/instances/9')
  })
})

it('清空存储后新开的实例回到默认入口', () => {
  writeInstanceTabPreferences(35, preferences({ lastTab: 'monitor' }))
  localStorage.clear()
  expect(readInstanceTabPreferences(35)).toEqual(DEFAULT_INSTANCE_TAB_PREFERENCES)
})

it('存储可读但配额耗尽时保留刚选择的页签', () => {
  writeInstanceTabPreferences(36, preferences({ lastTab: 'monitor' }))
  vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('quota') })
  const next = preferences({ lastTab: 'players' })
  writeInstanceTabPreferences(36, next)
  expect(readInstanceTabPreferences(36)).toEqual(next)
})
