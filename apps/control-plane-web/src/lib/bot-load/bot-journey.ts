export interface JourneyStep {
  time: number
  instanceId: number
  action: 'login' | 'route' | 'join' | 'leave'
  alias?: string
}

// 只投影指定账号的连接事件，保留日志时间。代理发起转发与子服确认加入分别呈现。
export function botJourney(items: unknown[], name: string): JourneyStep[] {
  if (!/^[a-z0-9_]{1,16}$/i.test(name)) return []
  const backend = new RegExp('(?:^|\\]\\s*:?\\s*)' + name + ' (joined the game|lost connection:|left the game)', 'i')
  const proxy = new RegExp('\\[' + name + '(?:,[^\\]]+)?\\]\\s*<->\\s*(InitialHandler|ServerConnector \\[([a-z0-9_-]+)\\]) has connected', 'i')
  const steps = new Map<string, JourneyStep>()
  for (const item of items) {
    if (!item || typeof item !== 'object') continue
    const row = item as Record<string, unknown>
    const message = String(row.message ?? row._msg ?? '')
    const ref = String(row.log_source_id ?? row.source ?? '').match(/^inst:(\d+)\//)
    const instanceId = Number(ref?.[1] ?? row.instance_id ?? row.instanceId)
    const time = Date.parse(String(row.event_time_utc ?? row.eventTimeUTC ?? row.time ?? ''))
    if (!Number.isSafeInteger(instanceId) || instanceId < 1 || !Number.isFinite(time)) continue
    const server = message.match(backend)
    const hop = message.match(proxy)
    if (!server && !hop) continue
    const action = server ? (server[1]?.toLowerCase() === 'joined the game' ? 'join' : 'leave') : hop?.[2] ? 'route' : 'login'
    const alias = hop?.[2]
    steps.set([time, instanceId, action, alias].join('/'), { time, instanceId, action, alias })
  }
  const rank = { login: 0, leave: 1, route: 2, join: 3 }
  return [...steps.values()].sort((a, b) => a.time - b.time || rank[a.action] - rank[b.action])
}
