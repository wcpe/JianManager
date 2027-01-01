import { useState } from 'react'
import { useIsMutating } from '@tanstack/react-query'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { FileCheck2, FileInput, GitCompareArrows, GitPullRequest, Layers3 } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import { useImportScope } from '@/api/gitOpsImport'
import { usePermissionsStore } from '@/stores/permissions'
import { positiveId } from './gitops/importChecks'
import { ImportAlert } from './gitops/ImportDetails'
import ImportPreviewDialog from './gitops/ImportPreviewDialog'
import ImportReview from './gitops/ImportReview'
import PluginConfigPanel from './gitops/PluginConfigPanel'
import DriftPanel from './gitops/DriftPanel'
import ManagedFilesPanel from './gitops/ManagedFilesPanel'

export default function GitOpsImportPage() {
  const { t } = useTranslation()
  const scope = useImportScope()
  const loaded = usePermissionsStore(s => s.loaded)
  const canRead = usePermissionsStore(s => s.hasPerm('workspace.read'))
  const canWrite = usePermissionsStore(s => s.hasPerm('workspace.write'))
  const canReadInstances = usePermissionsStore(s => s.hasPerm('instance.read'))
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!canRead) return <ImportAlert error="FORBIDDEN" />
  // 身份或权限变化时清理未提交的选择、附加采集和手工内容。
  return <ImportConsole key={scope} canWrite={canWrite} canReadInstances={canReadInstances} />
}

/** 工作区读者可独立预览；实例相关请求和写操作分别受附加权限控制。 */
function ImportConsole({ canWrite, canReadInstances }: { canWrite: boolean; canReadInstances: boolean }) {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const { pathname } = useLocation()
  const navigate = useNavigate()
  const batchId = positiveId(params.get('batchId') ?? '')
  const tab = pathname.split('/')[2] ?? 'imports'
  const headers = {
    managed: ['nav.gitManaged', 'gitRelease.managedHint'],
    plugins: ['nav.gitPlugins', 'gitRelease.pluginsHint'],
    drift: ['nav.gitDrift', 'gitRelease.driftHint'],
    imports: ['nav.gitOpsImport', 'gitRelease.importHint'],
  } as const
  const [title, description] = headers[tab as keyof typeof headers] ?? headers.imports
  const select = (next: string) => {
    const query = new URLSearchParams()
    if (batchId) query.set('batchId', String(batchId))
    for (const name of ['environment', 'instanceId']) {
      const value = params.get(name)
      if (value) query.set(name, value)
    }
    navigate({ pathname: '/gitops/' + next, search: query.toString() })
  }
  const [creating, setCreating] = useState(false)
  const [generation, setGeneration] = useState(0)
  const confirming = useIsMutating({ mutationKey: ['gitops', 'confirm-import'] }) > 0
  function openBatch(id: number) {
    setCreating(false)
    setGeneration(value => value + 1)
    navigate('/gitops/imports?batchId=' + id)
  }
  if (tab !== 'imports' && !canReadInstances) return <ImportAlert error="FORBIDDEN" />
  return (
    <PageShell>
      <PageHeader title={t(title)} description={t(description)}
        actions={<Button size="sm" disabled={confirming} onClick={() => setCreating(true)}><FileInput aria-hidden />{t('gitOpsImport.new')}</Button>} />
      {!canWrite && <p className="text-sm text-muted-foreground">{t('gitOpsImport.readOnly')}</p>}
      <Tabs value={tab} onValueChange={select} activationMode="manual" className="gap-3">
        {canReadInstances && <TabsList className="grid h-auto w-full grid-cols-2 sm:flex sm:w-fit">
          <TabsTrigger value="imports"><GitPullRequest aria-hidden />{t('gitOpsImport.preview')}</TabsTrigger>
          <TabsTrigger value="plugins"><Layers3 aria-hidden />{t('gitOpsImport.plugins.title')}</TabsTrigger>
          <TabsTrigger value="drift"><GitCompareArrows aria-hidden />{t('gitOpsImport.drift')}</TabsTrigger>
          <TabsTrigger value="managed"><FileCheck2 aria-hidden />{t('gitOpsImport.managed')}</TabsTrigger>
        </TabsList>}
        <TabsContent value="imports" className="min-w-0">
          {batchId ? <ImportReview key={`${batchId}:${generation}`} batchId={batchId} canWrite={canWrite} />
            : params.has('batchId') ? <ImportAlert error="INVALID_REQUEST" />
              : <Panel><EmptyState icon={<GitPullRequest />} title={t('gitOpsImport.empty')} description={t('gitOpsImport.emptyHint')} /></Panel>}
        </TabsContent>
        {canReadInstances && <TabsContent value="plugins" className="min-w-0"><PluginConfigPanel onCreated={openBatch} /></TabsContent>}
        {canReadInstances && <TabsContent value="drift" className="min-w-0"><DriftPanel /></TabsContent>}
        {canReadInstances && <TabsContent value="managed" className="min-w-0"><ManagedFilesPanel batchId={batchId ?? undefined} instanceId={positiveId(params.get('instanceId') ?? '') ?? undefined} /></TabsContent>}
      </Tabs>
      {creating && <ImportPreviewDialog canReadInstances={canReadInstances} onClose={() => setCreating(false)} onCreated={openBatch} />}
    </PageShell>
  )
}
