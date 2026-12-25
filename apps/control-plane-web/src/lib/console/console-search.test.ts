import { describe, expect, it } from 'vitest'

import type { LogLine } from './console-log-line'
import { consoleLineCells, findConsoleMatches } from './console-search'

function makeLine(overrides: Partial<LogLine> = {}): LogLine {
  return {
    seq: 1,
    ts: '09:12:13',
    level: 'INFO',
    source: 'Server',
    body: '\u001b[32mReady\u001b[0m',
    raw: '[09:12:13] [Server/INFO]: Ready',
    kind: 'log',
    ...overrides,
  }
}

describe('console-search', () => {
  it('按可见列搜索并剥离 ANSI，命中下标与显示正文对齐', () => {
    const line = makeLine()

    expect(findConsoleMatches([line], 'ready')).toEqual([
      { seq: 1, lineIndex: 0, cell: 3, start: 0, end: 5 },
    ])
  })

  it('复用同一行对象的列缓存，避免每次查询重复清理 ANSI 和构建列', () => {
    const line = makeLine()

    expect(consoleLineCells(line)).toBe(consoleLineCells(line))
    expect(findConsoleMatches([line], 'ready')).toHaveLength(1)
    expect(findConsoleMatches([line], 'server')).toHaveLength(1)
    expect(consoleLineCells(line)).toEqual(['09:12:13', 'INFO', 'Server', 'Ready'])
  })

  it('同一列内按非重叠位置返回全部命中', () => {
    const line = makeLine({ body: 'banana' })

    expect(findConsoleMatches([line], 'an')).toEqual([
      { seq: 1, lineIndex: 0, cell: 3, start: 1, end: 3 },
      { seq: 1, lineIndex: 0, cell: 3, start: 3, end: 5 },
    ])
  })
})
