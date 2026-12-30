import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Bot, Coffee, ScrollText, Settings2 } from 'lucide-react'
import { Panel } from '@jianmanager/ui/components/panel'
import { Button } from '@jianmanager/ui/components/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import {
  ScrollableDialogBody,
  scrollableDialogContentClass,
} from '@jianmanager/ui/components/scrollable-dialog'
import { Segments, Segment } from '@jianmanager/ui/components/layout'
import { useNodeJDKsWithRefs, useDeleteJDK, useUpdateJDK } from '@/api/jdks'
import {
  useLogRuntime,
  isUnsupportedLogRuntime,
  useApprovedLogAssets,
  useControlLogRuntime,
  useInstallLogAsset,
  useUploadLogAsset,
  deriveLogDiskPct,
  deriveLogDiskLimitBytes,
  lastValue,
  LOG_VL_DISK_USED,
  LOG_VL_DISK_LIMIT,
  LOG_VL_DISK_PCT,
  LOG_VL_PARTITIONS,
  LOG_VL_ROWS_DROPPED,
  type LogVLMetricSeries,
} from '@/api/logRuntime'
import { useMetricSeries } from '@/api/metrics'
import { buildRuntimeInventory, type RuntimeInventoryRow } from '@/lib/nodes/runtime-inventory'
import { evaluateReadiness, type ReadinessActionKey } from '@/lib/nodes/runtime-readiness'
import type { RuntimeSub } from '@/lib/nodes/runtime-sub'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { RuntimeReadinessStrip } from '@/components/views/nodes/RuntimeReadinessStrip'
import { RuntimeInventoryTable } from '@/components/views/nodes/RuntimeInventoryTable'
import { RuntimeAddDrawer, type RuntimeAddTab } from '@/components/nodes/RuntimeAddDrawer'
import { LogRuntimeFlow, type LogRuntimeInstanceView } from '@/components/views/nodes/LogRuntimeFlow'
import NodeMcbotRuntime from './NodeMcbotRuntime'
import NodeLogAcqPanel from '@/components/logs/NodeLogAcqPanel'
import type { NodeInfo } from '@/lib/nodes/node-types'

/** 节点保留 JDK 清单、日志平台和采集规则，日志指标只在对应分区轮询。 */
/** 就绪带默认指标窗口（与节点概览一致：24h）。 */
const READINESS_RANGE = '24h' as const

export interface NodeRuntimeWorkspaceProps {
  node: NodeInfo
  sub: RuntimeSub
  onSub: (next: RuntimeSub) => void
}

