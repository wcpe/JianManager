import { useState } from 'react'
import { isAxiosError } from 'axios'
import { useTranslation } from 'react-i18next'
import { CheckCircle2, HardDriveDownload, LoaderCircle, ScanSearch } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { NativeSelect, NativeSelectOption } from '@jianmanager/ui/components/native-select'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { InstancePicker } from '@/components/instances/InstancePicker'
import { useNodes } from '@/api/nodes'
import { type CatalogEntry, type useDistributeArtifact, useRuntimePluginSnapshot } from '@/api/artifactCatalog'
import { formatFileSize } from '@/lib/shared/format-file-size'

type Distribution = ReturnType<typeof useDistributeArtifact>

function operationError(error: unknown) {
  if (isAxiosError<{ error?: string }>(error)) {
    if (error.response?.status === 403) return 'artifactCatalog.ops.denied'
    const code = error.response?.data?.error
    if (code === 'NODE_UNSUPPORTED' || code === 'NODE_OFFLINE' || code === 'NODE_NOT_FOUND') return 'artifactCatalog.ops.' + code
    if (code === 'CHECKSUM_MISMATCH' || code === 'ASSET_UNAVAILABLE') return 'artifactCatalog.errors.' + code
  }
  return 'artifactCatalog.ops.notConfirmed'
}

export function CacheDistribution({ entry, distribution }: { entry: CatalogEntry; distribution: Distribution }) {
  const { t } = useTranslation()
  const nodes = useNodes()
  const [nodeId, setNodeId] = useState(distribution.variables?.nodeId ?? 0)
  const selected = nodes.data?.find((node) => node.id === nodeId)
  const ready = selected?.status === 1 && selected.tunnelConnected && !nodes.isError
  const pending = distribution.isPending
  const receipt = distribution.data
  return (
    <section className="space-y-4">
      <p className="text-sm leading-relaxed text-muted-foreground">{t('artifactCatalog.ops.distributeHint')}</p>
      <div className="flex flex-wrap items-center gap-2">
        <NativeSelect className="min-w-0 flex-1" aria-label={t('artifactCatalog.ops.node')} value={nodeId || ''}
          disabled={pending || !nodes.data?.length || nodes.isError} onChange={(event) => {
            setNodeId(Number(event.target.value))
            distribution.reset()
          }}>
          <NativeSelectOption value="">{t(nodes.isLoading ? 'common.loading' : 'artifactCatalog.ops.node')}</NativeSelectOption>
          {nodes.data?.map((node) => {
            const offline = node.status !== 1 || !node.tunnelConnected
            return <NativeSelectOption key={node.id} value={node.id} disabled={offline}>
              {node.name} · #{node.id}{offline ? ' · ' + t('artifactCatalog.ops.offline') : ''}
            </NativeSelectOption>
          })}
        </NativeSelect>
        <Button size="sm" className="max-sm:w-full" disabled={!ready || pending || !!receipt}
          onClick={() => distribution.mutate({ entry, nodeId })}>
          {pending ? <LoaderCircle className="animate-spin motion-reduce:animate-none" /> : <HardDriveDownload />}
          {t(pending ? 'artifactCatalog.ops.sending' : 'artifactCatalog.ops.send')}
        </Button>
      </div>
      {nodes.isError && <p role="alert" className="text-sm text-danger-ink">
        {t('artifactCatalog.ops.nodeError')} <Button size="xs" variant="outline" onClick={() => void nodes.refetch()}>{t('common.retry')}</Button>
      </p>}
      {!nodes.isError && nodes.data && !nodes.data.some(n => n.status === 1 && n.tunnelConnected) &&
        <p role="status" className="text-sm text-muted-foreground">{t('artifactCatalog.ops.noNodes')}</p>}
      {distribution.isError && <p role="alert" className="text-sm text-danger-ink">{t(operationError(distribution.error))}</p>}
      {receipt && <div role="status" className="space-y-2 rounded-lg border border-status-success/30 bg-status-success/5 p-3 text-sm">
        <div className="flex items-center gap-2 font-medium"><CheckCircle2 className="size-4 text-status-success" />{t('artifactCatalog.ops.received')}</div>
        <p>{t('artifactCatalog.ops.receipt', { node: receipt.nodeId, version: receipt.versionId, size: formatFileSize(receipt.size) })}</p>
        <code className="block select-all break-all text-xs text-muted-foreground">{receipt.sha256}</code>
      </div>}
    </section>
  )
}

