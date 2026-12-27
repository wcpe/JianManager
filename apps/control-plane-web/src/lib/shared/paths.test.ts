import { describe, it, expect } from 'vitest'
import {
  joinPath,
  parentDir,
  baseName,
  extName,
  breadcrumbs,
  isWithin,
  isValidName,
  resolveInstanceFileDeepLink,
} from './paths'

describe('joinPath', () => {
  it('joins dir and name; empty dir means root', () => {
    expect(joinPath('', 'a.txt')).toBe('a.txt')
    expect(joinPath('plugins', 'a.yml')).toBe('plugins/a.yml')
    expect(joinPath('a/b', 'c')).toBe('a/b/c')
  })
})

describe('parentDir', () => {
  it('returns parent or empty for root-level', () => {
    expect(parentDir('a.txt')).toBe('')
    expect(parentDir('plugins/a.yml')).toBe('plugins')
    expect(parentDir('a/b/c')).toBe('a/b')
  })
})

describe('baseName', () => {
  it('returns last segment', () => {
    expect(baseName('a.txt')).toBe('a.txt')
    expect(baseName('plugins/Essentials/config.yml')).toBe('config.yml')
  })
})

describe('extName', () => {
  it('returns lowercase extension without dot', () => {
    expect(extName('config.YML')).toBe('yml')
    expect(extName('server.properties')).toBe('properties')
    expect(extName('plugins/x.JSON')).toBe('json')
  })
  it('returns empty for no-ext or dotfiles', () => {
    expect(extName('README')).toBe('')
    expect(extName('.gitignore')).toBe('')
    expect(extName('Makefile')).toBe('')
  })
})

describe('breadcrumbs', () => {
  it('splits path into cumulative crumbs', () => {
    expect(breadcrumbs('')).toEqual([])
    expect(breadcrumbs('plugins')).toEqual([{ name: 'plugins', path: 'plugins' }])
    expect(breadcrumbs('plugins/Essentials')).toEqual([
      { name: 'plugins', path: 'plugins' },
      { name: 'Essentials', path: 'plugins/Essentials' },
    ])
  })
})

describe('isWithin', () => {
  it('detects containment; root contains all', () => {
    expect(isWithin('', 'anything/here')).toBe(true)
    expect(isWithin('a', 'a')).toBe(true)
    expect(isWithin('a', 'a/b')).toBe(true)
    expect(isWithin('a', 'ab')).toBe(false)
    expect(isWithin('a/b', 'a')).toBe(false)
  })
})

describe('isValidName', () => {
  it('rejects empty, dot, dotdot, and separators', () => {
    expect(isValidName('config.yml')).toBe(true)
    expect(isValidName('')).toBe(false)
    expect(isValidName('.')).toBe(false)
    expect(isValidName('..')).toBe(false)
    expect(isValidName('a/b')).toBe(false)
    expect(isValidName('a\\b')).toBe(false)
  })
})

describe('resolveInstanceFileDeepLink', () => {
  it('把根级文件 path 拆成根目录和待打开文件', () => {
    expect(resolveInstanceFileDeepLink('server.properties', null)).toEqual({
      initialDir: '',
      initialFile: 'server.properties',
    })
  })

  it('把嵌套文件 path 拆成父目录和完整文件路径', () => {
    expect(resolveInstanceFileDeepLink('plugins/Essentials/config.yml', null)).toEqual({
      initialDir: 'plugins/Essentials',
      initialFile: 'plugins/Essentials/config.yml',
    })
  })

  it('保留目录 path，并组合显式 file 参数', () => {
    expect(resolveInstanceFileDeepLink('plugins/Essentials', 'config.yml')).toEqual({
      initialDir: 'plugins/Essentials',
      initialFile: 'plugins/Essentials/config.yml',
    })
    expect(resolveInstanceFileDeepLink('plugins', null)).toEqual({ initialDir: 'plugins' })
  })

  it('末尾分隔符明确表示目录，显式文件仍相对于带点目录解析', () => {
    expect(resolveInstanceFileDeepLink('plugins/Sample.v2/', null)).toEqual({ initialDir: 'plugins/Sample.v2' })
    expect(resolveInstanceFileDeepLink('plugins\\.hidden\\', '')).toEqual({ initialDir: 'plugins/.hidden' })
    expect(resolveInstanceFileDeepLink('plugins/Sample.v2/', 'LICENSE')).toEqual({
      initialDir: 'plugins/Sample.v2',
      initialFile: 'plugins/Sample.v2/LICENSE',
    })
  })

  it('空 path/file 回到根目录且不打开文件', () => {
    expect(resolveInstanceFileDeepLink('', '')).toEqual({ initialDir: '' })
    expect(resolveInstanceFileDeepLink(null, undefined)).toEqual({ initialDir: '' })
  })
})
