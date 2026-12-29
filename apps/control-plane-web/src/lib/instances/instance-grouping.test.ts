import { describe, expect, it } from 'vitest'

import { envOf, freeTagsOf } from './instance-grouping'

describe('实例环境与技术标签解析', () => {
  it('兼容 env: 与旧版 environment: 前缀', () => {
    expect(envOf({ tags: '["env:prod","自由"]' })).toBe('prod')
    expect(envOf({ tags: '["environment:dev","namespace:dev"]' })).toBe('dev')
  })

  it('混合导入时优先使用有效的标准环境标签，空值不遮挡有效标签', () => {
    expect(envOf({ tags: '["environment:dev","env:prod"]' })).toBe('prod')
    expect(envOf({ tags: '["env: ","environment:test"]' })).toBe('test')
  })

  it('自由标签不重复展示环境/命名空间技术元数据', () => {
    expect(freeTagsOf({ tags: '["environment:dev","namespace:dev","自由"]' })).toEqual(['自由'])
  })
})
