import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { Users } from 'lucide-react'

import { cn } from '@jianmanager/ui'
import { Panel } from '@jianmanager/ui/components/panel'
import type { BackendStatus } from '@/lib/players/player'
import type { BcRegistration } from '@/components/views/console/BcSegment'

/** 在线玩家探针结果（结构化子集：只取本面板聚合所需字段）。 */
export interface BcOnlineSnapshot {
  /** 各后端的在线玩家（instanceId 为所属实例）。 */
  players: Array<{ instanceId: number; name: string }>
  /** 各后端探针可达性（不可达时玩家数未知）。 */
  backends: Pick<BackendStatus, 'instanceId' | 'available' | 'onlineCount' | 'rosterIncomplete'>[]
}

export interface BcPlayersPanelProps {
  /** 该代理的后端注册列表（外壳从 `/topology` 取数后按 instanceId 过滤）。 */
  registrations?: BcRegistration[]
  /** 在线玩家探针结果（外壳取数；未加载传 undefined）。 */
  online?: BcOnlineSnapshot
}

/** 
 * 跨服玩家分布 + 本代理已注册子服的在线总数（§2.2 块 2）。
 *
 * 由 `players` 能力在 **proxy 语义**下呈现（§2.3：backend 的 `players` = 单服实名名单，
 * proxy 的 `players` = 谁在哪个子服）。以该 proxy 的 `registrations` 为唯一真源聚合各后端在线玩家；
 * 探针不可达的子服显「未知」而非 0，且不计入总数。
 *
 * 单一归属：本面板只挂在 `players` 页签（proxy 形态），`bcTopology`（子服拓扑）页签不再重复渲染，
 * 避免同一面板被两个页签各挂一份。
 *
 * 受控视图：注册列表与在线探针结果由外壳注入（它已持有这两个查询），本视图不取数。
 */
export default function BcPlayersPanel({ registrations: input, online }: BcPlayersPanelProps) {
  const { t } = useTranslation()
  const registrations = useMemo(() => input ?? [], [input])
  const backendIds = useMemo(() => new Set(registrations.map((r) => r.backendId)), [registrations])

  // 跨服玩家：仅统计注册到本 proxy 的后端（按 instanceId 归属聚拢）。
  const playersByBackend = useMemo(() => {
    const map = new Map<number, string[]>()
    for (const p of online?.players ?? []) {
      if (!backendIds.has(p.instanceId)) continue
      const list = map.get(p.instanceId) ?? []
      list.push(p.name)
      map.set(p.instanceId, list)
    }
    return map
  }, [online?.players, backendIds])
  // 探针可能只给出抽样姓名，也可能仅给出人数。仅在名单完整时才允许从姓名数推算。
  const rows = useMemo(() => {
    const statuses = new Map(online?.backends.map(b => [b.instanceId, b]))
    const registered = new Map(registrations.map(r => [r.backendId, r]))
    return [...registered.values()].map(registration => {
      const backend = statuses.get(registration.backendId)
      const names = backend?.available ? playersByBackend.get(registration.backendId) ?? [] : []
      const count = backend?.available
        ? backend.onlineCount ?? (backend.rosterIncomplete ? undefined : names.length)
        : undefined
      const partial = backend?.available && (backend.rosterIncomplete || count !== names.length)
      return { registration, names, count, partial, unavailable: backend?.available === false }
    })
  }, [registrations, playersByBackend, online?.backends])
  const known = rows.filter(row => row.count !== undefined)
  const totalPlayers = known.reduce((sum, row) => sum + (row.count ?? 0), 0)
  const unavailableRegistered = rows.filter(row => row.unavailable).length
  const title = !known.length ? t('bc.playersTotalUnknown')
    : known.length + unavailableRegistered < rows.length ? t('bc.playersPartialTotal', { count: totalPlayers })
      : t('bc.playersTitle', { count: totalPlayers })

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-auto p-4" data-testid="bc-players-panel">
      {/* 跨服玩家分布 + 本代理已注册子服的在线总数；标题与说明显式标注口径
          （口径仅含本 proxy 已注册子服，不含探针不可达子服）。 */}
      <Panel title={title} data-testid="bc-players">
        {registrations.length === 0 ? (
          <p className="p-3 text-xs text-muted-foreground">{t('bc.noSubServers')}</p>
        ) : (
          <div className="space-y-2 p-3 text-xs">
            {unavailableRegistered > 0 && (
              <p className="text-muted-foreground" data-testid="bc-players-caveat">
                {t('bc.playersTotalCaveat', { count: unavailableRegistered })}
              </p>
            )}
            {rows.map(({ registration: r, names, count, partial, unavailable }) => (
              <div key={r.id} className="flex flex-wrap items-start gap-2">
                <span className="inline-flex min-w-0 max-w-full flex-[1_1_100%] items-center gap-1.5 text-muted-foreground sm:min-w-32 sm:flex-none">
                  <Users className="size-3.5" />
                  {r.backend?.name ?? `#${r.backendId}`}
                </span>
                {partial ? (
                  <span className="text-muted-foreground">{t('bc.playersPartial', { total: count ?? '—' })}</span>
                ) : count === undefined ? (
                  <span className="text-muted-foreground">{t(unavailable ? 'bc.playersUnknown' : 'bc.playersNoData')}</span>
                ) : count === 0 ? (
                  <span className="text-muted-foreground">{t('bc.playersNone')}</span>
                ) : null}
                {names.length > 0 && (
                  <span className="flex flex-wrap gap-1">
                    {names.map((n) => (
                      <span key={n} className={cn('rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]')}>
                        {n}
                      </span>
                    ))}
                  </span>
                )}
              </div>
            ))}
          </div>
        )}
      </Panel>
    </div>
  )
}
