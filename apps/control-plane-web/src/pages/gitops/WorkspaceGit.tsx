import { WorkspaceReview } from "./WorkspaceReview"
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { GitBranch, GitPullRequest, History, Upload } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import {
  useBranchOperation, useGitOpsBranches, useGitOpsConflicts, useGitOpsDiff, useGitOpsHistory,
  useResolveConflict, useWorkspaceBusy, validConfigText,
  type GitOpsCommit, type GitOpsConflict, type GitOpsWorkspace,
} from '@/api/gitOpsWorkspace'
import { validBranchName } from '@/api/gitHubSource'
import { Difference, Field, ManagedText, Pager, TextPreview, WorkspaceDialog, WorkspaceError } from './WorkspaceUI'

/** 推送要以操作者确认的版本为准；不支持强推或跳过保护。 */
interface GitProps { ws: GitOpsWorkspace; push: boolean }

export function GitActions({ ws, push }: GitProps) {
  const { t } = useTranslation()
  const busy = useWorkspaceBusy()
  const action = useBranchOperation(ws.id)
  const [confirmed, setConfirmed] = useState<GitOpsWorkspace>()
  const [reviewOpen, setReviewOpen] = useState(false)
  const protectedBranch = /^(main|master)$/i.test(ws.branch)
  return <div className="flex min-w-0 flex-wrap items-center gap-2">
    <Button size="sm" variant="outline" disabled={busy || ws.branchPending} onClick={() => action.mutate({ action: 'rebase' })}>
      <GitPullRequest aria-hidden />{t('gitOps.rebase')}
    </Button>
    {push && <Button size="sm" disabled={busy || protectedBranch || (!ws.branchPending && ws.baseCommit === ws.headCommit)}
      onClick={() => setConfirmed(ws)}><Upload aria-hidden />{t('gitOps.push')}</Button>}
    {push && !protectedBranch && !ws.branchPending && ws.state === "ready" && ws.baseCommit === ws.headCommit && <>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => setReviewOpen(true)}>{t("privateAccess.pr")}</Button>
      {reviewOpen && <WorkspaceReview key={ws.headCommit} ws={ws} onClose={() => setReviewOpen(false)} />}
    </>}
    {push && protectedBranch && <span className="text-xs text-muted-foreground">{t('gitOps.protected')}</span>}
    <WorkspaceError error={action.error} />
    {action.isSuccess && action.data.state !== 'conflict' && action.data.revision === ws.revision &&
      action.data.headCommit === ws.headCommit && action.data.branch === ws.branch && <p role="status" className="text-xs text-success-ink">
      {t(action.variables.action === 'push' ? 'gitOps.pushed' : 'gitOps.rebased')}
    </p>}
    {confirmed && <DangerConfirm open title={t('gitOps.push')} description={t('gitOps.pushHint', {
      branch: confirmed.branch, head: confirmed.headCommit,
    })} confirmLabel={t('gitOps.pushConfirm')} pending={action.isPending} onCancel={() => setConfirmed(undefined)}
      onConfirm={() => action.mutate({ action: 'push', input: { expectedHead: confirmed.headCommit } }, { onSettled: () => setConfirmed(undefined) })} />}
  </div>
}

function NewBranch({ ws, onClose }: { ws: GitOpsWorkspace; onClose: () => void }) {
  const { t } = useTranslation()
  const [branch, setBranch] = useState('')
  const create = useBranchOperation(ws.id)
  const valid = validBranchName(branch) && !/^(main|master)$/i.test(branch)
  return <WorkspaceDialog title={t('gitOps.newBranch')} description={t('gitOps.branchHint', { head: ws.headCommit })}
    onClose={onClose} pending={create.isPending} error={create.error} submit={{
      label: t('gitOps.createBranch'), disabled: !valid,
      onClick: () => create.mutate({ action: 'branches', input: { branch } }, { onSuccess: onClose }),
    }}>
    <Field label={t('gitOps.branch')} value={branch} onChange={setBranch} disabled={create.isPending} placeholder="release/test" />
    {branch && !valid && <p className="text-xs text-danger-ink">{t('gitOps.invalidBranch')}</p>}
  </WorkspaceDialog>
}

