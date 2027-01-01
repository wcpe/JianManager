import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router'
import { useIsFetching, useQueryClient } from '@tanstack/react-query'
import { Files, FolderGit2, GitBranch, KeyRound, Layers, Plus, RefreshCw } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { PageHeader, PageShell, PageSkeleton } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@jianmanager/ui/components/select'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import { usePermissionsStore } from '@/stores/permissions'
import { useAuthStore } from '@/stores/auth'
import {
  useCreateGitOpsWorkspace, useGitOpsWorkspace, useGitOpsWorkspaces, useWorkspaceBusy, useWorkspaceKey,
  workspaceErrorCode, type GitOpsWorkspace,
} from '@/api/gitOpsWorkspace'
import { validBranchName } from '@/api/gitHubSource'
import { Field, Pager, WorkspaceDialog, WorkspaceError } from './gitops/WorkspaceUI'
import WorkspaceFiles from './gitops/WorkspaceFiles'
import { BranchHistory, GitActions, RebaseConflicts } from './gitops/WorkspaceGit'
import { WorkspaceBaselines, ReferencePreflight } from './gitops/WorkspaceBaselines'

/** 读权限是页面入口；远端写入、实例相关操作另有更严格的门槛。 */
interface Access {
  write: boolean
  push: boolean
  readInstances: boolean
  override: boolean
}

export default function GitOpsWorkspacePage() {
  const { t } = useTranslation()
  const owner = useAuthStore(s => s.claimsUserId)
  const loaded = usePermissionsStore(s => s.loaded)
  const read = usePermissionsStore(s => s.hasPerm('workspace.read'))
  const write = usePermissionsStore(s => s.hasPerm('workspace.write'))
  const push = usePermissionsStore(s => s.hasPerm('workspace.push'))
  const readInstances = usePermissionsStore(s => s.hasPerm('instance.read'))
  const manage = usePermissionsStore(s => s.hasPerm('instance.write'))
  if (!loaded) return <PageSkeleton aria-label={t('common.loading')} />
  if (!read) return <p role="alert" className="p-4 text-sm text-danger-ink">{t('gitOps.denied')}</p>
  // 会话或权限改变后卸载所有编辑弹窗与预检结果，避免上一操作员的草稿被继承。
  return <Workbench key={[owner, write, push, readInstances, manage].join(':')}
    write={write} push={write && push} readInstances={readInstances} override={write && readInstances && manage} />
}

