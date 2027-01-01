import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { useOnlinePlayers } from '@/api/players'
import { usePermissionsStore } from '@/stores/permissions'
import type { OnlinePlayersResult } from '@/lib/players/player'

export interface PresenceBot {
  name: string
  status: string
  username?: string
  instanceId: number
}

export function presenceIndex(data?: OnlinePlayersResult) {
  const byName = new Map<string, OnlinePlayersResult['players']>()
  for (const player of data?.players ?? []) {
    const key = player.name.toLowerCase()
    const current = byName.get(key) ?? []
    current.push(player)
    byName.set(key, current)
  }
  const backends = new Map(data?.backends?.map(b => [b.instanceId, b]))
  return (bot: PresenceBot) => {
    if (bot.status !== 'connected' && bot.status !== 'connecting') return null
    const key = (bot.username || bot.name.replace(/[^A-Za-z0-9_]/g, '').slice(0, 16)).toLowerCase()
    const matches = byName.get(key) ?? []
    const target = backends.get(bot.instanceId)
    if (bot.status === 'connecting' && !matches.length) return null
    if (!data) return { state: 'unknown' }
    if (matches.length > 1) return { state: 'ambiguous' }
    const actual = matches[0]
    if (actual) return {
      state: actual.instanceId === bot.instanceId ? 'arrived' : target ? 'elsewhere' : 'observed',
      name: actual.instanceName,
    }
    return { state: !target?.available || target.rosterIncomplete ? 'incomplete' : 'unseen' }
  }
}

/** 玩家名册是独立证据，连接回执本身无法证明进入了哪个子服。 */
export function useBotPresence(enabled: boolean) {
  const { t } = useTranslation()
  const read = usePermissionsStore(s => s.hasPerm('player.read') || s.hasPerm('instance.read'))
  const roster = useOnlinePlayers({ enabled: enabled && read })
  const lookup = useMemo(() => presenceIndex(read && !roster.isError ? roster.data : undefined), [read, roster.data, roster.isError])
  return (bot: PresenceBot) => {
    const result = lookup(bot)
    return result ? t('botPath.' + result.state, { name: result.name }) : ''
  }
}
