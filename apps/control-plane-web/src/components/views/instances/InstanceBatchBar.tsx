import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Separator } from '@jianmanager/ui/components/separator'
import { Layers, Boxes } from 'lucide-react'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import type { InstanceBatchAction, InstanceBatchResult } from '@/lib/instances/instance-batch'

/** 批量栏所需的选中实例最小信息（含状态，用于状态感知禁用与失败明细）。 */
export interface BatchSelectedInstance {
  id: number
  name: string
  status: string
}

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type BatchNotice = (kind: 'success' | 'warning' | 'error', message: string) => void

/** 危险动作（需输入关键字二次确认）。 */
const DANGER_ACTIONS: InstanceBatchAction[] = ['kill']
/** 需要弹窗二次确认的动作（启停/重启/强杀复述、命令复述）。 */
const CONFIRM_ACTIONS: InstanceBatchAction[] = ['start', 'stop', 'restart', 'kill']

const STARTABLE = ['STOPPED', 'CRASHED']
const KILLABLE = ['RUNNING', 'STARTING', 'STOPPING']

/** 
 * 实例批量操作栏：命令下发 + 启停/重启/强制关服。
 * 危险操作（kill）要求输入关键字二次确认；停止与命令下发复述确认。
 * 按选中集状态分布做动作禁用 + 原因 tooltip；部分失败列明细并保留失败项选择供重试。
 *
 * 受控视图：不取数、不发请求、不弹 toast —— 批量动作经 `onRun` 上报、
 * 提示文案经 `notify` 交外壳展示。状态感知禁用、二次确认、失败明细这些**本组件自己的语义**
 * 留在视图内。
 */
export interface InstanceBatchBarProps {
  /** 当前选中的实例（含状态）。 */
  selected: BatchSelectedInstance[]
  /** 操作完成后清空选择的回调。 */
  onClear: () => void
  /** 
   * 反选（用户提出）：在当前可见集合内翻转选中状态。
   * 省略时不渲染该按钮（例如调用方没有「可见集合」概念的场景）。
   */
  onInvert?: () => void
  /** 部分失败后仅保留失败实例的选择，供重试。 */
  onRetainFailed: (ids: number[]) => void
  /** 执行批量操作（外壳负责发请求与失效缓存），返回服务端结果。 */
  onRun: (payload: {
    action: InstanceBatchAction
    ids: number[]
    command?: string
  }) => Promise<InstanceBatchResult>
  /** 提示通道。 */
  notify: BatchNotice
  /** 
   * 滚动/分批/灰度编排对话框插槽：该对话框尚未迁包，由外壳注入；
   * 视图只持有它的开闭状态。
   */
  rollingDialog?: (onClose: () => void) => ReactNode
  /**
   * 业务批量命令对话框插槽（JBIS）。
   *
   * 与 {@link rollingDialog} 同一范式：批量命令面板要取数、发请求、弹 toast，
   * 那些都是外壳的职责；视图只持有开闭状态并渲染插槽。
   * 省略时不渲染入口按钮——没有装配能力的部署不该看到点不动的按钮。
   */
  businessBatchDialog?: (onClose: () => void) => ReactNode
}