function Workbench(access: Access) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const [params, setParams] = useSearchParams()
  const raw = params.get('workspaceId')
  const selected = raw && /^[1-9]\d*$/.test(raw) && Number.isSafeInteger(Number(raw)) ? Number(raw) : undefined
  function setSelected(id?: number) {
    const next = new URLSearchParams(params)
    if (id) next.set('workspaceId', String(id))
    else next.delete('workspaceId')
    setParams(next, { replace: true })
  }
  const [creating, setCreating] = useState(false)
  const list = useGitOpsWorkspaces(page)
  const client = useQueryClient()
  const key = useWorkspaceKey()
  const fetching = useIsFetching({ queryKey: key }) > 0
  const busy = useWorkspaceBusy()
  const code = workspaceErrorCode(list.error)
  const denied = code === 'FORBIDDEN' || code === 'UNAUTHORIZED'
  const rows = denied ? [] : list.data?.items ?? []
  // 深链允许打开首屏以外的导入回执；未授权时不回退到其他工作区。
  const current = selected ? rows.find(item => item.id === selected) ?? { id: selected } : rows[0]
  const requested = params.get('tab') ?? ''
  const tab = ['history', 'baselines', ...(access.readInstances ? ['preflight'] : [])].includes(requested) ? requested : 'files'
  const setTab = (next: string) => {
    const query = new URLSearchParams(params)
    if (next === 'files') query.delete('tab')
    else query.set('tab', next)
    setParams(query)
  }
  const inGit = tab === 'files' || tab === 'history'
  return <PageShell>
    <PageHeader title={t('nav.gitOpsWorkspace')} description={t('gitOps.description')} actions={
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" size="sm" disabled={fetching || busy} onClick={() => client.invalidateQueries({ queryKey: key })}>
          <RefreshCw aria-hidden className={fetching ? 'motion-safe:animate-spin' : ''} />{t('common.refresh')}
        </Button>
        {access.write && inGit && !denied && <Button size="sm" disabled={busy || list.isPending} onClick={() => setCreating(true)}>
          <Plus aria-hidden />{t('gitOps.create')}
        </Button>}
      </div>
    } />
    <WorkspaceError error={list.error} />
    {list.isError && current && <p className="text-sm text-muted-foreground">{t('gitOps.lastKnown')}</p>}
    {!denied && <Tabs value={tab} onValueChange={setTab} className="min-w-0 gap-4">
      <div className="overflow-x-auto">
        <TabsList aria-label={t('nav.gitOpsWorkspace')}>
          <TabsTrigger disabled={busy} value="files"><Files aria-hidden />{t('gitOps.filesTab')}</TabsTrigger>
          <TabsTrigger disabled={busy} value="history"><GitBranch aria-hidden />{t('gitOps.historyTab')}</TabsTrigger>
          <TabsTrigger disabled={busy} value="baselines"><Layers aria-hidden />{t('gitOps.baselinesTab')}</TabsTrigger>
          {access.readInstances && <TabsTrigger disabled={busy} value="preflight"><KeyRound aria-hidden />{t('gitOps.preflightTab')}</TabsTrigger>}
        </TabsList>
      </div>
      {inGit && <>
        {list.isPending && <PageSkeleton aria-label={t('common.loading')} />}
        {!current && list.isSuccess && <Panel><EmptyState icon={<FolderGit2 />} title={t('gitOps.empty')}
          description={t(access.write ? 'gitOps.emptyHint' : 'gitOps.readOnly')} /></Panel>}
        {current && <div className="flex flex-wrap items-center justify-between gap-3">
          <Select value={String(current.id)} onValueChange={value => setSelected(Number(value))} disabled={busy}>
            <SelectTrigger className="max-w-full min-w-0" aria-label={t('gitOps.choose')}><SelectValue /></SelectTrigger>
            <SelectContent>
              {!('branch' in current) && <SelectItem value={String(current.id)}>#{current.id}</SelectItem>}
              {rows.map(row => <SelectItem key={row.id} value={String(row.id)}>#{row.id} · {row.branch}</SelectItem>)}
            </SelectContent>
          </Select>
          <Pager page={page} hasMore={page * 50 < (list.data?.total ?? 0)} onPage={next => { setSelected(undefined); setPage(next) }} disabled={busy} />
        </div>}
        {current && <WorkspaceDetail key={current.id} summary={current} history={tab === 'history'}
          write={access.write && !list.isError} push={access.push && !list.isError} />}
      </>}
      <TabsContent value="baselines"><WorkspaceBaselines write={access.write} override={access.override} readInstances={access.readInstances} /></TabsContent>
      {access.readInstances && <TabsContent value="preflight"><ReferencePreflight /></TabsContent>}
    </Tabs>}
    {creating && !denied && <CreateWorkspace onClose={() => setCreating(false)} onCreate={id => {
      setCreating(false); setPage(1); setParams({ workspaceId: String(id) })
    }} />}
  </PageShell>
}

/** 详情接口独立核对所有者和版本；读失败只能看上次成功的头，不允许在过期视图下操作。 */
interface DetailProps { summary: GitOpsWorkspace | { id: number }; history: boolean; write: boolean; push: boolean }

function WorkspaceDetail({ summary, history, write, push }: DetailProps) {
  const { t } = useTranslation()
  const detail = useGitOpsWorkspace(summary.id)
  const ws = detail.data ?? ('headCommit' in summary ? summary : undefined)
  const code = workspaceErrorCode(detail.error)
  if (code === 'FORBIDDEN' || code === 'UNAUTHORIZED' || code === 'NOT_FOUND') return <WorkspaceError error={detail.error} />
  if (!ws) return detail.isPending ? <PageSkeleton aria-label={t('common.loading')} /> : <WorkspaceError error={detail.error} />
  const conflict = ws.state === 'conflict'
  const canEdit = write && !conflict && detail.isSuccess
  return <>
    <WorkspaceError error={detail.error} />
    <Panel bodyClassName="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <GitBranch aria-hidden className="size-4 text-primary" />
          <strong className="break-all">{ws.branch}</strong>
          <StatusBadge label={t(`gitOps.state.${ws.state}`)} level={conflict ? 'danger' : ws.state === 'ready' ? 'success' : 'warning'} />
          {ws.branchPending && <StatusBadge label={t('gitOps.pendingBranch')} level="warning" />}
          {!write && <StatusBadge label={t('gitOps.readOnly')} level="neutral" />}
        </div>
        {canEdit && <GitActions ws={ws} push={push} />}
      </div>
      <div className="grid gap-2 text-xs text-muted-foreground lg:grid-cols-2">
        <div className="min-w-0 space-y-1">
          <p>{t(detail.isError ? 'gitOps.lastKnown' : 'gitOps.head')}</p>
          <code className="block break-all text-foreground">{ws.headCommit}</code>
        </div>
        <div className="min-w-0 space-y-1">
          <p>{t('gitOps.revisions', { owner: ws.ownerId, source: ws.sourceRevision, revision: ws.revision })}</p>
          {ws.baseCommit && ws.headCommit !== ws.baseCommit && <p>{t('gitOps.base')} <code className="break-all">{ws.baseCommit}</code></p>}
          {ws.rebaseCommit && <p>{t('gitOps.onto')} <code className="break-all">{ws.rebaseCommit}</code></p>}
        </div>
      </div>
    </Panel>
    {detail.isSuccess && <>
      {conflict && <RebaseConflicts ws={ws} write={write} />}
      <TabsContent value="files"><WorkspaceFiles ws={ws} write={canEdit} /></TabsContent>
      <TabsContent value="history">{history && <BranchHistory key={`${ws.branch}:${ws.headCommit}`} ws={ws} write={canEdit} push={canEdit && push} />}</TabsContent>
    </>}
  </>
}

function CreateWorkspace({ onClose, onCreate }: { onClose: () => void; onCreate: (id: number) => void }) {
  const { t } = useTranslation()
  const [branch, setBranch] = useState('')
  const create = useCreateGitOpsWorkspace()
  const valid = validBranchName(branch)
  return <WorkspaceDialog title={t('gitOps.create')} description={t('gitOps.emptyHint')} onClose={onClose} pending={create.isPending}
    error={create.error} submit={{ label: t('gitOps.checkoutWorkspace'), disabled: !valid, onClick: () => create.mutate(branch, { onSuccess: ws => onCreate(ws.id) }) }}>
    <Field label={t('gitOps.branch')} value={branch} onChange={setBranch} disabled={create.isPending} placeholder="release/test" />
    {branch && !valid && <p className="text-xs text-danger-ink">{t('gitHubSource.invalidBranch')}</p>}
  </WorkspaceDialog>
}
