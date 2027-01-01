import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ArrowRight, Layers3, ScanSearch } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Input } from '@jianmanager/ui/components/input'
import { Label } from '@jianmanager/ui/components/label'
import { Panel } from '@jianmanager/ui/components/panel'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { useInstances } from '@/api/instances'
import { useCreateImportPreview, useCurrentImportCommit, type ImportPreview, type PluginReview } from '@/api/gitOpsImport'
import { useAdoptPlugins, usePluginApproval, usePluginImpact, usePluginManifest } from '@/api/gitOpsPlugins'
import { useManagedFiles } from '@/api/gitOpsManagedFiles'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { envOf, parseTags } from '@/lib/instances/instance-grouping'
import { usePermissionsStore } from '@/stores/permissions'
import { ImportAlert } from './ImportDetails'

const levels = ['global', 'environment', 'type', 'instance'] as const

export function PluginFields({ review }: { review: PluginReview }) {
  const { t } = useTranslation()
  const keys = Object.keys(review.origins).sort((a, b) => Number(review.changed.includes(b)) - Number(review.changed.includes(a)) || a.localeCompare(b))
  return <details className="min-w-0 space-y-2 text-xs">
    <summary className="cursor-pointer py-1 text-muted-foreground hover:text-foreground">
      <span className="font-medium text-foreground">{t('gitOpsImport.plugins.fields')}</span>
      {' · '}{t(`gitOpsImport.plugins.mode.${review.mode}`)} · {t('gitOpsImport.plugins.changes', { total: keys.length, changed: review.changed.length })}
    </summary>
    <ul className="divide-y rounded-md border px-2">
      {keys.map(key => <li key={key} className="flex flex-wrap items-center gap-2 py-2">
        <code className="min-w-32 flex-1 break-all">{key}</code>
        <span className="text-muted-foreground">{t(`gitOpsImport.plugins.layer.${review.origins[key]}`)}</span>
        {review.remove?.includes(key) && <StatusBadge level="danger" label={t('gitOpsImport.plugins.remove')} />}
        {review.allowCreate?.includes(key) && <StatusBadge level="info" label={t('gitOpsImport.plugins.allowCreate')} />}
        <StatusBadge level={review.changed.includes(key) ? 'warning' : 'success'}
          label={t(review.changed.includes(key) ? 'gitOpsImport.plugins.different' : 'gitOpsImport.plugins.same')} />
      </li>)}
    </ul>
  </details>
}

