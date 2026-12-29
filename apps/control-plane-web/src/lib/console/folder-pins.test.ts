// @vitest-environment jsdom
/** @file folder-pins 单测：持久化结构、幂等增删、跨分组清理与订阅广播。 */
import { beforeEach, describe, expect, it, vi } from 'vitest'

import {
  FOLDER_PINS_KEY,
  getFolderPinIds,
  getFolderPins,
  isFolderPinned,
  pinInstanceToFolder,
  removeInstanceFromAllFolderPins,
  subscribeFolderPins,
  unpinInstanceFromFolder,
} from './folder-pins'

describe('folder-pins 持久化与幂等', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('按分组持久化并保留置顶顺序', () => {
    pinInstanceToFolder(10, 3)
    pinInstanceToFolder(10, 1)
    pinInstanceToFolder(20, 2)
    expect(getFolderPinIds(10)).toEqual([3, 1])
    expect(getFolderPinIds(20)).toEqual([2])
    expect(JSON.parse(localStorage.getItem(FOLDER_PINS_KEY) ?? '{}')).toEqual({ '10': [3, 1], '20': [2] })
  })

  it('重复置顶幂等：不重复追加、不改变顺序、不广播', () => {
    pinInstanceToFolder(10, 3)
    const listener = vi.fn()
    const unsubscribe = subscribeFolderPins(listener)
    pinInstanceToFolder(10, 3)
    expect(getFolderPinIds(10)).toEqual([3])
    expect(listener).not.toHaveBeenCalled()
    unsubscribe()
  })

  it('跨组拖放时一次替换旧置顶，保留目标顺序和其他实例，重复拖放不广播', () => {
    pinInstanceToFolder(10, 3)
    pinInstanceToFolder(10, 4)
    pinInstanceToFolder(20, 3)
    pinInstanceToFolder(30, 1)
    const before = getFolderPins()
    const observed: ReturnType<typeof getFolderPins>[] = []
    const unsubscribe = subscribeFolderPins(() => observed.push(getFolderPins()))
    try {
      pinInstanceToFolder(30, 3, 'move')
      pinInstanceToFolder(30, 3, 'move')
      expect(observed).toEqual([{ '10': [4], '30': [1, 3] }])
      expect(before).toEqual({ '10': [3, 4], '20': [3], '30': [1] })
    } finally {
      unsubscribe()
    }
  })

  it('拖回已置顶的分组会清理其他旧置顶，目标顺序不变', () => {
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ '10': [3], '20': [1, 3, 2] }))
    pinInstanceToFolder(20, 3, 'move')
    expect(getFolderPins()).toEqual({ '20': [1, 3, 2] })
  })

  it('取消置顶幂等：不存在是空操作；清空后移除分组键', () => {
    pinInstanceToFolder(10, 3)
    const listener = vi.fn()
    const unsubscribe = subscribeFolderPins(listener)
    unpinInstanceFromFolder(10, 999)
    expect(listener).not.toHaveBeenCalled()
    unpinInstanceFromFolder(10, 3)
    unpinInstanceFromFolder(10, 3)
    expect(listener).toHaveBeenCalledTimes(1)
    expect(getFolderPins()).toEqual({})
    expect(localStorage.getItem(FOLDER_PINS_KEY)).toBe('{}')
    unsubscribe()
  })

  it('写入会广播订阅方', () => {
    const listener = vi.fn()
    const unsubscribe = subscribeFolderPins(listener)
    pinInstanceToFolder(10, 3)
    expect(listener).toHaveBeenCalledTimes(1)
    unpinInstanceFromFolder(10, 3)
    expect(listener).toHaveBeenCalledTimes(2)
    unsubscribe()
  })

  it('跨分组清理：移除实例在所有分组中的置顶', () => {
    pinInstanceToFolder(10, 3)
    pinInstanceToFolder(10, 4)
    pinInstanceToFolder(20, 3)
    removeInstanceFromAllFolderPins(3)
    expect(getFolderPinIds(10)).toEqual([4])
    expect(getFolderPinIds(20)).toEqual([])
    expect(isFolderPinned(20, 3)).toBe(false)
    expect(isFolderPinned(10, 4)).toBe(true)
  })

  it('脏数据容错：非法结构/非整数 id/重复项被丢弃', () => {
    localStorage.setItem(FOLDER_PINS_KEY, JSON.stringify({ bad: [1], '10': [2, 2, -1, 'x', 3.5, 4], '20': 'nope' }))
    expect(getFolderPins()).toEqual({ '10': [2, 4] })
  })
})