export default function NodeRuntimeWorkspace({ node, sub, onSub }: NodeRuntimeWorkspaceProps) {
  const { t } = useTranslation()
  const online = node.status === 1

  const jdksQ = useNodeJDKsWithRefs(node.id)
  const logQ = useLogRuntime(node.id, sub === 'log')
  const assetsQ = useApprovedLogAssets(sub === 'log')
  const logUnsupported = isUnsupportedLogRuntime(logQ.error)
  const logStatus = logUnsupported
    ? t('nodes.logNotManaged')
    : logQ.isError || assetsQ.isError ? t('nodes.runtimeReadError') : undefined
  const jdkStatus = jdksQ.isError ? t('nodes.runtimeReadError') : undefined

  // 日志存储指标（只在日志 sub 需要；就绪带在其它 sub 用缓存值即可，故这里也只在 log 打开）。
  const metricsQ = useMetricSeries({
    scope: 'node',
    targetId: node.uuid,
    range: READINESS_RANGE,
    metrics: [
      LOG_VL_DISK_USED,
      LOG_VL_DISK_LIMIT,
      LOG_VL_DISK_PCT,
      LOG_VL_PARTITIONS,
      LOG_VL_ROWS_DROPPED,
    ],
    enabled: sub === 'log',
  })

  const logSeries = (metricsQ.data?.series ?? []) as LogVLMetricSeries[]
  const logDiskPct = deriveLogDiskPct(logSeries)
  const logDiskUsed = lastValue(logSeries, LOG_VL_DISK_USED)
  // 上限只在「字节口径」下有意义：百分比部署时 limit 的 unit 是 pct（值如 95），
  // 由 deriveLogDiskLimitBytes 按 unit 区分，磁盘 >=100% 时依然保留字节上限显示。
  const logDiskLimit = deriveLogDiskLimitBytes(logSeries)
  const logPartitions = sub === 'log' ? lastValue(logSeries, LOG_VL_PARTITIONS) : null
  const logRowsDropped = sub === 'log' ? lastValue(logSeries, LOG_VL_ROWS_DROPPED) : null
  // 趋势：把 pct 序列点摊成数组给 Sparkline（无 pct 时用 used 字节，曲线形状仍有意义）。
  const logTrend = (() => {
    const key = logDiskPct != null ? LOG_VL_DISK_PCT : LOG_VL_DISK_USED
    const s = logSeries.find((x) => x.metricKey === key)
    return (s?.points ?? []).map((pt) => pt.avg).filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
  })()

  const normalizedArch = node.arch.toLowerCase() === 'x64' ? 'amd64' : node.arch.toLowerCase()
  const approvedAsset = (assetsQ.data ?? []).find(
    (a) => a.os === node.os.toLowerCase() && a.arch === normalizedArch,
  )

  const readiness = useMemo(
    () =>
      evaluateReadiness({
        nodeOnline: online,
        logStatus,
        jdkStatus,
        jdks: jdksQ.data?.map((j) => ({ managed: j.managed, majorVersion: j.majorVersion, refCount: j.refCount })),
        logRuntime: logQ.data ?? null,
        logAssetCached: approvedAsset?.cached,
        logDiskPct,
        logDiskUsedBytes: logDiskUsed,
        loaded: {
          jdks: !jdksQ.isLoading && !jdksQ.isError,
          log: !logQ.isLoading && !logQ.isError && !assetsQ.isLoading && !assetsQ.isError,
        },
      }),
    [
      online,
      logStatus,
      jdkStatus,
      jdksQ.data,
      jdksQ.isLoading,
      jdksQ.isError,
      logQ.data,
      logQ.isLoading,
      logQ.isError,
      assetsQ.isLoading,
      assetsQ.isError,
      approvedAsset?.cached,
      logDiskPct,
      logDiskUsed,
    ],
  )

  // ── 运行时资产 ──
  const delJDK = useDeleteJDK(node.id)
  const updateJDK = useUpdateJDK(node.id)
  const [addOpen, setAddOpen] = useState(false)
  const [addTab, setAddTab] = useState<RuntimeAddTab>('jdk')
  const [editing, setEditing] = useState<RuntimeInventoryRow | null>(null)
  const [pendingDelete, setPendingDelete] = useState<RuntimeInventoryRow | null>(null)
  const [logAcqOpen, setLogAcqOpen] = useState(false)

  const inventory = useMemo(() => buildRuntimeInventory(jdksQ.data ?? [], []), [jdksQ.data])

  // ── 日志平台 ──
  const control = useControlLogRuntime(node.id)
  const installAsset = useInstallLogAsset(node.id)
  const uploadAsset = useUploadLogAsset()

  /*
    【为什么删掉了 canMigrate】迁移分区（HOT→COLD）随冷热双层废除已无业务语义：
    后端 migrator 要求 target_tier=cold，而 cold 层不再存在。原先的平台管理员门禁
    只为这一个动作存在，动作移除后门禁一并移除。归档回灌仍保留在应急区，
    它有自己的 worker 侧 capability 判定（未装配时后端明确拒绝）。
  */

  /*
    后端只返回唯一的受管实例（冷热双层 2026-10-29 已废除），所以直接映射全部实例，
    不做 hot/cold/rehydrate 的分层展开。容量指标是**节点级**的（整个 VL 数据目录），
    与实例一一对应，正好可以挂在这一张卡上。
  */
  const logInstances: LogRuntimeInstanceView[] = (logQ.data?.instances ?? []).map((inst) => ({
    namespace: inst.namespace,
    state: inst.state,
    health_ok: inst.health_ok,
    query_ready: inst.query_ready,
    partition_recovery_complete: inst.partition_recovery_complete,
    listen_addr: inst.listen_addr,
    asset_tag: inst.asset_tag,
    last_error: inst.last_error,
    diskUsedBytes: logDiskUsed,
    diskPct: logDiskPct,
    diskLimitBytes: logDiskLimit,
    diskTrend: logTrend,
    partitions: logPartitions,
    rowsDropped: logRowsDropped,
  }))

  const errMsg = (err: unknown, fallback: string) =>
    (err as { response?: { data?: { message?: string } } })?.response?.data?.message || fallback

  /** 就绪带上的主行动：按 key 落到对应的 sub 或直接触发动作。 */
  const handleReadinessAction = (key: ReadinessActionKey) => {
    switch (key) {
      case 'installJDK':
      case 'registerJDK':
        setAddTab(key === 'registerJDK' ? 'register' : 'jdk')
        setAddOpen(true)
        break
      case 'scanRuntimes':
        setAddTab('scan')
        setAddOpen(true)
        break
      case 'dispatchLogAsset':
      case 'startLogRuntime':
      case 'openLogStorage':
        onSub('log')
        break
      case 'openLogAcq':
        onSub('logAcq')
        break
    }
  }

  const submitDelete = async () => {
    const row = pendingDelete
    if (!row) return
    try {
      await delJDK.mutateAsync(row.id)
      toast.success(t('nodes.runtimeLib.deleted', '运行时已删除'))
      setPendingDelete(null)
    } catch (err) {
      toast.error(errMsg(err, t('nodes.runtimeLib.deleteFailed', '删除失败')))
    }
  }

  return (
    <div className="space-y-3">
      <RuntimeReadinessStrip items={readiness} onAction={handleReadinessAction} />

      {/* 二级 Segments：一件事一个 sub。 */}
      <Segments aria-label={t('nodes.runtime.sections', '运行时分段')}>
        <Segment active={sub === 'inventory'} onClick={() => onSub('inventory')} data-testid="runtime-sub-inventory">
          <Coffee className="mr-1 inline size-3.5" aria-hidden />
          {t('nodes.runtime.sub.inventory', '运行时资产')}
        </Segment>
        <Segment active={sub === 'log'} onClick={() => onSub('log')} data-testid="runtime-sub-log">
          <ScrollText className="mr-1 inline size-3.5" aria-hidden />
          {t('nodes.runtime.sub.log', '日志平台')}
        </Segment>
        <Segment active={sub === 'logAcq'} onClick={() => onSub('logAcq')} data-testid="runtime-sub-logAcq">
          <Settings2 className="mr-1 inline size-3.5" aria-hidden />
          {t('nodes.runtime.sub.logAcq', '采集规则')}
        </Segment>
        <Segment active={sub === 'mcbot'} onClick={() => onSub('mcbot')} data-testid="runtime-sub-mcbot">
          <Bot className="mr-1 inline size-3.5" aria-hidden />
          {t('nodes.runtime.mcbot.title')}
        </Segment>
      </Segments>

      {sub === 'mcbot' && <NodeMcbotRuntime key={node.id} node={node} />}
      {sub === 'inventory' && (
        <Panel title={t('nodes.runtime.inventoryTitle', '运行时清单')}>
          {jdksQ.isError ? (
            <Button type="button" variant="outline" onClick={() => void jdksQ.refetch()}>{t('nodes.retryInventory')}</Button>
          ) : <RuntimeInventoryTable
            rows={inventory}
            isLoading={jdksQ.isLoading}
            onOpenInstall={() => {
              setAddTab('jdk')
              setAddOpen(true)
            }}
            onOpenScan={() => {
              setAddTab('scan')
              setAddOpen(true)
            }}
            onEdit={(row) => {
              if (row.type === 'jdk') setEditing(row)
            }}
            onDelete={(row) => setPendingDelete(row)}
            onCopyPath={(p) => {
              void copyToClipboard(p).then((ok) => {
                if (ok) toast.success(t('artifactCache.pathCopied', '路径已复制'))
                else toast.error(t('common.copyFailed', '复制失败'))
              })
            }}
          />}
        </Panel>
      )}

      {sub === 'log' && (
        <Panel title={t('logsRuntime.title', '日志平台运行时')}>
          <LogRuntimeFlow
            view={{
              os: node.os,
              arch: normalizedArch,
              online,
              instances: logInstances,
              assetCached: !!approvedAsset?.cached,
              assetTag: approvedAsset?.tag,
              assetSha: approvedAsset?.executableSha256,
              unsupported: logUnsupported,
              error: logQ.isError && !logUnsupported ? errMsg(logQ.error, t('logsRuntime.opFailed', '操作失败')) : null,
            }}
            busy={control.isPending || installAsset.isPending || uploadAsset.isPending}
            pending={{
              upload: uploadAsset.isPending,
              install: installAsset.isPending,
              control: control.isPending,
            }}
            fetching={logQ.isFetching}
            onRefresh={() => {
              void logQ.refetch()
              void assetsQ.refetch()
              void metricsQ.refetch()
            }}
            onUpload={(file) => {
              void uploadAsset
                .mutateAsync({ os: node.os.toLowerCase(), arch: normalizedArch, file })
                .then(() => toast.success(t('logsRuntime.assetCached', '审批包已缓存')))
                .catch((err) => toast.error(errMsg(err, t('logsRuntime.opFailed', '操作失败'))))
            }}
            onInstall={() => {
              void installAsset
                .mutateAsync(undefined)
                .then(() => toast.success(t('logsRuntime.assetInstalled', '受管资产已安装')))
                .catch((err) => toast.error(errMsg(err, t('logsRuntime.opFailed', '操作失败'))))
            }}
            onControl={(ns, action) => {
              void control
                .mutateAsync({ namespace: ns, action })
                .then(() => toast.success(t(`logsRuntime.action.${action}`, '已完成')))
                .catch((err) => toast.error(errMsg(err, t('logsRuntime.opFailed', '操作失败'))))
            }}
          />
        </Panel>
      )}

      {sub === 'logAcq' && (
        <Panel title={t('nodeLogAcq.title', '日志采集')}>
          {/*
            采集规则同样是**编辑类**配置 → 摘要 + 编辑按钮，规则表进弹窗。
            这个面板原本零引用（写好但没入口）；这里挂上来，让「采集规则」在节点内可达。
          */}
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-muted-foreground" data-testid="runtime-logacq-summary">
              {t(
                'nodes.runtime.logAcqSummary',
                '改动经心跳下发（≤1 周期，约 30s）生效；未覆盖项继承平台默认。',
              )}
            </p>
            <Button
              size="sm"
              variant="outline"
              onClick={() => setLogAcqOpen(true)}
              data-testid="runtime-logacq-edit"
            >
              <Settings2 className="size-3.5" />
              {t('nodes.runtime.logAcqEdit', '编辑规则')}
            </Button>
          </div>
        </Panel>
      )}

      {/* 采集规则弹窗：同样只在打开时取数（active={logAcqOpen}）。 */}
      <Dialog open={logAcqOpen} onOpenChange={setLogAcqOpen}>
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-2xl`}>
          <DialogHeader>
            <DialogTitle>{t('nodeLogAcq.title', '日志采集')}</DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody>
            <div data-testid="runtime-logacq-dialog">
              <NodeLogAcqPanel nodeId={node.id} active={logAcqOpen} online={online} />
            </div>
          </ScrollableDialogBody>
        </DialogContent>
      </Dialog>

      <RuntimeAddDrawer
        open={addOpen}
        onOpenChange={setAddOpen}
        nodeId={node.id}
        online={online}
        tab={addTab}
        onTab={setAddTab}
        editing={editing}
        onCloseEdit={() => setEditing(null)}
        pendingDelete={pendingDelete}
        onCloseDelete={() => setPendingDelete(null)}
        onConfirmDelete={() => void submitDelete()}
        onSaveEdit={async (id, body) => {
          try {
            await updateJDK.mutateAsync({ jdkId: id, body })
            toast.success(t('nodes.jdkEditSaved', '已保存 JDK 登记信息'))
            setEditing(null)
            return true
          } catch (err) {
            toast.error(errMsg(err, t('nodes.jdkEditFailed', '保存失败')))
            return false
          }
        }}
        deleting={delJDK.isPending}
        saving={updateJDK.isPending}
      />
    </div>
  )
}