/** Compare only explicitly checked instances. Changing the scope discards prior evidence. */
export default function PluginConfigPanel({ onCreated }: { onCreated: (id: number) => void }) {
  const { t } = useTranslation()
  const admin = usePermissionsStore(s => s.isPlatformAdmin)
  const instances = useInstances()
  const current = useCurrentImportCommit()
  const impact = usePluginImpact()
  const preview = useCreateImportPreview()
  const [commit, setCommit] = useState('')
  const [params, setParams] = useSearchParams()
  const environment = params.get('environment') ?? ''
  const [keyword, setKeyword] = useState('')
  const [selected, setSelected] = useState<number[]>([])
  const candidates = (instances.data ?? []).filter(item => {
    const env = envOf(item)
    const tags = parseTags(item.tags)
    return env && tags.includes(`environment:${env}`) && tags.includes(`namespace:${env}`)
  })
  const environments = [...new Set(candidates.map(envOf))].sort()
  const env = environment || (environments.length === 1 ? (environments[0] ?? '') : '')
  const matches = candidates.filter(i => envOf(i) === env)
  const visible = matches.filter(item => (item.name + ' #' + item.id).toLowerCase().includes(keyword.trim().toLowerCase()))
  const ids = matches.filter(i => selected.includes(i.id)).map(i => i.id)
  const busy = impact.isPending || current.isPending || preview.isPending
  const error = instances.error ?? current.error ?? impact.error ?? preview.error
  const valid = ids.length > 0 && ids.length <= 64 && /^[a-f0-9]{40}$/.test(commit)
  const report = !error && impact.data?.environment === env && impact.data?.revision === commit &&
    impact.data.items.length === ids.length && impact.data.items.every(item => ids.includes(item.instanceId)) ? impact.data : null
  function reset() {
    impact.reset()
    preview.reset()
    current.reset()
  }
  return <Panel title={t('gitOpsImport.plugins.title')} icon={<Layers3 className="size-4" aria-hidden />} bodyClassName="space-y-4">
    <div className="flex flex-wrap items-center gap-2 text-sm">
      {levels.map((level, i) => <span key={level} className="inline-flex items-center gap-2">
        {i > 0 && <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden />}
        <span className="rounded-md bg-muted px-2 py-1">{t(`gitOpsImport.plugins.layer.${level}`)}</span>
      </span>)}
    </div>
    <p className="text-sm text-muted-foreground">{t('gitOpsImport.plugins.hint')}</p>
    <div className="grid items-end gap-3 md:grid-cols-[minmax(9rem,1fr)_minmax(0,3fr)]">
      <div className="space-y-1.5">
        <Label htmlFor="plugin-environment">{t('gitOpsImport.environment')}</Label>
        <Select value={env} disabled={busy || instances.isPending} onValueChange={next => { const query = new URLSearchParams(params); query.set('environment', next); setParams(query); setKeyword(''); setSelected([]); reset() }}>
          <SelectTrigger id="plugin-environment" className="w-full"><SelectValue placeholder={t('gitOpsImport.plugins.choose')} /></SelectTrigger>
          <SelectContent>{environments.map(name => <SelectItem key={name} value={name}>{name}</SelectItem>)}</SelectContent>
        </Select>
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="plugin-commit">{t('gitOpsImport.plugins.commit')}</Label>
        <div className="flex flex-wrap gap-2">
          <Input id="plugin-commit" value={commit} disabled={busy} autoComplete="off" className="min-w-40 flex-1 font-mono"
            placeholder={t('gitOpsImport.commitHint')} onChange={event => { setCommit(event.target.value.trim()); reset() }} />
          {admin && <Button variant="outline" disabled={busy} onClick={() => {
            reset()
            current.mutate(undefined, { onSuccess: value => setCommit(value ?? '') })
          }}>{t('gitOpsImport.currentCommit')}</Button>}
        </div>
      </div>
    </div>
    {instances.isPending && <p role="status" className="text-sm">{t('common.loading')}</p>}
    {!instances.isPending && !instances.isError && !candidates.length && <p className="text-sm text-muted-foreground">{t('gitOpsImport.plugins.noInstances')}</p>}
    {matches.length > 0 && <Input aria-label={t('gitRelease.findPlugin')} placeholder={t('gitRelease.findPlugin')} value={keyword} onChange={e => setKeyword(e.target.value)} />}
    {matches.length > 0 && !visible.length && <p className="text-sm text-muted-foreground">{t('gitRelease.empty')}</p>}
    {visible.length > 0 && <div className="grid max-h-60 gap-2 overflow-auto py-1 sm:grid-cols-2 xl:grid-cols-3">
      {visible.map(item => <Label key={item.id} className="flex cursor-pointer items-center gap-2 rounded-md border px-3 py-2 text-sm">
        <Checkbox checked={ids.includes(item.id)} disabled={busy || (!ids.includes(item.id) && ids.length >= 64)}
          onCheckedChange={on => { reset(); setSelected(on ? [...ids, item.id] : ids.filter(id => id !== item.id)) }} />
        <span className="min-w-0 break-all">{item.name}</span><span className="ml-auto text-xs text-muted-foreground">#{item.id}</span>
      </Label>)}
    </div>}
    <div className="flex flex-wrap items-center justify-between gap-2">
      <p className="text-xs text-muted-foreground">{t('gitOpsImport.plugins.count', { count: ids.length })}</p>
      <Button size="sm" disabled={!valid || busy} onClick={() => {
        preview.reset()
        impact.mutate({ environment: env, revision: commit, instanceIds: ids })
      }}><ScanSearch aria-hidden />{t(impact.isPending ? 'common.loading' : 'gitOpsImport.plugins.impact')}</Button>
    </div>
    {error && <ImportAlert error={error} />}
    {report && <ul className="min-w-0 divide-y border-t">
      {report.items.map(item => <li key={item.instanceId} className="space-y-2 py-3">
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <span className="font-medium break-all">{item.name}</span>
          <span className="text-xs text-muted-foreground">{item.serverType} · #{item.instanceId}</span>
          {!item.errorCode && <StatusBadge level={item.changed ? 'warning' : 'success'}
            label={t('gitOpsImport.plugins.summary', { files: Object.keys(item.entries).length, changed: item.changed })} />}
          <Button size="sm" variant="outline" className="ml-auto" disabled={!!item.errorCode || busy} onClick={() => {
            preview.mutate({ sourceType: 'plugin_git', sourceId: 1, revision: report.revision, environment: report.environment, instanceId: item.instanceId },
              { onSuccess: batch => { impact.reset(); onCreated(batch.id) } })
          }}>{t('gitOpsImport.plugins.review')}<ArrowRight aria-hidden /></Button>
        </div>
        {item.errorCode ? <ImportAlert error={item.errorCode} /> : <details>
          <summary className="cursor-pointer text-xs text-muted-foreground">{t('gitOpsImport.plugins.expand')}</summary>
          <ul className="divide-y">{Object.entries(item.entries).map(([path, review]) => <li key={path} className="py-2">
            <code className="text-sm break-all">{path}</code>
            <PluginFields review={review} />
          </li>)}</ul>
        </details>}
      </li>)}
    </ul>}
  </Panel>
}

