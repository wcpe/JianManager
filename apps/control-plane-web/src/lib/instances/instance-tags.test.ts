/** @file 标签纯函数单测：分区、合并、保留 env:/region:/zone:、trim 与去重。 */
import { describe, expect, it } from 'vitest'
import {
  composeInstanceTags,
  editableTagsOf,
  isLockedTag,
  isReservedTag,
  lockedTagsOf,
  mergeEditedTags,
  partitionInstanceTags,
} from './instance-tags'

describe('实例标签纯函数', () => {
  it('已绑定的路由与命名空间不会被自由标签改写，也不补写环境别名', () => {
    const original = ['environment:prod', 'namespace:prod', 'blue']
    expect(editableTagsOf(original)).toEqual(['blue'])
    expect(mergeEditedTags(original, ['env:test', 'purpose:simulation', 'namespace:test', 'green']))
      .toEqual(['environment:prod', 'namespace:prod', 'green'])
    expect(isReservedTag(' Deployment :development')).toBe(true)
  })

  it('partitionInstanceTags：拆出环境、保留维度（region:/zone:）与自由标签，去空白去重', () => {
    const parts = partitionInstanceTags([
      ' env:prod ',
      '生产',
      'region:r1',
      'zone:z1',
      '生产',
      '  ',
      'survival',
      'region:r1',
    ])
    expect(parts.env).toBe('prod')
    expect(parts.locked).toEqual(['region:r1', 'zone:z1'])
    expect(parts.free).toEqual(['生产', 'survival'])
    expect(isReservedTag('env:dev')).toBe(true)
    expect(isReservedTag('region:r1')).toBe(true)
    expect(isReservedTag('zone:z1')).toBe(true)
    expect(isReservedTag('survival')).toBe(false)
    expect(isLockedTag('env:dev')).toBe(false)
    expect(isLockedTag('zone:z1')).toBe(true)
  })

  it('composeInstanceTags：环境在前、保留标签其次、自由标签随后并去重', () => {
    expect(
      composeInstanceTags({
        env: 'prod',
        locked: ['region:r1', 'zone:z1'],
        free: ['生产', 'region:r1', ' ', '生产', '新增'],
      }),
    ).toEqual(['env:prod', 'region:r1', 'zone:z1', '生产', '新增'])
  })

  it('editableTagsOf / lockedTagsOf：编辑器输入剔除 region:/zone:，保留 env: 与自由标签', () => {
    const tags = ['env:prod', 'region:r1', '生产', 'zone:z1']
    expect(editableTagsOf(tags)).toEqual(['env:prod', '生产'])
    expect(lockedTagsOf(tags)).toEqual(['region:r1', 'zone:z1'])
  })

  it('mergeEditedTags：保留原标签里的 region:/zone:，环境与自由标签以编辑结果为准', () => {
    const original = ['env:prod', 'region:r1', 'zone:z1', 'olds']
    // 编辑器回传：切换环境为 dev、移除 olds、新增 news。
    const merged = mergeEditedTags(original, ['env:dev', 'news'])
    expect(merged).toEqual(['env:dev', 'region:r1', 'zone:z1', 'news'])
  })

  it('mergeEditedTags：环境清空时只移除 env:，保留维度标签不受影响', () => {
    const original = ['env:prod', 'region:r1', '生存']
    expect(mergeEditedTags(original, ['生存', '新增'])).toEqual(['region:r1', '生存', '新增'])
  })
})
