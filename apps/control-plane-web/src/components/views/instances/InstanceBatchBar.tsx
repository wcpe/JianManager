import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Boxes, ChevronDown, Layers, Play, RotateCw, Square, SquareTerminal, OctagonX, X } from 'lucide-react'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@jianmanager/ui/components/dropdown-menu'
import { useSelectionBar } from '@/lib/hooks/use-selection-bar'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@jianmanager/ui/components/dialog'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import type { LifecycleInstanceLike } from '@/lib/instances/instance-lifecycle-status'
import { canRunBatchAction, type InstanceBatchAction, type InstanceBatchResult } from '@/lib/instances/instance-batch'

/** 批量栏所需的选中实例最小信息（含状态，用于状态感知禁用与失败明细）。 */
export interface BatchSelectedInstance extends LifecycleInstanceLike {
  id: number
  name: string
  uuid?: string
  pid?: number
}

/** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
export type BatchNotice = (kind: 'success' | 'warning' | 'error', message: string) => void

interface BatchConfirmation {
  action: InstanceBatchAction
  targets: BatchSelectedInstance[]
  skipped: number
}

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
  compact?: boolean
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
  compact = false,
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
  const [actionsOpen, setActionsOpen] = useState(false)
  const [commandOpen, setCommandOpen] = useState(false)
  const [command, setCommand] = useState('')
  const [confirmation, setConfirmation] = useState<BatchConfirmation | null>(null)
  const pending = confirmation?.action ?? null
  const [keyword, setKeyword] = useState('')
  const [failures, setFailures] = useState<{ name: string; error: string }[] | null>(null)
  const [running, setRunning] = useState(false)
  // 集群级滚动/分批/灰度编排入口。
  const [rollingOpen, setRollingOpen] = useState(false)
  // 业务批量命令（JBIS）入口。
  const [businessBatchOpen, setBusinessBatchOpen] = useState(false)

  const { ref, useDialog } = useSelectionBar(compact, onClear, running)
  const count = selected.length
  const confirmKeyword = t('instanceBatch.confirmKeyword')

  const run = async ({ action, targets, skipped }: BatchConfirmation) => {
    if (!targets.length || running) return
    const ids = targets.map(target => target.id)
    const payload =
      action === 'command' ? { action, ids, command } : { action, ids }
    setRunning(true)
    try {
      const res = await onRun(payload)
      const errs = res.errors ?? []
      if (errs.length > 0) {
        // 部分/全部失败：列明细 + 仅保留失败项选择供重试，不清空。
        notify(
          'warning',
          t('instanceBatch.partial', { succeeded: res.succeeded, failed: res.failed, skipped: res.skipped + skipped }),
        )
        const nameOf = (id: number) => targets.find((s) => s.id === id)?.name ?? `#${id}`
        setFailures(errs.map((e) => ({ name: nameOf(e.instanceId), error: e.error })))
        onRetainFailed(errs.map((e) => e.instanceId))
      } else {
        notify(
          'success',
          t('instanceBatch.result', { succeeded: res.succeeded, failed: res.failed, skipped: res.skipped + skipped }),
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

  const handleAction = (action: InstanceBatchAction) => {
    if (action === 'command' && command.trim() === '') {
      notify('error', t('instanceBatch.needCommand'))
      return
    }
    const targets = selected.filter(inst => canRunBatchAction(inst, action))
    if (!targets.length || running) return
    setActionsOpen(false)
    setCommandOpen(false)
    setKeyword('')
    setConfirmation({ action, targets, skipped: count - targets.length })
  }

  // 推送可能在确认框打开时改变选中项，既不追加新目标，也不再对状态已变的对象执行。
  const targetsChanged = !!confirmation && confirmation.targets.some(target =>
    !selected.some(inst => inst.id === target.id && inst.name === target.name && inst.uuid === target.uuid
      && inst.status === target.status && (target.pid ?? 0) === (inst.pid ?? 0) && canRunBatchAction(inst, confirmation.action)),
  )
  const isDanger = pending === 'kill'
  const confirmDisabled = running || targetsChanged || (isDanger && keyword !== confirmKeyword)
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
    if (selected.some(inst => canRunBatchAction(inst, action))) return null
    if (action === 'start') return t('instanceBatch.noStartable')
    if (action === 'kill') return t('instanceBatch.noKillable')
    return t('instanceBatch.noRunning')
  }

  const primary = (['start', 'restart', 'stop', 'command'] as const).map(action => {
    const Icon = { start: Play, restart: RotateCw, stop: Square, command: SquareTerminal }[action]
    const reason = disabledReason(action)
    return (
      <Button
        key={action} type="button" size="sm" variant="outline"
        disabled={running || !!reason} title={reason ?? undefined}
        onClick={() => {
          if (action !== 'command') return handleAction(action)
          setActionsOpen(false)
          setCommandOpen(true)
        }}
      >
        <Icon className="size-3.5" aria-hidden />{t('instanceBatch.' + action)}
      </Button>
    )
  })
  const extra = [
    { id: 'rolling', label: t('rolling.open'), icon: Layers, run: () => setRollingOpen(true) },
    ...(businessBatchDialog ? [{ id: 'business', label: t('businessBatch.open'), icon: Boxes, run: () => setBusinessBatchOpen(true) }] : []),
    { id: 'kill', label: t('instanceBatch.kill'), icon: OctagonX, run: () => handleAction('kill') },
  ]
  const extraActions = extra.map(({ id, icon: Icon, label, run }) => {
    const reason = id === 'kill' ? disabledReason('kill') : null
    const props = {
      'data-testid': 'instance-batch-' + id,
      className: id === 'kill' ? 'text-destructive focus:text-destructive' : '',
      title: reason ?? undefined,
      disabled: running || !count || !!reason,
    }
    const content = <><Icon className="size-4" aria-hidden />{label}</>
    return useDialog ? (
      <Button key={id} type="button" variant="outline" {...props} onClick={() => { setActionsOpen(false); run() }}>{content}</Button>
    ) : (
      <DropdownMenuItem key={id} {...props} onSelect={run}>{content}</DropdownMenuItem>
    )
  })

  return (
    <div className="jm-selection" ref={ref} data-testid="instances-batch-bar">
      <strong role="status" aria-live="polite">{t('instanceBatch.selected', { count })}</strong>
      {onInvert && <Button variant="ghost" size="sm" onClick={onInvert} disabled={running}>{t('instanceBatch.invert', '反选')}</Button>}
      <Button variant="ghost" size="sm" onClick={onClear} disabled={!count || running} aria-label={t('instanceBatch.clear')} title={t('instanceBatch.clear')}>
        <X className="size-4" aria-hidden /><span className="jm-clear-text">{t('instanceBatch.clear')}</span>
      </Button>
      {useDialog ? (
        <Dialog open={actionsOpen} onOpenChange={setActionsOpen}>
          <DialogTrigger asChild>
            <Button size="sm" className="ml-auto" disabled={!count || running}>{t('instances.batchActions')}<ChevronDown className="size-4" /></Button>
          </DialogTrigger>
          <DialogContent className={scrollableDialogContentClass}>
            <DialogHeader>
              <DialogTitle>{t('instances.batchActions')}</DialogTitle>
              <DialogDescription>{t('instanceBatch.selected', { count })}</DialogDescription>
            </DialogHeader>
            <ScrollableDialogBody>
              <div className="jm-selection-grid">{primary}{extraActions}</div>
            </ScrollableDialogBody>
          </DialogContent>
        </Dialog>
      ) : (
        <div className="jm-selection-buttons">
          {primary}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="sm" disabled={!count || running}>
                {t('operations.more', '更多批量操作')}<ChevronDown className="size-3.5" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-44 [&_[role=menuitem]]:min-h-10">
              {extraActions.slice(0, -1)}
              <DropdownMenuSeparator />
              {extraActions.at(-1)}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      )}

      <Dialog open={commandOpen} onOpenChange={setCommandOpen}>
        <DialogContent className={scrollableDialogContentClass}>
          <DialogHeader>
            <DialogTitle>{t('instanceBatch.command')}</DialogTitle>
            <DialogDescription>{t('operations.commandScope', { count: selected.filter(inst => canRunBatchAction(inst, 'command')).length })}</DialogDescription>
          </DialogHeader>
          <form className="grid min-w-0 gap-4" onSubmit={e => { e.preventDefault(); handleAction('command') }}>
            <Input value={command} onChange={e => setCommand(e.target.value)} placeholder={t('instanceBatch.commandPlaceholder')} aria-label={t('instanceBatch.command')} />
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setCommandOpen(false)}>{t('instanceBatch.cancel')}</Button>
              <Button type="submit" disabled={running || !!disabledReason('command')}>{t('operations.review', '核对命令')}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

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
      <Dialog open={pending !== null} onOpenChange={(v) => { if (!v) setConfirmation(null) }}>
        <DialogContent className={scrollableDialogContentClass}>
          <DialogHeader>
            <DialogTitle>{t(confirmTitleKey)}</DialogTitle>
            <DialogDescription className="max-h-24 overflow-auto break-all">{t(confirmDescKey, { count: confirmation?.targets.length ?? 0, command })}</DialogDescription>
          </DialogHeader>
          <ScrollableDialogBody>
            {!!confirmation?.skipped && (
              <p className="mb-2 text-xs text-muted-foreground">{t('instanceBatch.skippedInactive', { count: confirmation.skipped })}</p>
            )}
            {targetsChanged && <p role="alert" className="mb-2 text-sm text-status-danger">{t('instanceBatch.targetsChanged')}</p>}
            <ul className="flex max-h-40 flex-wrap gap-1.5 overflow-auto">
              {confirmation?.targets.map(({ id, name }) => (
                <li key={id} className="rounded bg-muted px-2 py-1 text-xs break-all">{name}</li>
              ))}
            </ul>
          </ScrollableDialogBody>
          {isDanger && (
            <div className="space-y-1">
              <p className="text-sm text-muted-foreground">
                {t('instanceBatch.confirmKillTypeHint', { keyword: confirmKeyword })}
              </p>
              <Input value={keyword} onChange={(e) => setKeyword(e.target.value)} placeholder={confirmKeyword} />
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" onClick={() => setConfirmation(null)}>
              {t('instanceBatch.cancel')}
            </Button>
            <Button
              variant={isDanger || pending === 'stop' ? 'destructive' : 'default'}
              disabled={confirmDisabled}
              onClick={() => {
                if (!confirmation || confirmDisabled) return
                setConfirmation(null)
                void run(confirmation)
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
                <span className="min-w-0 max-w-1/2 font-medium break-all">{f.name}</span>
                <span className="min-w-0 text-right break-all text-destructive">{f.error}</span>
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