function ParentDiff({ id, commit, onClose }: { id: number; commit: GitOpsCommit; onClose: () => void }) {
  const { t } = useTranslation()
  const query = useGitOpsDiff(id, { base: commit.parent, target: commit.commit })
  return <WorkspaceDialog wide title={t('gitOps.compare')} description={`${commit.parent} → ${commit.commit}`} onClose={onClose} error={query.error}>
    {query.isPending && <p>{t('common.loading')}</p>}
    {query.isSuccess && !query.data.changed && <p>{t('gitOps.same')}</p>}
    {query.isSuccess && query.data.items.map(item => <div className="min-w-0 space-y-2" key={item.path}>
      <p className="text-sm break-all">{t(`gitOps.kind.${item.kind}`)} · <code>{item.path}</code></p>
      <Difference item={item} />
    </div>)}
  </WorkspaceDialog>
}

export function BranchHistory({ ws, write, push }: GitProps & { write: boolean }) {
  const { t, i18n } = useTranslation()
  const [page, setPage] = useState(1)
  const [cursor, setCursor] = useState<string>()
  const [compare, setCompare] = useState<GitOpsCommit>()
  const [creating, setCreating] = useState(false)
  const busy = useWorkspaceBusy()
  const branches = useGitOpsBranches(ws.id, page)
  const history = useGitOpsHistory(ws.id, cursor)
  const checkout = useBranchOperation(ws.id)
  const items = history.isSuccess ? history.data.items ?? [] : []
  const next = items.at(-1)?.parent
  const clean = ws.state === 'ready' && ws.headCommit === ws.baseCommit && !ws.branchPending
  function switchTo(input: { branch: string } | { commit: string }) {
    checkout.mutate({ action: 'checkout', input }, { onSuccess: () => setCursor(undefined) })
  }
  return <div className="space-y-3">
    <WorkspaceError error={checkout.error} />
    {!clean && write && <p className="text-sm text-muted-foreground">{t('gitOps.checkoutBlocked')}</p>}
    <div className="grid gap-4 lg:grid-cols-[minmax(16rem,1fr)_minmax(0,2fr)]">
      <Panel className="min-w-0" title={t('gitOps.branches')} icon={<GitBranch />} bodyClassName="space-y-2"
        actions={push && <Button size="sm" variant="outline" disabled={busy} onClick={() => setCreating(true)}>{t('gitOps.newBranch')}</Button>}>
        <WorkspaceError error={branches.error} />
        {branches.isPending && <p>{t('common.loading')}</p>}
        {branches.isSuccess && !branches.data.branches?.length && <p className="text-sm text-muted-foreground">{t('gitOps.noBranches')}</p>}
        {branches.isSuccess && branches.data.branches?.map(branch => <div key={branch} className="flex flex-wrap items-center justify-between gap-2 border-b pb-2">
          <code className="text-xs break-all">{branch}</code>
          {write && <Button size="sm" variant="outline" disabled={busy || !clean} onClick={() => switchTo({ branch })}>
            {t('gitOps.switchBranch')}
          </Button>}
        </div>)}
        <Pager page={page} hasMore={!!branches.data?.hasMore} onPage={setPage} disabled={busy} />
      </Panel>
      <Panel className="min-w-0" title={t('gitOps.history')} icon={<History />} bodyClassName="space-y-3">
        <WorkspaceError error={history.error} />
        {history.isPending && <p>{t('common.loading')}</p>}
        {history.isSuccess && !items.length && <p className="text-sm text-muted-foreground">{t('gitOps.noHistory')}</p>}
        {items.map(item => <div key={item.commit} className="space-y-2 border-b pb-3 text-xs">
          <code className="block break-all">{item.commit}</code>
          {item.parent && <p className="text-muted-foreground">{t('gitOps.parent')} <code className="break-all">{item.parent}</code></p>}
          <div className="flex flex-wrap items-center gap-2">
            <time className="mr-auto text-muted-foreground" dateTime={item.committedAt}>{new Date(item.committedAt).toLocaleString(i18n.language)}</time>
            {item.parent && <Button size="sm" variant="outline" onClick={() => setCompare(item)}>{t('gitOps.compare')}</Button>}
            {write && <Button size="sm" variant="outline" disabled={busy || !clean || item.commit === ws.headCommit}
              onClick={() => switchTo({ commit: item.commit })}>{t('gitOps.checkoutCommit')}</Button>}
          </div>
        </div>)}
        <div className="flex flex-wrap gap-2">
          {cursor && <Button size="sm" variant="outline" onClick={() => setCursor(undefined)}>{t('gitOps.latest')}</Button>}
          {next && <Button size="sm" variant="outline" onClick={() => setCursor(next)}>{t('gitOps.older')}</Button>}
        </div>
      </Panel>
    </div>
    {creating && push && <NewBranch ws={ws} onClose={() => { setCreating(false); setCursor(undefined) }} />}
    {compare && <ParentDiff id={ws.id} commit={compare} onClose={() => setCompare(undefined)} />}
  </div>
}

