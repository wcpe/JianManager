import { useCallback, useMemo, useState } from 'react'
import { toast } from 'sonner'
import { useTranslation } from 'react-i18next'
import { TerminalPane as TerminalPaneImpl } from '@/components/views/console/TerminalPane'
import type { TerminalPaneProps as TerminalPanePropsFull } from '@/components/views/console/TerminalPane'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { useQueryClient } from '@tanstack/react-query'
import { instanceQueryOptions, useInstance, useInstanceLifecyclePending, useStartInstance } from '@/api/instances'
import { useNodes } from '@/api/nodes'
import { instanceLifecycleControls } from '@/lib/instances/instance-lifecycle-status'
import { useOnlinePlayers } from '@/api/players'
import { useTerminalToken } from '@/api/terminal'
import { usePermissionsStore } from '@/stores/permissions'
import { useConsoleHistory } from '@/lib/console/console-history'
import { terminalSessionManager } from '@/lib/console/terminal-session-manager'
import StoppedLogsView from './StoppedLogsView'

/** 
 * 对外 props（沿用原导出名）：接线层自己注入的字段从调用点口径里排除，
 * 调用点（WorkspaceCard / 控制台页面 / 沉浸 pane）只传原来那套 props，零改动。
 */
export type TerminalPaneProps = Omit<
  TerminalPanePropsFull,
  | 'status'
  | 'instanceName'
  | 'fetchToken'
  | 'onStartInstance'
  | 'isStarting'
  | 'isTokenLoading'
  | 'tokenError'
  | 'canAccessTerminal'
  | 'onlinePlayers'
  | 'onNotify'
  | 'historyBacktrack'
  | 'renderStoppedLogs'
>

/** 
 * 终端面板的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层注入：实例状态与名称、终端凭据的取数回调（每次连接前现取，
 * 一次性 token 复用会 401，见）、启动动作与其 pending、`terminal.access` 权限、
 * 在线玩家名册（补全的权威来源）、提示通道（复制/跳转回执接 toast）与历史回溯控制器
 * （内部走 DB 分页取数）。其余 props 原样透传。
 */
export default function TerminalPane({ instanceId, ...rest }: TerminalPaneProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { data: detail } = useInstance(instanceId)
  const instance = detail?.id === instanceId ? detail : undefined
  const status = instance?.status ?? ''
  const isStopped = status === 'STOPPED'
  // 切换实例时不沿用上一台的确认框，即使两台都处于停机状态。
  const [confirmId, setConfirmId] = useState<number | null>(null)
  // 仅在状态已知且非完全停机时请求 token：STOPPED 与状态未知都不发起 WS。
  const canAttach = !!status && !isStopped
  const { isLoading, error, refetch } = useTerminalToken(instanceId, 'write', canAttach)
  // 一次性 token 首连即被 CP 消费失效，重连必须现取新 token——故暴露拉取回调而非静态 token。
  const fetchToken = useCallback(async () => {
    const result = await refetch()
    const data = result.data
    if (!data?.wsUrl || !data.token) {
      throw new Error(result.error instanceof Error ? result.error.message : '获取终端令牌失败')
    }
    return { wsUrl: data.wsUrl, token: data.token }
  }, [refetch])
  const startInstance = useStartInstance()
  const canAccessTerminal = usePermissionsStore((s) => s.hasPerm('terminal.access'))
  const canOperate = usePermissionsStore((s) => s.hasPerm('instance.operate'))
  const { busy } = useInstanceLifecyclePending(instanceId)
  // 订阅工作区已有的节点列表，不为每个分屏再轮询整张表。
  const { data: nodes } = useNodes({ enabled: false })
  const offline = nodes?.find((node) => node.id === instance?.nodeId)?.status === 0
  const canStart = canAccessTerminal && canOperate && !busy && !startInstance.isPending
    && instanceLifecycleControls(instance, offline).start
  if (confirmId !== null && (!canStart || confirmId !== instanceId)) setConfirmId(null)

  // 在线名册：`/players` 是跨实例聚合，按本实例过滤属取数层职责。
  // 控制台输出解析出的 join/quit/list 名册在视图内做并集兜底，两路都不可得时补全退化但不报错。
  const { data: onlineData } = useOnlinePlayers()
  const onlinePlayers = useMemo(
    () => (onlineData?.players ?? []).filter((p) => p.instanceId === instanceId).map((p) => p.name),
    [onlineData, instanceId],
  )
  // 提示通道：视图只算文案，toast 由接线层发（包内视图不引 sonner）。
  const notify = useCallback((kind: 'success' | 'error' | 'info', message: string) => {
    if (kind === 'error') toast.error(message)
    else if (kind === 'info') toast.info(message)
    else toast.success(message)
  }, [])
  // 历史回溯接缝取自行缓冲的最早保留时刻（每次渲染现取）。
  const historyAnchorAt = terminalSessionManager.getHistoryAnchorAt(instanceId)
  const historyBacktrack = useConsoleHistory({ instanceId, anchorTime: historyAnchorAt })

  return (
    <>
      <TerminalPaneImpl
        instanceId={instanceId}
        {...rest}
        status={status}
        instanceName={instance?.name}
        fetchToken={fetchToken}
        isTokenLoading={isLoading}
        tokenError={error ? (error as Error).message : undefined}
        onStartInstance={canStart ? () => setConfirmId(instanceId) : undefined}
        isStarting={startInstance.isPending}
        canAccessTerminal={canAccessTerminal}
        onlinePlayers={onlinePlayers}
        onNotify={notify}
        historyBacktrack={historyBacktrack}
        renderStoppedLogs={({ instanceId: stoppedId, status: stoppedStatus }) => (
          <StoppedLogsView instanceId={stoppedId} status={stoppedStatus} />
        )}
      />
      <DangerConfirm
        open={confirmId === instanceId && canStart}
        title={t('danger.startInstanceTitle', { name: instance?.name ?? `#${instanceId}` })}
        description={t('danger.startInstanceDesc')}
        confirmLabel={t('instances.start')}
        pending={startInstance.isPending}
        onCancel={() => setConfirmId(null)}
        onConfirm={() => {
          setConfirmId(null)
          // 查询已更新而 React 尚未重绘的同一事件循环内也要再检查。
          const latest = client.getQueryData(instanceQueryOptions(instanceId).queryKey)
          const latestNodes = client.getQueryData<typeof nodes>(['nodes'])
          const nowOffline = latestNodes?.find((node) => node.id === latest?.nodeId)?.status === 0
          const { hasPerm } = usePermissionsStore.getState()
          if (confirmId !== instanceId || !canStart || latest?.id !== instanceId
            || !hasPerm('instance.operate') || !hasPerm('terminal.access')
            || !instanceLifecycleControls(latest, nowOffline).start) return
          startInstance.mutate(instanceId, {
            onError: (err) => toast.error(err instanceof Error ? err.message : '操作失败'),
          })
        }}
      />
    </>
  )
}
