import { useTranslation } from 'react-i18next'
import { Server } from 'lucide-react'
import type { ReactNode } from 'react'
import { instanceStatusLevel } from '@jianmanager/ui'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { Panel } from '@jianmanager/ui/components/panel'

/** 代理内一条后端注册（结构化子集，取渲染所需字段）。 */
export interface BcRegistration {
  id: number
  backendId: number
  alias?: string
  enabled: boolean
  backend?: {
    name: string
    status: string
    serverPort: number
  }
}

export interface BcSegmentProps {
  /** 
   * 该代理的后端注册列表（外壳从 `/topology` 取数后按 instanceId 过滤后注入）。
   * 未加载时传 undefined。
   */
  registrations?: BcRegistration[]
  actions?: ReactNode
  /** 
   * 渲染子服链接（外壳注入）。包内不依赖路由库——它从不 import `react-router`，
   * 需要跳转的地方一律由外壳给渲染函数。
   */
  renderBackendLink: (args: { backendId: number; name: string }) => ReactNode
}

/** 
 * BC 代理「子服拓扑」分段——不写死 BC 名，由画像 `bcTopology` 能力驱动。
 *
 * 单一归属（minor 5）：本分段只承载 **子服列表 + 各自状态**。跨服玩家分布归 `players`
 * 页签（`BcPlayersPanel`），BC 自身运行指标归 `process` 页签（`ProcessPanel`），
 * `config.yml` 归 `config` 页签（`GenericConfigSegment`）——每个子面板只在一个页签渲染，
 * 不再在同一实例的两个页签里各挂一份（避免重复拉取与重复 DOM）。
 *
 * 子服列表以 `/topology` 的该 proxy `registrations` 为**唯一真源**（与拓扑/注册页同源，
 * 避免「详情页说的子服」与「拓扑页画的连线」两份数据漂移）。
 *
 * 受控视图：注册列表由外壳注入（它已持有 topology 查询），本视图不取数。
 */
export default function BcSegment({ registrations: input, actions, renderBackendLink }: BcSegmentProps) {
  const { t } = useTranslation()
  const registrations = input ?? []

  return (
    <div className="flex min-w-0 flex-1 flex-col gap-2" data-testid="bc-segment">
      <dl className="grid grid-cols-3 gap-2">
        {[
          [t('instanceOps.assigned'), registrations.length],
          [t('instanceOps.available'), registrations.filter((item) => item.enabled).length],
          [t('instanceOps.live'), registrations.filter((item) => item.backend?.status === 'RUNNING').length],
        ].map(([label, count]) => (
          <div key={label} className="rounded-md border bg-card p-2.5">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="mt-1 text-base font-semibold tabular-nums">{count}</dd>
          </div>
        ))}
      </dl>
      {/* 子服列表 + 各自状态（唯一真源：registrations）。 */}
      <Panel title={t('bc.subServers')} actions={actions} icon={<Server className="size-4" />} data-testid="bc-subservers">
        {registrations.length === 0 ? (
          <div className="space-y-2 py-4 text-center text-sm">
            <p>{t('bc.noSubServers')}</p>
            {actions && <p className="text-xs text-muted-foreground">{t('instanceOps.routeHint')}</p>}
          </div>
        ) : (
          <ul className="divide-y">
            {registrations.map((r) => {
              const b = r.backend
              return (
                <li key={r.id} className="flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
                  <Server className="size-3.5 shrink-0 text-muted-foreground" />
                  {renderBackendLink({ backendId: r.backendId, name: b?.name ?? `#${r.backendId}` })}
                  {r.alias && <span className="min-w-0 break-words text-muted-foreground">({r.alias})</span>}
                  {b && (
                    <StatusBadge
                      level={instanceStatusLevel(b.status)}
                      label={t(`instances.${b.status.toLowerCase()}`, b.status)}
                      className="sm:ml-auto"
                    />
                  )}
                  {b && b.serverPort > 0 && <span className="font-mono tabular-nums text-muted-foreground">:{b.serverPort}</span>}
                  {!r.enabled && (
                    <span className="rounded border px-1.5 py-0.5 text-[10px] text-muted-foreground">{t('common.disabled')}</span>
                  )}
                </li>
              )
            })}
          </ul>
        )}
      </Panel>
    </div>
  )
}
