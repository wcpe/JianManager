import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { FilePlus2, FileText, Folder, GitCommitHorizontal, Pencil } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import {
  useGitOpsCommit, useGitOpsDiff, useGitOpsSelection, useGitOpsWorkspaceFiles, useSaveGitOpsWorkspaceFile,
  useWorkspaceBusy, validConfigPath, validConfigText, type GitOpsWorkspace, type GitOpsWorkspaceFile, type GitOpsCommitReceipt,
} from '@/api/gitOpsWorkspace'
import { DeskDiff } from './DeskImport'
import { Field, ManagedText, TextPreview, WorkspaceDialog, WorkspaceError } from './WorkspaceUI'

/** 文件树按仓库路径分组，选择以完整路径为准，同名文件不会串行。 */
interface TreeProps { files: GitOpsWorkspaceFile[]; active?: string; onChoose: (path: string) => void; depth?: number }

function FileTree({ files, active, onChoose, depth = 0 }: TreeProps) {
  const folders = new Map<string, GitOpsWorkspaceFile[]>()
  const leaves: GitOpsWorkspaceFile[] = []
  for (const file of files) {
    const parts = file.path.split('/')
    if (parts.length === depth + 1) leaves.push(file)
    else {
      const name = parts[depth]
      if (!name) continue
      if (!folders.has(name)) folders.set(name, [])
      folders.get(name)?.push(file)
    }
  }
  return <div className="min-w-max space-y-1">
    {[...folders].map(([name, children]) => <details open key={name}>
      <summary className="cursor-pointer rounded px-2 py-1 text-sm hover:bg-muted">
        <Folder aria-hidden className="mx-1 inline size-4 text-muted-foreground" />{name}
      </summary>
      <div className="ml-3 border-l pl-2"><FileTree files={children} active={active} onChoose={onChoose} depth={depth + 1} /></div>
    </details>)}
    {leaves.map(file => <Button key={file.path} size="sm" className="flex w-full justify-start font-mono text-xs" variant={file.path === active ? 'secondary' : 'ghost'}
      aria-pressed={file.path === active} aria-label={file.path} title={file.path} onClick={() => onChoose(file.path)}>
      <FileText aria-hidden />{file.path.split('/').at(-1)}
    </Button>)}
  </div>
}

/** 编辑快照只在点击编辑时捕获；刷新文件树不更新原修订号。 */
interface EditorProps { id: number; file: GitOpsWorkspaceFile | null; onClose: () => void; onSaved: (path: string) => void }

function FileEditor({ id, file, onClose, onSaved }: EditorProps) {
  const { t } = useTranslation()
  const [path, setPath] = useState(file?.path ?? '')
  const [content, setContent] = useState(file?.content ?? '')
  const save = useSaveGitOpsWorkspaceFile(id)
  return <WorkspaceDialog wide title={t(file ? 'gitOps.editFile' : 'gitOps.addFile')} description={t('gitOps.fileHint')}
    onClose={onClose} error={save.error} pending={save.isPending}
    submit={{ label: t('gitOps.saveFile'), disabled: !validConfigPath(path) || !validConfigText(content) || content === file?.content,
      onClick: () => save.mutate({ path, content, revision: file?.revision ?? 0 }, { onSuccess: () => onSaved(path) }) }}>
    <Field label={t('gitOps.path')} value={path} onChange={setPath} placeholder="environments/test/base/server.properties" disabled={!!file || save.isPending} />
    {path && !validConfigPath(path) && <p className="text-xs text-danger-ink">{t('gitOps.errors.INVALID_PATH')}</p>}
    <ManagedText label={t('gitOps.content')} value={content} onChange={setContent} disabled={save.isPending} />
  </WorkspaceDialog>
}

/** 提交使用打开对话框时的头，不追随后台刷新的提交。 */
interface CommitProps { ws: GitOpsWorkspace; staged: string[]; onClose: () => void; onCommit: (receipt: GitOpsCommitReceipt) => void }

function CommitDialog({ ws, staged, onClose, onCommit }: CommitProps) {
  const { t } = useTranslation()
  const [message, setMessage] = useState('')
  const commit = useGitOpsCommit(ws.id)
  return <WorkspaceDialog title={t('gitOps.commit')} description={t('gitOps.commitHint', { branch: ws.branch, head: ws.headCommit })}
    onClose={onClose} pending={commit.isPending} error={commit.error} submit={{
      label: t('gitOps.createCommit'), disabled: !message.trim() || !validConfigText(message) || new TextEncoder().encode(message).length > 512,
      onClick: () => commit.mutate({ message, expectedHead: ws.headCommit }, { onSuccess: onCommit }),
    }}>
    <ul className="space-y-1 font-mono text-xs break-all">{staged.map(path => <li key={path}>{path}</li>)}</ul>
    <Field label={t('gitOps.message')} value={message} onChange={setMessage} disabled={commit.isPending} />
    {!validConfigText(message) && <p className="text-xs text-danger-ink">{t('gitOps.errors.INVALID_REFERENCE')}</p>}
  </WorkspaceDialog>
}

