import { useTranslation } from 'react-i18next'
import { CheckCircle2, RefreshCw, Route } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import type { useBotEntry, useBotRouteCheck } from '@/lib/bot-load/use-bot-entry'

export function RouteResult({ check }: { check: ReturnType<typeof useBotRouteCheck> }) {
  const { t } = useTranslation()
  const route = check.data
  return <div className="space-y-1 rounded-lg border bg-muted/25 p-2.5 text-xs leading-relaxed" data-testid="route-result" role="status">
    <div className="flex items-center justify-between gap-2">
      <span className="inline-flex min-w-0 items-center gap-1.5 font-medium">
        <Route className="size-4 shrink-0" />
        {check.isFetching ? t('botPath.checking') : check.isError || !route ? t('botPath.unavailable') :
          <span className="break-all">{route.kind} · {route.proxyName}:{route.port} → {route.alias} · {route.instanceName}</span>}
      </span>
      <Button size="xs" type="button" variant="ghost" aria-label={t('botPath.recheck')} disabled={check.isFetching} onClick={() => void check.refetch()}><RefreshCw className="size-3.5" /></Button>
    </div>
    {!check.isFetching && !check.isError && route && <>
      {route.ready && <p className="flex items-center gap-1 text-status-success"><CheckCircle2 className="size-3.5" />{t('botPath.registrationOk')}</p>}
      <p>{t('botPath.default', { alias: route.defaultAlias || '—' })}</p>
      {route.blockers.map((code, i) => <p key={i} className="text-destructive">{t('botPath.' + code, code)}</p>)}
      {route.warnings.map((code, i) => <p key={i} className="text-status-warning">{t('botPath.' + code, code)}</p>)}
    </>}
  </div>
}

export function BotEntry({ entry, onChange, disabled }: {
  entry: ReturnType<typeof useBotEntry>
  onChange: () => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  return <div className="space-y-2">
    <Select value={entry.proxyId ? String(entry.proxyId) : 'direct'} disabled={disabled}
      onValueChange={id => { entry.select(id === 'direct' ? null : Number(id)); onChange() }}>
      <SelectTrigger className="w-full min-w-0" aria-label={t('botPath.entry')} data-testid="bot-entry">
        <span className="text-muted-foreground">{t('botPath.entry')}</span><SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="direct">{t('botPath.direct')}</SelectItem>
        {entry.options.map(option => <SelectItem key={option.id} value={String(option.id)} disabled={!option.enabled}>
          {option.name}:{option.port} → {option.alias}{!option.enabled && ' · ' + t('botPath.disabled')}
        </SelectItem>)}
      </SelectContent>
    </Select>
    {entry.proxyId ? <RouteResult check={entry.check} /> :
      <p className="text-xs text-muted-foreground">{t(entry.failed ? 'botPath.topologyError' : entry.loading ? 'common.loading' : entry.options.length ? 'botPath.chooseProxy' : 'botPath.noProxy')}</p>}
  </div>
}
