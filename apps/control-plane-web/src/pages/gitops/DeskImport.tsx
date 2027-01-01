import { useMemo, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { FileArchive, FolderOpen, UploadCloud } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { type GitOpsWorkspace, maskReferences, useWorkspaceKey } from '@/api/gitOpsWorkspace'
import { type Preview, type Uploaded, deskError, droppedFiles, uploadDraft } from '@/api/releaseDesk'

import { diffLines } from './deskDiff'

export function DeskDiff({ before, after }: { before: string; after: string }) {
  const { t } = useTranslation()
  const lines = useMemo(() => diffLines(maskReferences(before), maskReferences(after)), [before, after])
  const [all, setAll] = useState(false)
  const [page, setPage] = useState(0)
  const changed = lines.filter(l => l.kind !== 'same')
  const shown = all || !changed.length ? lines : changed
  const offset = Math.min(page, Math.max(0, Math.ceil(shown.length / 300) - 1))
  return <div className="min-w-0 space-y-2">
    <div className="flex flex-wrap items-center gap-2 text-xs tabular-nums">
      <span className="text-success-ink">+{changed.filter(l => l.kind === 'plus').length}</span>
      <span className="text-danger-ink">−{changed.filter(l => l.kind === 'minus').length}</span>
      <Button variant="ghost" size="sm" onClick={() => { setAll(!all); setPage(0) }}>{t(all ? 'desk.changesOnly' : 'desk.context')}</Button>
      {shown.length > 300 && <>
        <Button size="sm" variant="outline" disabled={offset === 0} onClick={() => setPage(offset - 1)}>{t('common.prevPage')}</Button>
        {offset + 1} / {Math.ceil(shown.length / 300)}
        <Button size="sm" variant="outline" disabled={(offset + 1) * 300 >= shown.length} onClick={() => setPage(offset + 1)}>{t('common.nextPage')}</Button>
      </>}
    </div>
    <div className="max-h-80 overflow-auto rounded-md border font-mono text-xs">
      {shown.slice(offset * 300, offset * 300 + 300).map((l, k) => <div key={k}
        className={'flex gap-2 px-2 py-1 ' + (l.kind === 'plus' ? 'bg-success-weak text-success-ink' : l.kind === 'minus' ? 'bg-danger-weak text-danger-ink' : 'text-muted-foreground')}>
        <span className="min-w-12 text-right select-none">{l.number} {l.kind === 'plus' ? '+' : l.kind === 'minus' ? '−' : ' '}</span>
        <span className="whitespace-pre-wrap break-all">{l.text}</span>
      </div>)}
    </div>
  </div>
}

export function DeskImport({ ws, target }: { ws: GitOpsWorkspace; target: number }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const key = useWorkspaceKey()
  const input = useRef<HTMLInputElement>(null)
  const folder = useRef<HTMLInputElement>(null)
  const [review, setReview] = useState<{ files: Uploaded[]; data: Preview }>()
  const [current, setCurrent] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [over, setOver] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const active = review?.data.items.find(c => c.repoPath === current)
  const stale = review && ws.revision !== review.data.revision

  async function receive(files: Promise<Uploaded[]>) {
    if (busy) return
    setBusy(true); setReview(undefined); setError(''); setMessage('')
    try {
      const list = await files
      if (!list.length || list.length > 256 || list.reduce((n, e) => n + e.file.size, 0) > 256 * 1024 * 1024) {
        setError('desk.errors.PAYLOAD_TOO_LARGE')
        return
      }
      const data = await uploadDraft(list, ws.id, target, ws.revision)
      setSelected(data.items.filter(v => ['added', 'modified'].includes(v.kind)).map(v => v.repoPath))
      setCurrent((data.items.find(v => v.kind !== 'unchanged') ?? data.items[0])?.repoPath ?? '')
      setReview({ files: list, data })
    } catch (e) { setError(deskError(e)) } finally { setBusy(false) }
  }

  async function save() {
    if (!review || stale || busy || !selected.length) return
    setError(''); setBusy(true)
    try {
      await uploadDraft(review.files, ws.id, target, ws.revision, review.data.digest, selected)
      await client.invalidateQueries({ queryKey: key })
      setMessage(t('desk.saved', { count: selected.length }))
      setReview(undefined)
    } catch (e) { setError(deskError(e)) } finally { setBusy(false) }
  }
  function choose(el: HTMLInputElement) {
    const items = Array.from(el.files ?? [], file => ({ path: file.webkitRelativePath || file.name, file }))
    el.value = ''
    if (items.length) void receive(Promise.resolve(items))
  }
  return <Panel title={t('desk.import')} bodyClassName="space-y-3">
    <div onDragOver={e => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)}
      onDrop={e => { e.preventDefault(); setOver(false); if (!busy) void receive(droppedFiles(e.dataTransfer)) }}
      className={'flex flex-wrap items-center gap-4 rounded-lg border border-dashed p-4 ' + (over ? 'border-primary bg-muted' : 'border-border')}>
      <UploadCloud className="size-7 text-primary" aria-hidden />
      <div className="min-w-44 flex-1 text-sm"><strong>{t('desk.drop')}</strong><p className="mt-1 text-xs text-muted-foreground">{t('desk.noDelete')}</p></div>
      <input type="file" data-testid="desk-files" multiple hidden ref={input} onChange={e => choose(e.target)} />
      <input type="file" multiple hidden ref={folder} {...{ webkitdirectory: '' }} onChange={e => choose(e.target)} />
      <Button variant="outline" size="sm" disabled={busy} onClick={() => folder.current?.click()}><FolderOpen />{t('desk.folder')}</Button>
      <Button size="sm" disabled={busy} onClick={() => input.current?.click()}><FileArchive />{t('desk.files')}</Button>
    </div>
    {busy && <p role="status">{t('common.loading')}</p>}
    {message && <p role="status" className="text-sm text-success-ink">{message}</p>}
    {(error || stale) && <p role="alert" className="text-sm text-danger-ink">{t(stale ? 'desk.errors.REVISION_CONFLICT' : error)}</p>}
    {review && <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span>{t('desk.summary', { count: selected.length, total: review.data.items.length, ignored: review.data.ignored })}</span>
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => setSelected(review.data.items.filter(v => ['added', 'modified'].includes(v.kind)).map(v => v.repoPath))}>{t('desk.safeAll')}</Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => setSelected([])}>{t('desk.clear')}</Button>
        <Button className="ml-auto" disabled={busy || !!stale || !selected.length} onClick={() => void save()}>{t('desk.draft')}</Button>
      </div>
      <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(16rem,2fr)_minmax(0,3fr)]">
        <div className="max-h-96 divide-y overflow-auto">
          {review.data.items.map(c => <div key={c.repoPath} className={'flex items-center gap-2 p-2 ' + (current === c.repoPath ? 'bg-muted' : '')}>
            <Checkbox aria-label={c.path} checked={selected.includes(c.repoPath)} disabled={busy || c.kind === 'unchanged'}
              onCheckedChange={v => setSelected(v ? [...selected, c.repoPath] : selected.filter(p => p !== c.repoPath))} />
            <button type="button" className="min-w-0 flex-1 text-left font-mono text-xs break-all hover:underline" onClick={() => setCurrent(c.repoPath)}>{c.path}</button>
            <StatusBadge level={c.kind === 'conflict' ? 'warning' : c.kind === 'unchanged' ? 'neutral' : 'info'} label={t('desk.' + c.kind)} />
          </div>)}
        </div>
        {active && <div className="min-w-0 space-y-1">
          <p className="font-mono text-xs break-all text-muted-foreground">{active.repoPath}</p>
          {active.kind === 'conflict' && <p className="text-sm text-warning-ink">{t('desk.conflictHint')}</p>}
          {active.jar && <strong className="break-all">{active.jar.plugin} · {active.jar.version}</strong>}
          <DeskDiff key={active.path} before={active.before ?? ''} after={active.after} />
        </div>}
      </div>
    </div>}
  </Panel>
}