export function RuntimeCheck({ entry }: { entry: CatalogEntry }) {
  const { t, i18n } = useTranslation()
  const [instance, setInstance] = useState<{ id: number; name: string } | null>(null)
  const [choice, setChoice] = useState('')
  const request = useRuntimePluginSnapshot()
  const snapshot = request.data?.instanceId === instance?.id ? request.data : undefined
  const candidate = snapshot?.plugins.find((p) => p.name.toLowerCase() === entry.assetName?.toLowerCase())
  const plugin = snapshot?.plugins.find((p) => p.name === (choice || candidate?.name))
  return (
    <section className="space-y-3">
      <p className="text-sm leading-relaxed text-muted-foreground">{t('artifactCatalog.ops.runtimeHint')}</p>
      <div className="flex flex-wrap items-center gap-2">
        <InstancePicker className="min-w-0 flex-1 max-sm:basis-full" ariaLabel={t('artifactCatalog.ops.instance')}
          placeholder={t('artifactCatalog.ops.instance')} value={instance?.id} valueLabel={instance?.name}
          onChange={(id, row) => { setInstance(id && row ? { id, name: row.name } : null); setChoice(''); request.reset() }} />
        <Button size="sm" disabled={!instance || request.isPending} className="max-sm:w-full" onClick={() => {
          if (instance) { setChoice(''); request.mutate(instance.id) }
        }}>
          {request.isPending ? <LoaderCircle className="animate-spin motion-reduce:animate-none" /> : <ScanSearch />}
          {t(request.isPending ? 'artifactCatalog.ops.checking' : 'artifactCatalog.ops.check')}
        </Button>
      </div>
      {request.isError && <p role="alert" className="text-sm text-danger-ink">{t(
        isAxiosError(request.error) && request.error.response?.status === 403 ? 'artifactCatalog.ops.denied' : 'artifactCatalog.ops.unavailable',
      )}</p>}
      {snapshot && (
        <div className="space-y-3 rounded-lg border p-3">
          <p className="break-words text-xs text-muted-foreground">{t('artifactCatalog.ops.sample', {
            name: instance?.name, count: snapshot.plugins.length, time: snapshot.checkedAt.toLocaleTimeString(i18n.language),
          })}</p>
          {snapshot.plugins.length > 0 && <NativeSelect aria-label={t('artifactCatalog.ops.plugin')} className="w-full" value={plugin?.name ?? ''}
            onChange={e => setChoice(e.target.value)}>
            <NativeSelectOption value="">{t('artifactCatalog.ops.plugin')}</NativeSelectOption>
            {snapshot.plugins.map(p => <NativeSelectOption key={p.name} value={p.name}>{p.name}</NativeSelectOption>)}
          </NativeSelect>}
          {plugin ? <div role="status" className="space-y-2 text-sm">
            <div className="flex flex-wrap items-center gap-2">
              <code className="break-all">{plugin.name} · {plugin.version}</code>
              <StatusBadge level={plugin.enabled ? 'success' : 'warning'} label={t(plugin.enabled ? 'artifactCatalog.ops.enabled' : 'artifactCatalog.ops.disabled')} />
            </div>
            {entry.state === 'registered' && <p className="break-all">{t(
              plugin.version === entry.version ? 'artifactCatalog.ops.sameVersion' : 'artifactCatalog.ops.otherVersion',
              { version: entry.version })}</p>}
          </div> : <p role="status" className="text-sm text-muted-foreground">{t(snapshot.plugins.length ? 'artifactCatalog.ops.choosePlugin' : 'artifactCatalog.ops.noPlugins')}</p>}
        </div>
      )}
    </section>
  )
}