export default function InstanceBatchBar({
  selected,
  onClear,
  onInvert,
  onRetainFailed,
  onRun,
  notify,
  rollingDialog,
  businessBatchDialog,
}: InstanceBatchBarProps) {
  const { t } = useTranslation()
  const [command, setCommand] = useState('')
  const [pending, setPending] = useState<InstanceBatchAction | null>(null)
  const [keyword, setKeyword] = useState('')
  const [failures, setFailures] = useState<{ name: string; error: string }[] | null>(null)
  const [running, setRunning] = useState(false)
  // 集群级滚动/分批/灰度编排入口。
  const [rollingOpen, setRollingOpen] = useState(false)
  // 业务批量命令（JBIS）入口。
  const [businessBatchOpen, setBusinessBatchOpen] = useState(false)

  const selectedIds = selected.map((s) => s.id)
  const count = selectedIds.length
  const confirmKeyword = t('instanceBatch.confirmKeyword')

  // 状态感知：所选集合里有无对应可操作实例，决定各动作是否可用。
  const hasStartable = selected.some((s) => STARTABLE.includes(s.status))
  const hasRunning = selected.some((s) => s.status === 'RUNNING')
  const hasKillable = selected.some((s) => KILLABLE.includes(s.status))

  const run = async (action: InstanceBatchAction) => {
    if (count === 0) {
      notify('error', t('instanceBatch.noTarget'))
      return
    }
    const payload =
      action === 'command' ? { action, ids: selectedIds, command } : { action, ids: selectedIds }
    setRunning(true)
    try {
      const res = await onRun(payload)
      const errs = res.errors ?? []
      if (errs.length > 0) {
        // 部分/全部失败：列明细 + 仅保留失败项选择供重试，不清空。
        notify(
          'warning',
          t('instanceBatch.partial', { succeeded: res.succeeded, failed: res.failed, skipped: res.skipped }),
)
        const nameOf = (id: number) => selected.find((s) => s.id === id)?.name ?? `#${id}`
        setFailures(errs.map((e) => ({ name: nameOf(e.instanceId), error: e.error })))
        onRetainFailed(errs.map((e) => e.instanceId))
      } else {
        notify(
          'success',
          t('instanceBatch.result', { succeeded: res.succeeded, failed: res.failed, skipped: res.skipped }),
)
        if (action === 'command') setCommand('')
        onClear()
      }
    } catch (err) {
      const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
      notify('error', msg || t('instanceBatch.failed'))
    } finally {
      setRunning(false)
    }
  }

  /** 点击动作：危险/需确认的弹窗确认，否则直接执行。 */
  const handleAction = (action: InstanceBatchAction) => {
    if (action === 'command' && command.trim() === '') {
      notify('error', t('instanceBatch.needCommand'))
      return
    }
    if (action === 'command' || CONFIRM_ACTIONS.includes(action)) {
      setKeyword('')
      setPending(action)
      return
    }
    void run(action)
  }

  const isDanger = pending !== null && DANGER_ACTIONS.includes(pending)
  // 危险操作要求输入关键字匹配后才放行（kill）。
  const confirmDisabled = isDanger && keyword !== confirmKeyword
  const confirmTitleKey =
    pending === 'kill'
      ? 'instanceBatch.confirmKillTitle'
      : pending === 'command'
        ? 'instanceBatch.confirmCommandTitle'
        : pending === 'start'
          ? 'instanceBatch.confirmStartTitle'
          : pending === 'restart'
            ? 'instanceBatch.confirmRestartTitle'
            : 'instanceBatch.confirmStopTitle'
  const confirmDescKey =
    pending === 'kill'
      ? 'instanceBatch.confirmKillDesc'
      : pending === 'command'
        ? 'instanceBatch.confirmCommandDesc'
        : pending === 'start'
          ? 'instanceBatch.confirmStartDesc'
          : pending === 'restart'
            ? 'instanceBatch.confirmRestartDesc'
            : 'instanceBatch.confirmStopDesc'

  /** 动作不可用的原因（状态感知禁用，返回 null 表示可用）。 */
  const disabledReason = (action: InstanceBatchAction): string | null => {
    if (count === 0) return t('instanceBatch.selectFirst')
    if (action === 'command' && !hasRunning) return t('instanceBatch.noRunning')
    if (action === 'start' && !hasStartable) return t('instanceBatch.noStartable')
    if ((action === 'stop' || action === 'restart') && !hasRunning) return t('instanceBatch.noRunning')
    if (action === 'kill' && !hasKillable) return t('instanceBatch.noKillable')
    return null
  }

  return (
    /*
      【为何要 relative z-20】批量栏与表格是上下级 flex 兄弟，但表格的 thead 是
      `sticky top-0 z-10`。当滚动容器高度被按压（批量栏出现后列表区变矮）时，
      吸顶的表头会越过自己的滚动区，盖在批量栏上——实测 Playwright 报
      「`<th data-column-key="region">` … intercepts pointer events」，
      表现是「批量强制关服」按钮明明 enabled 却永远点不到（用户侧同样点不到，
      不是测试问题）。批量栏作浮动操作条，层级高于表头才是正确语义。
    */
    <div className="relative z-20 flex flex-wrap items-center gap-2 rounded-lg border bg-muted/30 p-3">
      <span className="text-sm text-muted-foreground">{t('instanceBatch.selected', { count })}</span>
      <Button variant="ghost" size="sm" onClick={onClear} disabled={count === 0}>
        {t('instanceBatch.clear')}
      </Button>
      {onInvert && (
        /* 反选：不依赖「已选了几个」，空选时点它等于全选当前页，是有意义的入口。 */
        <Button variant="ghost" size="sm" onClick={onInvert}>
          {t('instanceBatch.invert', '反选')}
        </Button>
)}

      <Separator orientation="vertical" className="mx-2 h-5" />

      <Input
        value={command}
        onChange={(e) => setCommand(e.target.value)}
        placeholder={t('instanceBatch.commandPlaceholder')}
        className="h-8 w-72 max-w-full"
      />
      <Button
        variant="secondary"
        size="sm"
        title={disabledReason('command') ?? undefined}
        disabled={running || disabledReason('command') !== null}
        onClick={() => handleAction('command')}
      >
        {t('instanceBatch.command')}
      </Button>

      <Separator orientation="vertical" className="mx-2 h-5" />

      <Button
        variant="outline"
        size="sm"
        title={disabledReason('start') ?? undefined}
        disabled={running || disabledReason('start') !== null}
        onClick={() => handleAction('start')}
      >
        {t('instanceBatch.start')}
      </Button>
      <Button
        variant="outline"
        size="sm"
        title={disabledReason('restart') ?? undefined}
        disabled={running || disabledReason('restart') !== null}
        onClick={() => handleAction('restart')}
      >
        {t('instanceBatch.restart')}
      </Button>
      <Button
        variant="outline"
        size="sm"
        title={disabledReason('stop') ?? undefined}
        disabled={running || disabledReason('stop') !== null}
        onClick={() => handleAction('stop')}
      >
        {t('instanceBatch.stop')}
      </Button>
      <Button
        variant="destructive"
        size="sm"
        title={disabledReason('kill') ?? undefined}
        disabled={running || disabledReason('kill') !== null}
        onClick={() => handleAction('kill')}
      >
        {t('instanceBatch.kill')}
      </Button>

      <Separator orientation="vertical" className="mx-2 h-5" />

      {/* 集群级滚动/分批/灰度编排：打开策略对话框，不再一次性扇出。 */}
      <Button
        variant="outline"
        size="sm"
        title={count === 0 ? t('instanceBatch.selectFirst') : undefined}
        disabled={count === 0}
        onClick={() => setRollingOpen(true)}
        data-testid="instance-batch-rolling"
      >
        <Layers className="mr-1 size-3.5" />
        {t('rolling.open')}
      </Button>

      {/*
        业务批量命令（JBIS）：对选中实例下发同一 domain.action。
        与上面「启停/命令」的区别：那些是实例的进程控制（instance.life），
        这个经探针桥把业务动作透传给插件，平台不理解其语义。
        入口放这里是因为目标选择与上面同源——用户已经选好了实例，不必再选一遍。
      */}
      {businessBatchDialog && (
        <Button
          variant="outline"
          size="sm"
          title={count === 0 ? t('instanceBatch.selectFirst') : undefined}
          disabled={count === 0}
          onClick={() => setBusinessBatchOpen(true)}
          data-testid="instance-batch-business"
        >
          <Boxes className="mr-1 size-3.5" />
          {t('businessBatch.open')}
        </Button>
      )}

      {/* 业务批量命令对话框：内容由外壳注入（视图不取数、不发请求）。 */}
      {businessBatchDialog && (
        <Dialog open={businessBatchOpen} onOpenChange={setBusinessBatchOpen}>
          <DialogContent className={`${scrollableDialogContentClass} sm:max-w-3xl`}>
            <DialogHeader>
              <DialogTitle>{t('businessBatch.title')}</DialogTitle>
              <DialogDescription>{t('businessBatch.subtitle')}</DialogDescription>
            </DialogHeader>
            <ScrollableDialogBody>{businessBatchDialog(() => setBusinessBatchOpen(false))}</ScrollableDialogBody>
          </DialogContent>
        </Dialog>
      )}

      {/* 启停/重启/强杀/命令下发的二次确认。 */}
      <Dialog open={pending !== null} onOpenChange={(v) => { if (!v) setPending(null) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(confirmTitleKey)}</DialogTitle>
            <DialogDescription>{t(confirmDescKey, { count, command })}</DialogDescription>
          </DialogHeader>
          {isDanger && (
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">
                {t('instanceBatch.confirmKillTypeHint', { keyword: confirmKeyword })}
              </p>
              <Input value={keyword} onChange={(e) => setKeyword(e.target.value)} placeholder={confirmKeyword} />
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setPending(null)}>
              {t('instanceBatch.cancel')}
            </Button>
            <Button
              variant="destructive"
              disabled={confirmDisabled}
              onClick={() => {
                const action = pending
                setPending(null)
                if (action) void run(action)
              }}
            >
              {t('instanceBatch.run')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 部分失败明细：列出失败实例名 + 原因，已保留其选择供重试。 */}
      <Dialog open={failures !== null} onOpenChange={(v) => { if (!v) setFailures(null) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t('instanceBatch.failTitle')}</DialogTitle>
            <DialogDescription>{t('instanceBatch.failDesc')}</DialogDescription>
          </DialogHeader>
          <div className="max-h-60 space-y-1 overflow-y-auto text-sm">
            {(failures ?? []).map((f, i) => (
              <div key={i} className="flex items-start justify-between gap-3 rounded border px-2 py-1">
                <span className="font-medium shrink-0">{f.name}</span>
                <span className="text-destructive text-right">{f.error}</span>
              </div>
            ))}
          </div>
          <DialogFooter>
            <Button onClick={() => setFailures(null)}>{t('instanceBatch.failClose')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 滚动/分批/灰度编排策略与进度。 */}
      {rollingOpen && rollingDialog?.(() => setRollingOpen(false))}
    </div>
  )
}
