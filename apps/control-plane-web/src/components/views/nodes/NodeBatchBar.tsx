import { useState } from 'react'
import { ChevronDown, LogOut, PackageOpen, Wrench, X } from 'lucide-react'
import { useSelectionBar } from '@/lib/hooks/use-selection-bar'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogTrigger } from '@jianmanager/ui/components/dialog'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import type { NodeInfo } from '@/lib/nodes/node-types'

export type NodeBatchAction = 'maintenanceOn' | 'maintenanceOff' | 'drain'

function eligible(node: NodeInfo, action: NodeBatchAction) {
  if (action === 'drain') return node.status === 1 && node.tunnelConnected
  return action === 'maintenanceOn' ? !node.maintenance : node.maintenance
}

interface Props {
  compact: boolean
  selected: NodeInfo[]
  busy: boolean
  onRun: (action: NodeBatchAction, targets: NodeInfo[]) => Promise<void>
  invert: () => void
  clear: () => void
}

/** 确认后只提交打开对话框时列明的目标，轮询不得扩大操作范围。 */
export function NodeBatchBar({ compact, selected, busy, onRun, invert, clear }: Props) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const { ref, useDialog } = useSelectionBar(compact, clear, busy)
  const [pending, setPending] = useState<{ action: NodeBatchAction; targets: NodeInfo[] } | null>(null)
  const labels = {
    maintenanceOn: [t('nodes.batchMaintenanceOn'), t('nodes.batchMaintenanceTitle'), 'nodes.batchMaintenanceDesc'],
    maintenanceOff: [t('nodes.batchMaintenanceOff'), t('nodes.batchReleaseTitle'), 'nodes.batchReleaseDesc'],
    drain: [t('nodes.batchDrain'), t('nodes.batchDrainTitle'), 'nodes.batchDrainDesc'],
  } as const
  const count = selected.length
  const actions = (['maintenanceOn', 'maintenanceOff', 'drain'] as const).map(action => {
    const Icon = { maintenanceOn: Wrench, maintenanceOff: LogOut, drain: PackageOpen }[action]
    const targets = selected.filter(node => eligible(node, action))
    return (
      <Button
        key={action} size="sm" variant="outline" className={action === 'drain' ? 'text-destructive' : ''}
        disabled={busy || !targets.length} title={!targets.length ? t('operations.unavailable.' + action) : undefined}
        onClick={() => { setOpen(false); setPending({ action, targets }) }}
      >
        <Icon className="size-3.5" aria-hidden />{labels[action][0]}
      </Button>
    )
  })
  const stale = pending?.targets.some(target => !selected.some(node =>
    node.id === target.id && node.uuid === target.uuid && node.name === target.name && eligible(node, pending.action),
  ))
  return (
    <div ref={ref} className="jm-selection" data-testid="nodes-batch-bar">
      <strong role="status" aria-live="polite">{t('nodes.batchSelected', { count })}</strong>
      <Button size="sm" variant="ghost" disabled={busy} onClick={invert}>{t('instanceBatch.invert', '反选')}</Button>
      <Button size="sm" variant="ghost" disabled={busy} onClick={clear} aria-label={t('nodes.batchClear')} title={t('nodes.batchClear')}>
        <X className="size-4" aria-hidden /><span className="jm-clear-text">{t('nodes.batchClear')}</span>
      </Button>
      {useDialog ? (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>
            <Button size="sm" className="ml-auto" disabled={busy}>{t('nodes.batchMenu')}<ChevronDown className="size-4" /></Button>
          </DialogTrigger>
          <DialogContent className={scrollableDialogContentClass + ' sm:max-w-sm'}>
            <DialogHeader><DialogTitle>{t('nodes.batchSelected', { count })}</DialogTitle></DialogHeader>
            <ScrollableDialogBody><div className="grid gap-2 [&_button]:min-h-11">{actions}</div></ScrollableDialogBody>
          </DialogContent>
        </Dialog>
      ) : <div className="jm-selection-buttons">{actions}</div>}
      {pending && (
        <DangerConfirm
          open
          title={labels[pending.action][1]}
          description={[
            t(labels[pending.action][2], { count: pending.targets.length }),
            pending.targets.map(node => node.name).join('、'),
            count > pending.targets.length && t('nodes.batchSkipped', { count: count - pending.targets.length }),
            stale && t('nodes.nodeChanged'),
          ].filter(Boolean).join(' ')}
          confirmLabel={pending.action === 'drain' ? t('nodes.drain') : labels[pending.action][0]}
          scope="platform"
          pending={busy || stale}
          onConfirm={() => {
            if (busy || stale) return
            const { action, targets } = pending
            setPending(null)
            void onRun(action, targets)
          }}
          onCancel={() => setPending(null)}
        />
      )}
    </div>
  )
}