/** 三方内容来自同一条冲突记录，保存时携带冲突修订，而非文件或工作区修订。 */
interface ResolutionProps { id: number; item: GitOpsConflict; onClose: () => void; write: boolean }

function Resolution({ id, item, onClose, write }: ResolutionProps) {
  const { t } = useTranslation()
  const [text, setText] = useState(item.content)
  const save = useResolveConflict(id)
  const sides = [['baseContent', item.baseContent], ['ours', item.ours], ['theirs', item.theirs]] as const
  return <WorkspaceDialog wide title={t('gitOps.resolve')} description={item.path} onClose={onClose} error={save.error} pending={save.isPending}
    submit={write ? { label: t('gitOps.saveResolution'), disabled: !validConfigText(text) || /<<<<<<<|>>>>>>>|=======/.test(text),
      onClick: () => save.mutate({ path: item.path, content: text, revision: item.revision }, { onSuccess: onClose }) } : undefined}>
    <div className="grid gap-3 md:grid-cols-3">{sides.map(([key, value]) => <div key={key} className="min-w-0 space-y-2">
      <p className="text-sm font-medium">{t(`gitOps.${key}`)}</p>
      <TextPreview text={value} />
      {write && <Button size="sm" variant="outline" disabled={save.isPending} onClick={() => setText(value)}>{t('gitOps.useVersion')}</Button>}
    </div>)}</div>
    <ManagedText label={t('gitOps.resolution')} value={text} onChange={setText} disabled={save.isPending || !write} />
  </WorkspaceDialog>
}

export function RebaseConflicts({ ws, write }: { ws: GitOpsWorkspace; write: boolean }) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<GitOpsConflict>()
  const [cancel, setCancel] = useState(false)
  const busy = useWorkspaceBusy()
  const rebase = useBranchOperation(ws.id)
  const conflicts = useGitOpsConflicts(ws.id)
  const items = conflicts.isSuccess ? conflicts.data.items ?? [] : []
  return <Panel title={t('gitOps.conflicts')} bodyClassName="space-y-3">
    <p className="text-sm text-muted-foreground">{t('gitOps.conflictHint')}</p>
    <WorkspaceError error={conflicts.error ?? rebase.error} />
    {conflicts.isPending && <p>{t('common.loading')}</p>}
    {items.map(item => <div key={item.path} className="flex flex-wrap items-center gap-2 border-b pb-2">
      <code className="mr-auto text-xs break-all">{item.path}</code>
      <StatusBadge level={item.resolved ? 'success' : 'warning'} label={t(item.resolved ? 'gitOps.resolved' : 'gitOps.unresolved')} />
      <Button variant="outline" size="sm" disabled={busy} onClick={() => setSelected(item)}>{t(write ? 'gitOps.resolve' : 'gitOps.viewConflict')}</Button>
    </div>)}
    {write && <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={busy || !items.length || items.some(item => !item.resolved)}
        onClick={() => rebase.mutate({ action: 'rebase' })}>{t('gitOps.continue')}</Button>
      <Button variant="outline" size="sm" disabled={busy} onClick={() => setCancel(true)}>{t('gitOps.cancelRebase')}</Button>
    </div>}
    {selected && <Resolution id={ws.id} item={selected} write={write} onClose={() => setSelected(undefined)} />}
    {cancel && write && <DangerConfirm open title={t('gitOps.cancelRebase')} description={t('gitOps.cancelHint')}
      confirmLabel={t('gitOps.cancelConfirm')} pending={rebase.isPending} onCancel={() => setCancel(false)}
      onConfirm={() => rebase.mutate({ action: 'rebase/cancel' }, { onSettled: () => setCancel(false) })} />}
  </Panel>
}
