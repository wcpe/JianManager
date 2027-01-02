import { Link } from 'react-router'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { FolderGit2, GitBranch, GitCommitHorizontal, Pause, Pencil, Play, RefreshCw, RotateCw } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { usePermissionsStore } from '@/stores/permissions'
import { sourceErrorCode, useGitHubSource, useSaveGitHubSource, useSyncGitHubSource, type GitHubSource } from '@/api/gitHubSource'
import { useSetupStatus } from '@/api/setup'
import BindingDialog from './gitops/BindingDialog'

const LEVEL = { pending: 'warning', syncing: 'info', ready: 'success', error: 'danger', disabled: 'neutral' } as const

export default function GitHubSourcePage() {
  const { t } = useTranslation()
  const loaded = usePermissionsStore(s => s.loaded)
  const admin = usePermissionsStore(s => s.isPlatformAdmin)
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!admin) return <p role="alert" className="p-4 text-sm text-danger-ink">{t('gitHubSource.errors.FORBIDDEN')}</p>
  return <SourceManager />
}

function SourceManager() {
  const { t } = useTranslation()
  const query = useGitHubSource()
  const guided = useSetupStatus().data?.guided
  const canRead = usePermissionsStore(s => s.hasPerm('workspace.read'))
  const toggle = useSaveGitHubSource()
  const sync = useSyncGitHubSource()
  const [editing, setEditing] = useState(false)
  const busy = sync.isPending || toggle.isPending
  const code = query.isError ? sourceErrorCode(query.error) : null
  const actionError = toggle.error ?? sync.error
  const actionCode = actionError ? sourceErrorCode(actionError) : null
  const denied = [code, actionCode].some(c => c === 'UNAUTHORIZED' || c === 'FORBIDDEN')
  const source = denied ? undefined : query.data

  function clearErrors() {
    toggle.reset()
    sync.reset()
  }

  async function reload() {
    clearErrors()
    const result = await query.refetch()
    if (!result.isError) return result.data
  }

  if (query.isPending) return <PageSkeleton aria-label={t('common.loading')} />
  return (
    <PageShell>
      <PageHeader title={t('nav.gitHubSource')} description={t('gitHubSource.description')}
        actions={
          <Button type="button" size="sm" variant="outline" disabled={busy || query.isFetching} onClick={reload}>
            <RefreshCw aria-hidden className={query.isFetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}
          </Button>
        }
      />
      {guided&&<div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-muted/30 p-4">
        <div className="min-w-40 flex-1 text-sm"><strong>{t('diagnostic.localMirror')}</strong>
        <p className="mt-1 text-muted-foreground">{t('diagnostic.localHint')}</p></div>
        <Button asChild variant="outline"><Link to="/setup?section=git">{t('diagnostic.manageLocal')}</Link></Button>
      </div>}
      {(code || actionCode) && (
        <div role="alert" className="rounded-md bg-danger-weak px-3 py-2 text-sm text-danger-ink">
          {t(`gitHubSource.errors.${code || actionCode}`)}
        </div>
      )}
      {!guided && source === null && !code && (
        <Panel>
          <EmptyState icon={<FolderGit2 />} title={t('gitHubSource.empty')} description={t('gitHubSource.emptyHint')}
            action={<Button onClick={() => setEditing(true)}><GitBranch aria-hidden />{t('gitHubSource.bind')}</Button>} />
        </Panel>
      )}
      {source && (
        <>
          <Panel bodyClassName="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <FolderGit2 className="size-5 shrink-0 text-primary" aria-hidden />
                <h2 className="min-w-0 font-semibold break-all">{source.owner}/{source.repo}</h2>
                <span className="inline-flex min-w-0 items-center gap-1 rounded bg-muted px-2 py-1 font-mono text-xs">
                  <GitBranch aria-hidden className="size-3.5 shrink-0" /><span className="break-all">{source.branch}</span>
                </span>
                <span role="status">
                  {code ? <StatusBadge level="warning" label={t('gitHubSource.stale')} /> : (
                    <StatusBadge level={LEVEL[source.state]} label={t(`gitHubSource.state.${source.state}`)}
                      pulse={source.state === 'syncing'} />
                  )}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {!guided&&<Button size="sm" variant="outline" disabled={busy || !!code}
                  onClick={() => { clearErrors(); setEditing(true) }}>
                  <Pencil aria-hidden />{t('gitHubSource.edit')}
                </Button>}
                <Button size="sm" variant="outline" disabled={busy || !!code} onClick={() => {
                  sync.reset()
                  toggle.mutate({ ...source, enabled: !source.enabled }, {
                    onError: () => { void query.refetch() },
                  })
                }}>
                  {source.enabled ? <Pause aria-hidden /> : <Play aria-hidden />}
                  {t(source.enabled ? 'gitHubSource.disable' : 'gitHubSource.enable')}
                </Button>
                <Button size="sm" disabled={busy || !!code || !source.enabled || source.state === 'syncing'} onClick={() => {
                  toggle.reset()
                  sync.mutate(undefined, { onSuccess: () => toast.success(t('gitHubSource.accepted')) })
                }}>
                  <RotateCw aria-hidden />{t('gitHubSource.sync')}
                </Button>
              </div>
            </div>
            {source.state === 'error' && (
              <p role="alert" className="rounded-md bg-danger-weak px-3 py-2 text-sm text-danger-ink">
                {t(`gitHubSource.errors.${sourceErrorCode(source.lastErrorCode)}`)}
              </p>
            )}
            <SourceDetails source={source} />
            {source.state === 'ready' && !code && canRead && <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-3">
              <p className="text-sm text-muted-foreground">{t('gitRelease.sourceReady')}</p>
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="outline" asChild><Link to="/gitops/workspaces">{t('nav.gitOpsWorkspace')}</Link></Button>
                <Button size="sm" asChild><Link to="/gitops/imports">{t('nav.gitOpsImport')}</Link></Button>
              </div>
            </div>}
          </Panel>
          <Panel icon={<GitCommitHorizontal className="size-4" aria-hidden />}
            title={t(source.commit ? 'gitHubSource.version' : 'gitHubSource.noVersion')}>
            {source.commit ? (
              <dl className="grid gap-4 lg:grid-cols-2">
                <Field label={t('gitHubSource.commit')}><code>{source.commit}</code></Field>
                <Field label={t('gitHubSource.tree')}><code>{source.tree}</code></Field>
              </dl>
            ) : <p className="text-sm text-muted-foreground">{t('gitHubSource.noVersionHint')}</p>}
          </Panel>
        </>
      )}
      {editing && source !== undefined && (
        <BindingDialog initial={source} onClose={() => setEditing(false)} onReload={reload} />
      )}
    </PageShell>
  )
}

