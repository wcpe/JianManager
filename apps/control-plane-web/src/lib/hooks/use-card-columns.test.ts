import { describe, expect, it } from 'vitest'
import { columnsForCardArea } from './use-card-columns'

describe('实例卡片按内容区排版', () => {
  it.each([[356, 1], [471, 1], [472, 2], [719, 3], [950, 3], [952, 4], [1800, 4]])(
    '宽 %i 时排列 %i 列，保留操作栏空间',
    (width, expected) => expect(columnsForCardArea(width, 8)).toBe(expected),
  )
})