/** Adoption never triggers delivery. Verification and requesting approval are
 * deliberately separate, and the manifest is pinned to the selected entries. */
export function PluginActions({ batch }: { batch: ImportPreview }) {
  const { t } = useTranslation()
  const canRead = usePermissionsStore(s => s.hasPerm('release.read') && s.hasPerm('instance.read'))
  const canAdopt = usePermissionsStore(s => s.hasPerm('instance.write') && s.hasPerm('workspace.write'))
  const canPublish = usePermissionsStore(s => s.hasPerm('release.read') && s.hasPerm('release.write'))
  const instanceId = batch.instanceId ?? 0
  const [confirm, setConfirm] = useState(false)
  const files = useManagedFiles(instanceId || null)
  const adopt = useAdoptPlugins()
  const verify = usePluginManifest()
  const submit = usePluginApproval()
  const entries = batch.entries.filter(e => e.selected && e.state === 'confirmed')
  const adopted = !files.isError && entries.every(e => files.data?.items.some(f => f.entryId === e.id && f.instanceId === instanceId &&
    f.batchId === batch.id && f.sourceCommit === batch.sourceCommit && f.expectedHash === e.sourceHash && f.path === e.targetPath))
  const error = files.error ?? adopt.error ?? verify.error ?? submit.error
  const busy = files.isFetching || adopt.isPending || verify.isPending || submit.isPending
  const verified = verify.data
  if (!instanceId || !entries.length || batch.state !== 'confirmed') return null
  return <div className="space-y-2 rounded-md border p-3">
    <p className="text-xs text-muted-foreground">{t('gitOpsImport.plugins.boundary', { instance: instanceId, count: entries.length })}</p>
    <div className="flex flex-wrap items-center gap-2">
      {adopted && <StatusBadge level="success" label={t('gitOpsImport.plugins.adopted')} />}
      {!adopted && canAdopt && <Button size="sm" disabled={busy || files.isError} onClick={() => setConfirm(true)}>{t('gitOpsImport.plugins.adopt')}</Button>}
      {adopted && canPublish && !submit.data && <Button size="sm" variant="outline" disabled={busy}
        onClick={() => { submit.reset(); verify.mutate(batch) }}>{t('gitOpsImport.plugins.verify')}</Button>}
      {canRead && adopted && verified && <Link className="text-sm text-primary hover:underline" to={'/gitops/manifests/' + verified.id}>{t('gitRelease.showManifest')}</Link>}
      {adopted && verified && <span className="text-xs">{t('gitOpsImport.plugins.verified', { id: verified.id })}</span>}
      {adopted && verified && canPublish && !submit.data && <Button size="sm" disabled={busy}
        onClick={() => submit.mutate({ instanceId, manifest: verified })}>{t('gitOpsImport.plugins.approval')}</Button>}
      {submit.data && <Button size="sm" variant="outline" asChild>
        <Link to={`/gitops/deliveries/${submit.data.id}`}>{t('gitOpsImport.plugins.delivery', { id: submit.data.id })}<ArrowRight aria-hidden /></Link>
      </Button>}
      {busy && <span role="status" className="text-sm">{t('common.loading')}</span>}
    </div>
    {error && <ImportAlert error={error} />}
    {confirm && canAdopt && <DangerConfirm open scope="group" title={t('gitOpsImport.plugins.adopt')}
      description={t('gitOpsImport.plugins.adoptHint', { count: entries.length, instance: instanceId })}
      confirmLabel={t('gitOpsImport.plugins.adoptConfirm')} pending={adopt.isPending} onCancel={() => setConfirm(false)} onConfirm={() => adopt.mutate({
        instanceId, batchId: batch.id, entryIds: entries.map(e => e.id), sourceCommit: batch.sourceCommit,
      }, { onSettled: () => setConfirm(false) })} />}
  </div>
}