function SourceDetails({ source }: { source: GitHubSource }) {
  const { t, i18n } = useTranslation()
  function timestamp(value: string | null) {
    return value ? <time dateTime={value} className="tabular-nums">{new Date(value).toLocaleString(i18n.language)}</time> : '—'
  }
  return (
    <dl className="grid gap-4 border-t pt-4 sm:grid-cols-2 lg:grid-cols-3">
      <Field label={t('gitHubSource.lastAttempt')}>{timestamp(source.lastAttemptAt)}</Field>
      <Field label={t('gitHubSource.lastSuccess')}>{timestamp(source.lastSuccessAt)}</Field>
      <Field label={t('gitHubSource.triggerLabel')}>{source.trigger ? t(`gitHubSource.trigger.${source.trigger}`) : '—'}</Field>
      <Field label={t('gitHubSource.pollSeconds')}>{source.pollSeconds}</Field>
      <Field label={t('gitHubSource.tokenEnv')}>
        {source.tokenEnv ? <code>{source.tokenEnv}</code> : t('gitHubSource.noToken')}
      </Field>
      <Field label={t('gitHubSource.webhookEnv')}>
        {source.webhookEnv ? <code>{source.webhookEnv}</code> : t('gitHubSource.noWebhook')}
      </Field>
    </dl>
  )
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 space-y-1">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="text-sm break-all">{children}</dd>
    </div>
  )
}
