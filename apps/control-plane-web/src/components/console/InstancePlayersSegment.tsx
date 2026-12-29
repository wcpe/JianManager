import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useBanPlayer, useBans, useKickPlayer, useOnlinePlayers, useUnbanPlayer, useWhitelist, useWhitelistAction } from '@/api/players'
import InstancePlayersSegmentView from '@/components/views/instances/InstancePlayersSegment'

/**
 * 实例「玩家」分区的应用接线层。
 *
 * 分区本体是受控视图（见 components/views）；本层取三份数据（在线聚合 / 封禁 / 白名单）、接五个动作
 * （踢/封/解封/白名单增删，scope 一律限定本实例）、把提示交给 toast。
 * 保留同路径的默认导出与同一套 props，调用点无需改动。
 */
export default function InstancePlayersSegment({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const { data: online, isLoading: onlineLoading, isError: onlineError, refetch: refetchOnline } = useOnlinePlayers()
  const { data: bans, isLoading: bansLoading } = useBans()
  const {
    data: whitelist,
    isLoading: whitelistLoading,
    isError: whitelistError,
    refetch: refetchWhitelist,
  } = useWhitelist(instanceId)

  const kick = useKickPlayer()
  const ban = useBanPlayer()
  const unban = useUnbanPlayer()
  const whitelistAction = useWhitelistAction(instanceId)

  return (
    <InstancePlayersSegmentView
      instanceId={instanceId}
      online={online}
      onlineLoading={onlineLoading}
      onlineError={onlineError}
      onRetryOnline={() => void refetchOnline()}
      bans={bans ?? []}
      bansLoading={bansLoading}
      whitelist={whitelist}
      whitelistLoading={whitelistLoading}
      whitelistError={whitelistError}
      onRetryWhitelist={() => void refetchWhitelist()}
      onKick={(payload) =>
        kick.mutateAsync({ name: payload.name, scope: { instanceId, reason: payload.reason } })
      }
      onBan={(payload) =>
        ban.mutateAsync({ name: payload.name, scope: { instanceId, reason: payload.reason } })
      }
      // 解封必须带当前实例作用域：后端按 scope 收敛台账，不带 scope 会
      // 把其他实例/网络中同名玩家的生效封禁一起标成已解除。
      onUnban={({ playerName, uuid }) => unban.mutateAsync({ name: playerName, recordUuid: uuid, scope: { instanceId } })}
      manageBansLink={<Link to="/players?tab=bans" className="text-xs text-primary hover:underline">{t('players.manageBans')}</Link>}
      onWhitelistAction={(payload) => whitelistAction.mutateAsync(payload).then(() => undefined)}
      notify={(kind, message) => {
        if (kind === 'success') toast.success(message)
        else toast.error(message)
      }}
    />
  )
}
