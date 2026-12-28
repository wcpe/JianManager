export type { LogEntry, LogQueryParams } from '@/lib/console/console-log-types'

/** 仅在请求仍属于当前页面时下载，卸载或用户取消后不得偷偷交付附件。 */
export function downloadLogBlob(blob: Blob, prefix: string, signal?: AbortSignal): void {
  signal?.throwIfAborted()
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = `${prefix}-${new Date().toISOString().replace(/[:.]/g, '-')}.ndjson`
  anchor.click()
  // 等浏览器消费点击后再回收，避免真实浏览器中附件偶发为空。
  window.setTimeout(() => URL.revokeObjectURL(url), 0)
}

/** 对比完整原始行而非虚拟挂载行或展示映射；键顺序不影响内容身份。 */
export function sameLogItems(left: readonly unknown[], right: readonly unknown[]): boolean {
  const canonical = (value: unknown): string => {
    if (Array.isArray(value)) return `[${value.map(canonical).join(',')}]`
    if (value && typeof value === 'object') {
      return `{${Object.entries(value).filter(([, v]) => v !== undefined).sort(([a], [b]) => a.localeCompare(b))
        .map(([key, v]) => `${JSON.stringify(key)}:${canonical(v)}`).join(',')}}`
    }
    return JSON.stringify(value) ?? 'null'
  }
  return canonical(left) === canonical(right)
}
