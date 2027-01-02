import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowRightLeft } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { Input } from '@jianmanager/ui/components/input'
import { usePlayerEvents } from '@/api/players'
import { formatEventTime } from '@/lib/format/event-time'

interface Props { instanceId: number; instanceName: string; running: boolean }

export function InstancePlayerTrail({ instanceId, instanceName, running }: Props) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <div className="mb-2 flex justify-end">
      <Button type="button" variant="outline" size="sm" onClick={() => setOpen(true)} disabled={!running}
        data-testid="player-trail-open">
        <ArrowRightLeft className="size-3.5" />{t('opsDetail.trail')}
      </Button>
      {open && running && (
        <Dialog open onOpenChange={setOpen}>
          <DialogContent className={scrollableDialogContentClass} data-testid="player-trail">
            <DialogHeader>
              <DialogTitle>{t('opsDetail.trail')} · {instanceName}</DialogTitle>
              <DialogDescription>{t('opsDetail.trailHint')}</DialogDescription>
            </DialogHeader>
            <TrailEvents key={instanceId} instanceId={instanceId} />
          </DialogContent>
        </Dialog>
      )}
    </div>
  )
}

/** 仅在打开期间订阅当前实例的进退服及跨服事件，不把聊天原文放入运维轨迹。 */
function TrailEvents({ instanceId }: { instanceId: number }) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const { connected, events, roster, rosterIncomplete } = usePlayerEvents(instanceId)
  const query = search.trim().toLowerCase()
  const filtered = events.filter(e => e.instanceId === instanceId &&
    ['player_join','player_quit','cross_server'].includes(e.type) &&
    (!query || e.playerName?.toLowerCase().includes(query)))
  return (
    <ScrollableDialogBody className="space-y-3">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className={connected ? 'text-status-success' : 'text-status-warning'}>
          {t(connected ? 'opsDetail.probeLive' : 'opsDetail.probeMissing')}
        </span>
        {connected && <span>{t('opsDetail.roster', { count: roster.length })}{rosterIncomplete && ' +'}</span>}
      </div>
      <Input type="search" value={search} onChange={event => setSearch(event.target.value)}
        placeholder={t('opsDetail.findPlayer')} aria-label={t('opsDetail.findPlayer')} />
      {!filtered.length && <p className="py-4 text-center text-sm text-muted-foreground">{t('opsDetail.noEvents')}</p>}
      <ol className="divide-y">
        {filtered.map((e, i) => (
          <li key={`${e.timestamp}-${i}`} className="flex flex-wrap items-center gap-2 py-2 text-xs">
            <time className="text-muted-foreground">{formatEventTime(e.timestamp)}</time>
            <strong className="break-all">{e.playerName || '—'}</strong>
            <span>{t('players.evt_' + e.type)}</span>
            <span className="break-all text-muted-foreground">
              {e.type === 'cross_server' ? [e.fromServer || '—', e.toServer || '—'].join(' → ') : e.server || e.instanceName}
            </span>
          </li>
        ))}
      </ol>
    </ScrollableDialogBody>
  )
}