export default function WorkspaceFiles({ ws, write }: { ws: GitOpsWorkspace; write: boolean }) {
  const { t, i18n } = useTranslation()
  const files = useGitOpsWorkspaceFiles(ws.id)
  const diff = useGitOpsDiff(ws.id)
  const selection = useGitOpsSelection(ws.id)
  const busy = useWorkspaceBusy()
  const [path, setPath] = useState('')
  const [editor, setEditor] = useState<GitOpsWorkspaceFile | null>()
  const [discard, setDiscard] = useState<string>()
  const [commit, setCommit] = useState<{ ws: GitOpsWorkspace; staged: string[] }>()
  const [receipt, setReceipt] = useState<GitOpsCommitReceipt>()
  const rows = files.isSuccess ? files.data.items ?? [] : []
  const changes = diff.isSuccess ? diff.data.items ?? [] : []
  const current = rows.find(row => row.path === path) ?? rows.find(row => row.path === changes[0]?.path) ?? rows[0]
  const preview = changes.find(row => row.path === current?.path)
  const staged = changes.filter(item => item.staged).map(item => item.path)
  const canWrite = write && files.isSuccess && diff.isSuccess
  return <div className="space-y-4">
    <WorkspaceError error={files.error ?? diff.error ?? selection.error} />
    {receipt && <p role="status" className="rounded-md bg-muted px-3 py-2 text-sm break-all">
      {t('gitOps.receipt', { commit: receipt.commit, parent: receipt.parent, author: receipt.authorId, revision: receipt.revision,
        time: new Date(receipt.createdAt).toLocaleString(i18n.language) })}
    </p>}
    <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(16rem,1fr)_minmax(0,2fr)]">
      <Panel className="min-w-0" title={t('gitOps.files')} actions={canWrite &&
        <Button size="sm" variant="outline" disabled={busy} onClick={() => setEditor(null)}><FilePlus2 aria-hidden />{t('gitOps.addFile')}</Button>}>
        {files.isPending && <p>{t('common.loading')}</p>}
        {files.isSuccess && !rows.length && <p className="text-sm text-muted-foreground">{t('gitOps.emptyFiles')}</p>}
        <div className="max-h-96 overflow-auto"><FileTree files={rows} active={current?.path} onChoose={setPath} /></div>
      </Panel>
      {current && <Panel className="min-w-0" title={t(preview ? 'gitOps.fileDiff' : 'gitOps.preview')} bodyClassName="min-w-0 space-y-3"
        actions={canWrite && !current.path.startsWith('release-artifacts/') && <Button size="sm" variant="outline" disabled={busy} onClick={() => setEditor(current)}>
          <Pencil aria-hidden />{t('gitOps.editFile')}
        </Button>}>
        <p className="break-all font-mono text-xs text-muted-foreground">{current.path} · {t('gitOps.revision', { revision: current.revision })}</p>
        {preview ? <DeskDiff key={current.path} before={preview.before} after={preview.after} /> : <TextPreview text={current.content} />}
      </Panel>}
    </div>
    <Panel title={t('gitOps.changes')} bodyClassName="space-y-2" actions={canWrite &&
      <Button size="sm" disabled={busy || !staged.length} onClick={() => setCommit({ ws, staged })}>
        <GitCommitHorizontal aria-hidden />{t('gitOps.commit')}
      </Button>}>
      {canWrite && changes.length > 1 && <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="outline" disabled={busy || staged.length === changes.length} onClick={() => selection.mutate({
          action: 'stage', paths: changes.filter(c => !c.staged).map(c => c.path),
        })}>{t('desk.stageAll')}</Button>
        <Button size="sm" variant="ghost" disabled={busy || !staged.length} onClick={() => selection.mutate({ action: 'unstage', paths: staged })}>{t('desk.unstageAll')}</Button>
      </div>}
      {diff.isPending && <p>{t('common.loading')}</p>}
      {diff.isSuccess && <p className="text-xs text-muted-foreground">{changes.length ? t('gitOps.diffSummary', {
        staged: diff.data.staged, unstaged: diff.data.unstaged,
      }) : t('gitOps.noChanges')}</p>}
      {changes.map(item => <div key={item.path} className="flex flex-wrap items-center justify-between gap-2 border-t py-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <StatusBadge label={t(item.staged ? 'gitOps.staged' : 'gitOps.unstaged')} level={item.staged ? 'success' : 'warning'} />
          <span className="text-xs text-muted-foreground">{t(`gitOps.kind.${item.kind}`)}</span>
          <Button variant="link" size="sm" className="h-auto min-w-0 px-0 font-mono text-xs whitespace-normal break-all"
            aria-label={t('gitOps.showDiff', { path: item.path })} onClick={() => setPath(item.path)}>{item.path}</Button>
        </div>
        {canWrite && <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" disabled={busy} onClick={() => selection.mutate({
            action: item.staged ? 'unstage' : 'stage', paths: [item.path],
          })}>{t(item.staged ? 'gitOps.unstage' : 'gitOps.stage')}</Button>
          <Button size="sm" variant="ghost" className="text-danger-ink" disabled={busy} onClick={() => setDiscard(item.path)}>{t('gitOps.discard')}</Button>
        </div>}
      </div>)}
    </Panel>
    {write && editor !== undefined && <FileEditor id={ws.id} file={editor} onClose={() => setEditor(undefined)}
      onSaved={name => { setEditor(undefined); setPath(name) }} />}
    {write && commit && <CommitDialog {...commit} onClose={() => setCommit(undefined)}
      onCommit={result => { setReceipt(result); setCommit(undefined) }} />}
    {canWrite && discard && <DangerConfirm open title={t('gitOps.discard')} description={t('gitOps.discardHint', { path: discard })}
      confirmLabel={t('gitOps.discardConfirm')} pending={selection.isPending} onCancel={() => setDiscard(undefined)}
      onConfirm={() => selection.mutate({ action: 'discard', paths: [discard] }, { onSettled: () => setDiscard(undefined) })} />}
  </div>
}
