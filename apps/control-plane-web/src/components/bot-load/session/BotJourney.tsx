import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { useLogsFederation } from '@/api/logFederation'
import { useTopology } from '@/api/topology'
import { usePermissionsStore } from '@/stores/permissions'
import { botJourney } from '@/lib/bot-load/bot-journey'

export interface JourneyWindow {
  startedAt?: string | null
  stoppedAt?: string | null
}

export function BotJourney({ name, window, onClose }: { name: string; window: JourneyWindow; onClose: () => void }) {
  const { t } = useTranslation()
  const [now, setNow] = useState(() => Date.now())
  const start = Date.parse(window.startedAt ?? '')
  const end = window.stoppedAt ? Date.parse(window.stoppedAt) : now
  const valid = Number.isFinite(start) && Number.isFinite(end) && end >= start && /^[a-z0-9_]{1,16}$/i.test(name)
  const readable = usePermissionsStore(s => s.hasPerm('network.read') || s.hasPerm('network.manage'))
  const topology = useTopology({ enabled: readable })
  const names = new Map(topology.data?.instances?.map(inst => [inst.id, inst.name]))
  const logs = useLogsFederation({
    source: 'instance', view: 'node_instance', keyword: name, limit: 100, pageSize: 100,
    // 服务日志可能只有秒精度，同秒启动/停止的首末条也需要纳入窗口。
    from: valid ? new Date(Math.floor(start / 1000) * 1000).toISOString() : undefined,
    to: valid ? new Date(end + 1000).toISOString() : undefined,
  }, { enabled: valid, refetchInterval: false })
  const response = logs.data?.response
  const failed = !valid || logs.isError || logs.data?.degraded || !response?.ok
  const steps = botJourney(response?.items ?? [], name)
  return <Dialog open onOpenChange={open => { if (!open) onClose() }}>
    <DialogContent className={scrollableDialogContentClass} data-testid="bot-journey">
      <DialogHeader>
        <DialogTitle>{name} · {t('botPath.journey')}</DialogTitle>
        <DialogDescription>{t('botPath.logScope')}</DialogDescription>
      </DialogHeader>
      <ScrollableDialogBody className="space-y-3 py-1">
        {logs.isLoading || logs.isPlaceholderData ? <p>{t('common.loading')}</p> :
          failed ? <p role="alert" className="text-destructive">{t('botPath.logError')}</p> : <>
            {(!response.coverage?.complete || !response.exhausted) && <p className="text-xs text-status-warning">{t('botPath.partial')}</p>}
            {!steps.length && <p className="text-sm text-muted-foreground">{t('botPath.noSteps')}</p>}
            <ol className="divide-y">
              {steps.map((step, i) => <li key={i} className="flex flex-wrap items-center gap-2 py-2.5 text-sm">
                <time className="text-xs text-muted-foreground tabular-nums" title={new Date(step.time).toLocaleString()}>{new Date(step.time).toLocaleTimeString()}</time>
                <span className={step.action === 'join' ? 'text-status-success' : 'text-muted-foreground'}>{t('botPath.' + step.action)}</span>
                <strong className="break-all">{names.get(step.instanceId) ?? '#' + step.instanceId}{step.alias && ' → ' + step.alias}</strong>
              </li>)}
            </ol>
          </>}
      </ScrollableDialogBody>
      <DialogFooter>
        <Button variant="outline" disabled={logs.isFetching || !valid} onClick={() => window.stoppedAt ? void logs.refetch() : setNow(Date.now())}>{t('common.refresh')}</Button>
        <Button onClick={onClose}>{t('common.close')}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
}
