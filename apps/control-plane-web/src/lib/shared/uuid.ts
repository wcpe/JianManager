/**
 * 生成 RFC 4122 UUID v4。
 *
 * `crypto.randomUUID` 只在安全上下文可用；平台常被部署在内网 HTTP/IP 入口，
 * 因此不能把它当成必然存在。优先使用加密随机数，最后才退到 Math.random，
 * 保证幂等键生成本身不会比业务请求更早失败。
 */
export function newUUID(): string {
  const bytes = new Uint8Array(16)
  const c = globalThis.crypto
  if (c && typeof c.getRandomValues === 'function') {
    c.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  }
  bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x40
  bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80

  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0'))
  return `${hex.slice(0, 4).join('')}-${hex.slice(4, 6).join('')}-${hex.slice(6, 8).join('')}-${hex
    .slice(8, 10)
    .join('')}-${hex.slice(10, 16).join('')}`
}
