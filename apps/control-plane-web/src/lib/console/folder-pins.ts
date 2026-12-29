/**
 * @file 文件夹内置顶（侧栏「按分组」树内每个分组的置顶实例）的本地偏好存储。
 *
 * 与全局收藏（`server-selector.favorites`）分开：文件夹内置顶属于侧栏的**组织偏好**，
 * 键沿用 `jm.sidebar.*` 约定，结构为 `Record<string, number[]>`（groupId → 实例 id 列表，
 * 数组顺序即置顶展示顺序）。写入后通过模块级订阅广播，`useSyncExternalStore` 的订阅方
 * 跨组件即时更新；未变化时不落盘、不广播，避免轮询期间订阅方空转重渲。
 */
import { useSyncExternalStore } from 'react'

/** 文件夹内置顶偏好的 localStorage 键。 */
export const FOLDER_PINS_KEY = 'jm.sidebar.folderPins'

/** groupId（字符串键）→ 置顶实例 id 列表（保留置顶顺序）。 */
export type FolderPins = Record<string, number[]>

const EMPTY: FolderPins = {}
const listeners = new Set<() => void>()
let cache: { raw: string | null; value: FolderPins } = { raw: null, value: EMPTY }

/** 解析持久化内容：丢弃脏键、非整数 id 与重复项；只保留非空列表。 */
function parse(raw: string | null): FolderPins {
  if (!raw) return EMPTY
  try {
    const value: unknown = JSON.parse(raw)
    if (!value || typeof value !== 'object' || Array.isArray(value)) return EMPTY
    const out: FolderPins = {}
    for (const [key, list] of Object.entries(value as Record<string, unknown>)) {
      if (!/^\d+$/.test(key) || !Array.isArray(list)) continue
      const ids: number[] = []
      for (const item of list) {
        if (typeof item !== 'number' || !Number.isInteger(item) || item <= 0) continue
        if (!ids.includes(item)) ids.push(item)
      }
      if (ids.length > 0) out[key] = ids
    }
    return out
  } catch {
    return EMPTY
  }
}

/** 读取当前文件夹内置顶映射（引用稳定，供 useSyncExternalStore 使用）。 */
export function getFolderPins(): FolderPins {
  const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(FOLDER_PINS_KEY)
  if (cache.raw === raw) return cache.value
  const value = parse(raw)
  cache = { raw, value }
  return value
}

function write(next: FolderPins): void {
  const raw = JSON.stringify(next)
  const current = typeof localStorage === 'undefined' ? null : localStorage.getItem(FOLDER_PINS_KEY)
  // 内容未变不落盘不广播（判据与 server-selection.ts 保持一致）。
  if (current === raw) {
    if (cache.raw !== raw) cache = { raw, value: next }
    return
  }
  if (typeof localStorage !== 'undefined') localStorage.setItem(FOLDER_PINS_KEY, raw)
  cache = { raw, value: next }
  for (const listener of listeners) listener()
}

/** 读取某分组内置顶的实例 id 列表（顺序即置顶顺序；不存在返回空数组）。 */
export function getFolderPinIds(groupId: number, pins: FolderPins = getFolderPins()): number[] {
  return pins[String(groupId)] ?? []
}

/** 判断实例是否已置顶到指定分组。 */
export function isFolderPinned(groupId: number, instanceId: number, pins: FolderPins = getFolderPins()): boolean {
  return getFolderPinIds(groupId, pins).includes(instanceId)
}

// 同一实例可能有多份历史置顶。只复制需要修改的列表，保留其他实例的顺序。
function withoutPins(pins: FolderPins, instanceId: number, exceptKey?: string): FolderPins {
  let next = pins
  for (const [key, list] of Object.entries(pins)) {
    if (key === exceptKey || !list.includes(instanceId)) continue
    if (next === pins) next = { ...pins }
    const rest = list.filter((id) => id !== instanceId)
    if (rest.length > 0) next[key] = rest
    else delete next[key]
  }
  return next
}

/** 普通置顶追加到组内末尾。跨组拖放一次更新来源和目标，避免中间状态和旧置顶抢占。 */
export function pinInstanceToFolder(groupId: number, instanceId: number, mode: 'add' | 'move' = 'add'): void {
  if (!Number.isInteger(groupId) || groupId <= 0) return
  if (!Number.isInteger(instanceId) || instanceId <= 0) return
  const pins = getFolderPins()
  const key = String(groupId)
  const list = pins[key] ?? []
  const next = mode === 'move' ? withoutPins(pins, instanceId, key) : pins
  if (list.includes(instanceId)) {
    if (next !== pins) write(next)
    return
  }
  write({ ...next, [key]: [...list, instanceId] })
}

/** 幂等：把实例从指定分组的置顶中移除（不存在则空操作；清空后移除该分组键）。 */
export function unpinInstanceFromFolder(groupId: number, instanceId: number): void {
  const pins = getFolderPins()
  const key = String(groupId)
  const list = pins[key]
  if (!list || !list.includes(instanceId)) return
  const nextList = list.filter((id) => id !== instanceId)
  const next: FolderPins = { ...pins }
  if (nextList.length === 0) delete next[key]
  else next[key] = nextList
  write(next)
}

/** 幂等：把实例从所有分组的文件夹置顶中移除（用于拖出置顶 / 聚合建组后的清理）。 */
export function removeInstanceFromAllFolderPins(instanceId: number): void {
  const pins = getFolderPins()
  const next = withoutPins(pins, instanceId)
  if (next !== pins) write(next)
}

/** 订阅文件夹内置顶变更；返回退订函数。 */
export function subscribeFolderPins(listener: () => void): () => void {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** 文件夹内置顶映射的响应式订阅（跨组件互通）。 */
export function useFolderPins(): FolderPins {
  return useSyncExternalStore(subscribeFolderPins, getFolderPins)
}
