import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@jianmanager/ui/components/button'
import { usePermissionsStore } from '@/stores/permissions'
import { useWorkspaceReview, type GitOpsWorkspace, type ReviewAction } from '@/api/gitOpsWorkspace'
import { Difference, Field, WorkspaceDialog } from './WorkspaceUI'

export function WorkspaceReview({ ws, onClose }: { ws: GitOpsWorkspace; onClose: () => void }) {
  const { t } = useTranslation()
  const canReview = usePermissionsStore(s => s.hasPerm('approval.decide'))
  const admin = usePermissionsStore(s => s.isPlatformAdmin)
  const review = useWorkspaceReview(ws)
  const [title, setTitle] = useState('')
  const [note, setNote] = useState('')
  const [confirm, setConfirm] = useState('')
  const info = review.data
  const fresh = review.variables?.action === 'read'
  const busy = review.isPending
  function send(action: ReviewAction) {
    if (busy || (action !== 'read' && !fresh)) return
    setConfirm('')
    review.mutate({ action, expectedBase: info?.base, number: info?.number,
      title: action === 'create' ? title.trim() : undefined,
      note: action === 'merge' || action === 'read' ? undefined : note.trim() },
    { onSuccess: () => { setNote(''); setTitle('') } })
  }
  return <WorkspaceDialog wide title={t('privateAccess.pr')} description={t('privateAccess.prHelp')}
    onClose={onClose} error={review.error} pending={busy}>
    <code className="block text-xs break-all">{ws.branch} · {ws.headCommit}</code>
    {!info?.merged && <Button disabled={busy} variant="outline" onClick={() => send('read')}>
      {t(busy ? 'common.loading' : 'privateAccess.prRefresh')}
    </Button>}
    {info && !fresh && <p role="status" className="break-all">{info.merged
      ? t(info.observed ? 'privateAccess.prMerged' : 'privateAccess.prUnverified') : t('privateAccess.prSent')} {info.merged}</p>}
    {info && fresh && <>
      <p className="text-sm break-all">{info.target} · {info.base}</p>
      {info.number > 0 && <p role="status" className="rounded bg-muted p-3 text-sm">
        #{info.number} · {t('privateAccess.prChecks')} {info.passing}/{info.checks} · {t(info.changesRequested
          ? 'privateAccess.prBlocked' : info.approved ? 'privateAccess.prApproval' : 'privateAccess.prWaiting')}
      </p>}
      {info.changed.map(item => <details key={item.path} className="space-y-2">
        <summary className="cursor-pointer text-sm break-all">{item.path}</summary>
        <Difference item={{...item, kind: 'modified', staged: false}} />
      </details>)}
      {!info.number && <Field label={t('privateAccess.prTitle')} value={title} onChange={setTitle} />}
      {(!info.number || canReview) && <Field label={t('privateAccess.prNote')} value={note} onChange={setNote} />}
      {!info.number && <Button disabled={!title.trim() || !note.trim()} onClick={() => send('create')}>{t('privateAccess.prCreate')}</Button>}
      {info.number > 0 && canReview && <div className="flex flex-wrap gap-2">
        <Button disabled={!note.trim()} onClick={() => send('approve')}>{t('privateAccess.prApprove')}</Button>
        <Button variant="outline" disabled={!note.trim()} onClick={() => send('request-changes')}>{t('privateAccess.prReject')}</Button>
      </div>}
      {admin && info.ready && <>
        <Field label={t('privateAccess.prConfirm')} value={confirm} onChange={setConfirm} />
        <Button variant="destructive" disabled={confirm !== info.head} onClick={() => send('merge')}>{t('privateAccess.prMerge')}</Button>
      </>}
    </>}
  </WorkspaceDialog>
}
