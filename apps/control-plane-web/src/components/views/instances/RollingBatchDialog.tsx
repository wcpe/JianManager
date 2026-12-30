import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { Progress } from '@jianmanager/ui/components/progress'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { cn } from '@jianmanager/ui'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { canRunBatchAction, type InstanceBatchAction } from '@/lib/instances/instance-batch'
import { isRollingActive } from '@/lib/instances/instance-rolling'
import type { RollingControlAction, RollingCreatePayload, RollingOp } from '@/lib/instances/instance-rolling'
import type { BatchSelectedInstance } from '@/components/views/instances/InstanceBatchBar'

/** 
 * 集群级滚动/分批/灰度编排。
 *
 * 相比一次性扇出的批量操作，本对话框把目标按批大小推进、批间停留、失败即停、可按比例灰度，
 * 并在编排推进期间提供暂停/继续/取消与实时进度。逐台仍复用后端既有 per-instance RPC。
 *
 * 受控视图：不取数、不发请求——创建经 `onCreate` 上报，进度视图由外壳
 * 以 `progressSlot` 注入（它要用轮询数据渲染）。策略表单、灰度比例换算、批数计算这些
 * **本组件自己的语义**留在视图内。
 */

/** 灰度比例预设（百分比）。 */
const RATIO_PRESETS = [100, 50, 20, 10] as const

export interface RollingBatchDialogProps {
  selected: BatchSelectedInstance[]
  onClose: () => void
  /** 创建并启动编排（外壳发请求），返回新会话。 */
  onCreate: (payload: RollingCreatePayload) => Promise<RollingOp>
  /** 进度视图插槽：外壳用 {@link RollingProgress} + 轮询数据渲染。 */
  progressSlot?: (opId: number) => ReactNode
}

