import { useState } from 'react'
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
  selectPage: () => void
  clear: () => void
}

/** 确认后只提交打开对话框时列明的目标，轮询不得扩大操作范围。 */
export function NodeBatchBar({ compact, selected, busy, onRun, selectPage, clear }: Props) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [pending, setPending] = useState<{ action: NodeBatchAction; targets: NodeInfo[] } | null>(null)
  const labels = {
    maintenanceOn: [t('nodes.batchMaintenanceOn'), t('nodes.batchMaintenanceTitle'), 'nodes.batchMaintenanceDesc'],
    maintenanceOff: [t('nodes.batchMaintenanceOff'), t('nodes.batchReleaseTitle'), 'nodes.batchReleaseDesc'],
    drain: [t('nodes.batchDrain'), t('nodes.batchDrainTitle'), 'nodes.batchDrainDesc'],
  } as const
  const count = selected.length
  const actions = (['maintenanceOn', 'maintenanceOff', 'drain'] as const).map(action => {
    const targets = selected.filter(node => eligible(node, action))
    return (
      <Button
        key={action} size="sm" variant="outline" className={action === 'drain' ? 'text-destructive' : ''}
        disabled={busy || !targets.length} title={!targets.length ? t('nodes.noSelection') : undefined}
        onClick={() => { setOpen(false); setPending({ action, targets }) }}
      >
        {labels[action][0]}
      </Button>
    )
  })
  const stale = pending?.targets.some(target => !selected.some(node =>
    node.id === target.id && node.uuid === target.uuid && node.name === target.name && eligible(node, pending.action),
  ))
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-1.5 rounded-lg border border-primary/30 bg-primary/5 p-1.5 text-xs" data-testid="nodes-batch-bar">
      <strong className="px-1 font-semibold text-primary">{t('nodes.batchSelected', { count })}</strong>
      <Button size="sm" variant="ghost" className="h-9 px-2 text-xs" disabled={busy} onClick={selectPage}>{t('nodes.batchSelectPage')}</Button>
      <Button size="sm" variant="ghost" className="h-9 px-2 text-xs" disabled={busy} onClick={clear}>{t('nodes.batchClear')}</Button>
      {compact ? (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>
            <Button size="sm" className="ml-auto h-9 px-2 text-xs" disabled={busy}>{t('nodes.batchMenu')}</Button>
          </DialogTrigger>
          <DialogContent className="max-w-sm">
            <DialogHeader><DialogTitle>{t('nodes.batchSelected', { count })}</DialogTitle></DialogHeader>
            <div className="grid gap-2 [&_button]:min-h-11">{actions}</div>
          </DialogContent>
        </Dialog>
      ) : <div className="ml-auto flex flex-wrap gap-1.5">{actions}</div>}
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
