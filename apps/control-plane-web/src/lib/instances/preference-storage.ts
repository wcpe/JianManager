/**
 * 持久化成功后，存储中的删除或替换同样有效。只有读取失败、没有存储或
 * 写入未落盘时才沿用内存值。缓存原文，渲染期间相同的值不必重复反序列化。
 */
export function preferenceStorage<T>(fallback: T, normalize: (raw: unknown) => T) {
  const values = new Map<string, { value: T; raw?: string }>()

  function read(key: string): T {
    const cached = values.get(key)
    if (cached && cached.raw === undefined) return cached.value
    try {
      if (typeof localStorage === 'undefined') return cached?.value ?? fallback
      const raw = localStorage.getItem(key)
      if (raw === null) {
        values.delete(key)
        return fallback
      }
      if (cached?.raw === raw) return cached.value
      const value = normalize(JSON.parse(raw))
      values.set(key, { value, raw })
      return value
    } catch {
      return cached?.value ?? fallback
    }
  }

  function write(key: string, value: T) {
    try {
      const raw = JSON.stringify(value)
      localStorage.setItem(key, raw)
      values.set(key, { value, raw })
    } catch {
      values.set(key, { value })
    }
  }

  return { read, write }
}