export default function RollingBatchDialog({
  selected,
  onClose,
  onCreate,
  progressSlot,
}: RollingBatchDialogProps) {
  const { t } = useTranslation()
  const [opId, setOpId] = useState<number | null>(null)
  const [submitting, setSubmitting] = useState(false)

  const [action, setAction] = useState<InstanceBatchAction>('restart')
  const [command, setCommand] = useState('')
  const [size, setSize] = useState('5')
  const [interval, setIntervalSeconds] = useState('30')
  const [error, setError] = useState('')
  const [keyword, setKeyword] = useState('')
  const [failFast, setFailFast] = useState(true)
  const [ratioPercent, setRatioPercent] = useState<number>(100)

  const eligible = selected.filter(instance => canRunBatchAction(instance, action))
  const validNumber = (value: string) => /^\d+$/.test(value) && Number.isSafeInteger(Number(value))
  const invalidPolicy = !validNumber(size) || !validNumber(interval)
  const confirmKeyword = t('instanceBatch.confirmKeyword', 'FORCE')
  const blocked = submitting || !eligible.length || invalidPolicy ||
    (action === 'command' && !command.trim()) || (action === 'kill' && keyword !== confirmKeyword)

  const submit = async () => {
    if (blocked) return
    setSubmitting(true)
    setError('')
    try {
      const op = await onCreate({
        action,
        // 目标经 filter（instanceIds）下发，而非 ids：后端灰度的 ratio 抽样仅在 filter 模式生效
        // （ids 模式为运维显式指定、不抽样）。若发 ids 又带 ratio，会静默退化为全量（安全方向反转）。
        filter: { instanceIds: eligible.map((s) => s.id) },
        ...(action === 'command' ? { command } : {}),
        batchSize: Number(size),
        batchIntervalSec: Number(interval),
        failFast,
        // 100% 视作全量（ratio=0）；其余传入 (0,1) 触发灰度抽样。
        ratio: ratioPercent >= 100 ? 0 : ratioPercent / 100,
      })
      setOpId(op.id)
    } catch (err) {
      const message = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
      setError(message || t('rolling.createFailed'))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Dialog open onOpenChange={(next) => { if (!next && !submitting) onClose() }}>
      <DialogContent className={`${scrollableDialogContentClass} sm:max-w-lg`}>
        <DialogHeader>
          <DialogTitle>{t('rolling.title')}</DialogTitle>
          <DialogDescription>
            {opId ? t('rolling.progressDesc') : t('rolling.formDesc', { count: selected.length })}
          </DialogDescription>
        </DialogHeader>

        <ScrollableDialogBody>
          {opId ? (
            progressSlot?.(opId)
          ) : (
            <div className="space-y-3">
              {eligible.length < selected.length && (
                <p className="text-xs text-status-warning">{t('instanceBatch.skippedInactive', { count: selected.length - eligible.length })}</p>
              )}
              <Field label={t('rolling.action')}>
                {/* 动作是 5 项固定枚举，走组件库 Select（Radix）——统一触发器样式与键盘导航 */}
                <Select value={action} onValueChange={(v) => { setAction(v as InstanceBatchAction); setKeyword(''); setError('') }}>
                  <SelectTrigger aria-label={t('rolling.action')} className="w-full" size="sm">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="restart">{t('instanceBatch.restart')}</SelectItem>
                    <SelectItem value="start">{t('instanceBatch.start')}</SelectItem>
                    <SelectItem value="stop">{t('instanceBatch.stop')}</SelectItem>
                    <SelectItem value="kill">{t('instanceBatch.kill')}</SelectItem>
                    <SelectItem value="command">{t('instanceBatch.command')}</SelectItem>
                  </SelectContent>
                </Select>
              </Field>

              {action === 'command' && (
                <Field label={t('rolling.command')}>
                  <Input
                    aria-label={t('rolling.command')}
                    className="h-8"
                    value={command}
                    onChange={(e) => setCommand(e.target.value)}
                    placeholder={t('instanceBatch.commandPlaceholder')}
                  />
                </Field>
              )}

              <div className="grid grid-cols-2 gap-3">
                <Field label={t('rolling.batchSize')}>
                  <Input
                    aria-label={t('rolling.batchSize')}
                    type="number"
                    min={0}
                    className="h-8"
                    value={size}
                    aria-invalid={!validNumber(size)}
                    onChange={(e) => setSize(e.target.value)}
                  />
                </Field>
                <Field label={t('rolling.batchInterval')}>
                  <Input
                    aria-label={t('rolling.batchInterval')}
                    type="number"
                    min={0}
                    className="h-8"
                    value={interval}
                    aria-invalid={!validNumber(interval)}
                    onChange={(e) => setIntervalSeconds(e.target.value)}
                  />
                </Field>
              </div>

              {invalidPolicy && <p className="text-xs text-status-danger">{t('rolling.invalidPolicy')}</p>}
              <Field label={t('rolling.ratio')}>
                <div className="flex flex-wrap gap-1">
                  {RATIO_PRESETS.map((p) => (
                    // 比例胶囊是「描边 + 半透明填充」的开关片，选中态靠 border-primary/bg-primary/10 表达；
                    // 若换用 outline 变体会引入阴影与 hover 底色，改变观感，故取 invisible + auto 保原样式。
                    <Button
                      key={p}
                      type="button"
                      variant="invisible"
                      size="auto"
                      aria-pressed={ratioPercent === p}
                      onClick={() => setRatioPercent(p)}
                      className={cn(
                        'rounded-full border px-2.5 py-1 text-xs transition-colors',
                        ratioPercent === p ? 'border-primary bg-primary/10 font-semibold text-primary' : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                      )}
                    >
                      {p === 100 ? t('rolling.ratioAll') : `${p}%`}
                    </Button>
                  ))}
                </div>
              </Field>

              <label className="flex items-center gap-2 text-sm">
                <Checkbox aria-label={t('rolling.failFast')} checked={failFast} onCheckedChange={(v) => setFailFast(v === true)} />
                {t('rolling.failFast')}
              </label>
              {action === 'kill' && (
                <div className="space-y-1">
                  <p className="text-sm text-status-danger">{t('instanceBatch.confirmKillDesc', { count: eligible.length })}</p>
                  <Field label={t('instanceBatch.confirmKillTypeHint', { keyword: confirmKeyword })}>
                    <Input value={keyword} placeholder={confirmKeyword} onChange={event => setKeyword(event.target.value)} />
                  </Field>
                </div>
              )}
              {error && <p role="alert" className="break-words text-sm text-status-danger">{error}</p>}
            </div>
          )}
        </ScrollableDialogBody>

        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={submitting}>
            {opId ? t('rolling.close') : t('common.cancel')}
          </Button>
          {!opId && (
            <Button onClick={submit} variant={action === 'kill' ? 'destructive' : 'default'} disabled={blocked}>
              {submitting ? t('rolling.starting') : t('rolling.start')}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** 编排进度视图：计数 + 批进度 + 暂停/继续/取消。受控：会话数据与控制动作均由外壳注入。 */
export function RollingProgress({
  op,
  controlling = false,
  onControl,
}: {
  /** 会话快照；未就绪时显示加载态。 */
  op?: RollingOp | null
  /** 控制动作在途。 */
  controlling?: boolean
  onControl: (action: RollingControlAction) => void
}) {
  const { t } = useTranslation()

  if (!op) return <p className="text-xs text-muted-foreground">{t('common.loading')}</p>

  return (
    <div className="space-y-3" data-testid="rolling-progress">
      <div className="flex items-center gap-2">
        <StatusBadge level={rollingStateLevel(op.state)} label={t(`rolling.state.${op.state}`)} />
        <span className="text-xs text-muted-foreground">
          {t('rolling.opSummary', { action: t('instanceBatch.' + op.action, op.action), batches: totalBatches(op), batchSize: op.batchSize || op.requested })}
        </span>
      </div>

      <ProgressBar op={op} />

      <div className="grid grid-cols-3 gap-2 text-center">
        <Stat label={t('rolling.succeeded')} value={op.succeeded} tone="success" />
        <Stat label={t('rolling.failed')} value={op.failed} tone={op.failed > 0 ? 'danger' : undefined} />
        <Stat label={t('rolling.skipped')} value={op.skipped} />
      </div>

      {op.errors.length > 0 && (
        <div className="max-h-32 space-y-1 overflow-auto rounded-md border px-2 py-1 text-xs">
          {op.errors.map((e) => (
            <div key={e.instanceId} className="flex items-start justify-between gap-2">
              <span className="font-mono shrink-0">#{e.instanceId}</span>
              <span className="text-status-danger text-right">{e.error}</span>
            </div>
          ))}
        </div>
      )}

      <div className="flex flex-wrap gap-2">
        {(op.state === 'running' || op.state === 'pending') && (
          <Button size="sm" variant="outline" disabled={controlling} onClick={() => onControl('pause')} data-testid="rolling-pause">
            {t('rolling.pause')}
          </Button>
        )}
        {op.state === 'paused' && (
          <Button size="sm" variant="outline" disabled={controlling} onClick={() => onControl('resume')} data-testid="rolling-resume">
            {t('rolling.resume')}
          </Button>
        )}
        {isRollingActive(op.state) && (
          <Button size="sm" variant="destructive" disabled={controlling} onClick={() => onControl('cancel')} data-testid="rolling-cancel">
            {t('rolling.cancel')}
          </Button>
        )}
      </div>
    </div>
  )
}

function ProgressBar({ op }: { op: RollingOp }) {
  const { t } = useTranslation()
  const done = op.succeeded + op.failed
  const pct = op.requested > 0 ? Math.round((done / op.requested) * 100) : 0
  return (
    <div>
      <div className="mb-1 flex justify-between text-meta text-muted-foreground">
        <span>{totalBatches(op)} {t('rolling.batches')}</span>
        <span className="font-mono">{done}/{op.requested}</span>
      </div>
      {/* 原实现给宽度取了 `Math.max(2, pct)` 的下限，让 0% 时也留一小截可视色块；
          改由指示条 min-w-[2%] 表达，`value` 仍报真实百分比（读屏数字不吃这个视觉下限）。 */}
      <Progress
        className={cn('h-2 rounded bg-muted [&_[data-slot=progress-indicator]]:min-w-[2%]', op.failed > 0 && '[&_[data-slot=progress-indicator]]:bg-status-warning')}
        value={pct}
        aria-label={t('tasks.progress')}
      />
    </div>
  )
}

function Stat({ label, value, tone }: { label: string; value: number; tone?: 'success' | 'danger' }) {
  return (
    <div className="rounded-md border px-2 py-1.5">
      <p className="text-meta text-muted-foreground">{label}</p>
      <p className={cn('font-mono text-base font-semibold', tone === 'success' && 'text-status-success', tone === 'danger' && 'text-status-danger')}>{value}</p>
    </div>
  )
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <label className="mb-1 block text-xs font-medium text-muted-foreground">{label}</label>
      {children}
    </div>
  )
}

/** 批数：batchSize=0 时单批全量。 */
function totalBatches(op: Pick<RollingOp, 'requested' | 'batchSize'>): number {
  return op.batchSize > 0 ? Math.max(1, Math.ceil(op.requested / op.batchSize)) : 1
}

function rollingStateLevel(state: RollingOp['state']) {
  switch (state) {
    case 'running':
    case 'pending':
      return 'info' as const
    case 'paused':
      return 'warning' as const
    case 'done':
      return 'success' as const
    default:
      return 'danger' as const
  }
}
