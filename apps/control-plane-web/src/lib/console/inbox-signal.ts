// A higher-priority item may temporarily displace a still-open incident.
// Remember a bounded set per viewer so the older toast is not replayed.
export function claimInboxSignal(storage: Storage, viewer: number, signal: string) {
  const key = 'inbox-seen:' + viewer
  const raw: unknown = JSON.parse(storage.getItem(key) ?? '[]')
  const seen = Array.isArray(raw) ? raw.filter(v => typeof v === 'string') : []
  if (seen.includes(signal)) return false
  storage.setItem(key, JSON.stringify([...seen.slice(-127), signal]))
  return true
}

export function inboxPath(href: string) {
  return /^\/[a-z][a-z0-9/-]*(?:\?[^\\\s#]*)?$/i.test(href) ? href : undefined
}
