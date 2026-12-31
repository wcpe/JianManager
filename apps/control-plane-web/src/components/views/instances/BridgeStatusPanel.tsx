import { useTranslation } from 'react-i18next'
import { AlertTriangle, Cable, Loader2, Radio } from 'lucide-react'

import { Badge } from '@jianmanager/ui/components/badge'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Panel } from '@jianmanager/ui/components/panel'
import { RefreshButton } from '@jianmanager/ui/components/refresh-button'
import { cn } from '@jianmanager/ui'
import type { BridgeStatus } from '@/api/bridge'
import { formatRelativeTime } from '@/lib/shared/relative-time'

/**
 * 桥线路状态面板（CP ↔ Worker ↔ 探针 这条线路本身的健康度）。
 *
 * **只渲染不解释**：这里所有数字描述的都是「线路」而非业务——
 * 连没连、重连几次、队列多深、丢了几帧、几个重载在途。
 * 组件不推断任何业务含义，也不把 `error` 当成请求失败。
 *
 * ## 为什么降级不当错误页
 *
 * 后端契约明确规定：探针未连/查询失败时仍回 200，把原因放在 `error` 字段。
 * 理由是「排障接口不该在你想查的东西恰好不在时返回错误，否则前端只能渲染成红框」。
 * 所以这里在降级时**继续显示最后已知数值**，只在顶部加一条降级提示。
 *
 * ## 为什么 droppedFrames 非零要标红
 *
 * 契约里写明「可靠事件不应丢弃」。丢弃意味着业务台会漏事件，
 * 而漏事件在下游表现为「对账对不上」这种极难定位的问题——
 * 所以它必须在发生的那一刻就可见，而不是等下游报障。
 *
 * 受控视图：不取数、不发请求；数据与刷新回调由外壳注入。
 */
export interface BridgeStatusPanelProps {
  /** 后端返回的桥状态（未加载完时为 undefined）。 */
  status?: BridgeStatus
  /** 首次加载中。 */
  loading?: boolean
  /** 刷新中（与首次加载分开：刷新时保留旧数据渲染，避免闪空白）。 */
  refreshing?: boolean
  /** 查询失败（权限 / 实例不存在这类硬失败；探针不可达走 `status.error`）。 */
  error?: boolean
  /** 刷新桥状态。 */
  onRefresh: () => void
  /** 外壳追加的尺寸约束。 */
  className?: string
}

/** 单个指标卡的展示单元。 */
function MetricCell({
  label,
  value,
  danger,
  hint,
}: {
  label: string
  value: string | number
  danger?: boolean
  hint?: string
}) {
  return (
    <div className="flex min-w-0 items-baseline justify-between gap-1 rounded-md bg-muted/45 px-2 py-1.5 sm:flex-col">
      <div className="text-[11px] uppercase tracking-wide text-muted-foreground">{label}</div>
      <div
        className={cn('truncate text-sm font-semibold tabular-nums sm:text-base', danger && 'text-destructive')}
        title={hint}
      >
        {value}
      </div>
    </div>
  )
}

export function BridgeStatusPanel({
  status,
  loading,
  refreshing,
  error,
  onRefresh,
  className,
}: BridgeStatusPanelProps) {
  const { t } = useTranslation()

  if (loading) {
    return (
      <Panel
        title={t('bridgeStatus.title')}
        className={className}
      >
        <div className="flex items-center gap-2 py-8 text-sm text-muted-foreground">
          <Loader2 className="size-4 animate-spin" />
          {t('common.loading')}
        </div>
      </Panel>
    )
  }

  if (error || !status) {
    return (
      <Panel
        title={t('bridgeStatus.title')}
        actions={<RefreshButton onClick={onRefresh} pending={refreshing} />}
        className={className}
      >
        <EmptyState icon={<Cable className="size-5" />} title={t('bridgeStatus.loadFailed')} />
      </Panel>
    )
  }

  const degraded = Boolean(status.error)
  const droppedBad = status.droppedFrames > 0

  return (
    <Panel
      title={t('bridgeStatus.title')}
      actions={<RefreshButton onClick={onRefresh} pending={refreshing} />}
      className={className}
    >
      <div className="space-y-2">
        {/* 连接态 + 版本 */}
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={status.connected ? 'default' : 'secondary'} className="gap-1">
            <Radio className={cn('size-3', status.connected && 'text-emerald-500')} />
            {status.connectionUnknown ? t('probe.connectionUnknown') : status.connected ? t('bridgeStatus.connected') : t('bridgeStatus.disconnected')}
          </Badge>
          {status.runningVersion ? (
            <Badge variant="outline" className="max-w-full break-all whitespace-normal">
              {t('bridgeStatus.probeVersion', { version: status.runningVersion })}
            </Badge>
          ) : null}
          {status.probeVersion ? (
            <Badge variant="outline">{t('bridgeStatus.protocolVersion', { version: status.probeVersion })}</Badge>
          ) : null}
          {status.fetchedAt ? (
            <span className="text-xs text-muted-foreground">
              {t('bridgeStatus.fetchedAt', { time: formatRelativeTime(status.fetchedAt) })}
            </span>
          ) : null}
        </div>

        {/* 降级提示：不是错误页，只在顶部说明原因 */}
        {degraded ? (
          <div className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-400">
            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
            <div>
              <div className="font-medium">{t('bridgeStatus.degraded')}</div>
              <div className="mt-0.5 break-all">{status.error}</div>
              <div className="mt-0.5 text-muted-foreground">{t('bridgeStatus.degradedHint')}</div>
            </div>
          </div>
        ) : null}

        {/* 指标卡 */}
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
          <MetricCell label={t('bridgeStatus.reconnectCount')} value={status.reconnectCount} />
          <MetricCell
            label={t('bridgeStatus.queueDepth')}
            value={status.queueDepth}
            hint={t('bridgeStatus.queueDepthHint')}
          />
          <MetricCell
            label={t('bridgeStatus.droppedFrames')}
            value={status.droppedFrames}
            danger={droppedBad}
            hint={t('bridgeStatus.droppedFramesHint')}
          />
          <MetricCell label={t('bridgeStatus.pendingReloads')} value={status.pendingReloads} />
        </div>

        {/* 丢弃帧异常说明 */}
        {droppedBad ? (
          <div className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
            <div>
              <div className="font-medium">{t('bridgeStatus.droppedAlert')}</div>
              <div className="mt-0.5">{t('bridgeStatus.droppedAlertHint')}</div>
            </div>
          </div>
        ) : null}

        {/* 断开原因 / 连接建立时刻 */}
        <div className="space-y-1 text-xs text-muted-foreground">
          {status.connectedSince ? (
            <div>
              {t('bridgeStatus.connectedSince', { time: formatRelativeTime(status.connectedSince) })}
            </div>
          ) : null}
          {status.lastDisconnectReason ? (
            <div className="break-all">
              {t('bridgeStatus.lastDisconnectReason', { reason: status.lastDisconnectReason })}
            </div>
          ) : null}
        </div>
      </div>
    </Panel>
  )
}

export default BridgeStatusPanel
