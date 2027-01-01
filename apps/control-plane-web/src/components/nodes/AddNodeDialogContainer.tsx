import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useEffect, useState } from 'react'
import { Button } from '@jianmanager/ui/components/button'
import { useEnrollTokens, useIssueEnrollToken, useRevokeEnrollToken } from '@/api/nodes'
import AddNodeDialog from '@/components/views/nodes/AddNodeDialog'

/**
 * 「添加节点」对话框容器。
 *
 * 签发动作与它两处提示（签发失败、复制结果）都在这里。视图拿回调返回值决定
 * 「是停在表单态还是切到结果态」——一次性凭据只此一次，必须交回视图。
 */
export default function AddNodeDialogContainer({
  open,
  secure,
  onClose,
}: {
  open: boolean
  secure?: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const issue = useIssueEnrollToken()

  return (
    <AddNodeDialog
      open={open}
      secure={secure}
      onClose={onClose}
      issuing={issue.isPending}
      pendingEnrollments={open && <PendingEnrollments disabled={issue.isPending} />}
      onIssue={async (req) => {
        try {
          return await issue.mutateAsync(req)
        } catch (err) {
          const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
          toast.error(msg || t('nodes.enroll.issueFailed', '签发失败'))
          return null
        }
      }}
      onCopyResult={(ok) => {
        if (ok) toast.success(t('nodes.enroll.copied', '已复制到剪贴板'))
        else toast.error(t('nodes.enroll.copyFailed', '复制失败，请手动选择复制'))
      }}
    />
  )
}

/** 这里只列出尚未接入节点的签发记录，不保存或重新读取一次性明文。 */
function PendingEnrollments({ disabled }: { disabled: boolean }) {
  const { t } = useTranslation()
  const [confirm, setConfirm] = useState<number | null>(null)
  const { data, isError, refetch } = useEnrollTokens()
  const revoke = useRevokeEnrollToken()
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 15_000)
    return () => window.clearInterval(timer)
  }, [])
  if (isError) {
    return <Button type="button" variant="outline" onClick={() => void refetch()}>{t('nodes.retryEnrollments')}</Button>
  }
  const pending = (data ?? []).filter(item => !item.revoked && !item.used && Date.parse(item.expiresAt) > now)
  if (!pending.length) return null
  return (
    <details className="rounded-md border p-2 text-xs">
      <summary className="cursor-pointer py-1.5">{t('nodes.pendingEnrollments', { count: pending.length })}</summary>
      <p className="py-1 text-muted-foreground">{t('nodes.enrollmentHint')}</p>
      {pending.map(item => (
        <div key={item.id} data-testid={'pending-node-' + item.id} className="flex flex-wrap items-center gap-1 border-t py-2">
          <div className="min-w-0 flex-1 basis-40 break-all">
            <span className="font-medium">{item.nodeName || t('nodes.unspecifiedName')}</span> · #{item.id}
            <p className="text-muted-foreground">{t('nodes.enroll.expiresAt')} {new Date(item.expiresAt).toLocaleString()}</p>
          </div>
          {confirm === item.id ? (
            <>
              <Button type="button" variant="outline" size="sm" disabled={revoke.isPending} onClick={() => setConfirm(null)}>
                {t('common.cancel')}
              </Button>
              <Button type="button" size="sm" variant="destructive" disabled={disabled || revoke.isPending}
                onClick={() => revoke.mutate(item.id, {
                  onSuccess: () => { setConfirm(null); toast.success(t('nodes.enrollmentRevoked')) },
                  onError: () => { void refetch(); toast.error(t('nodes.revokeFailed')) },
                })}>
                {t('nodes.confirmRevoke')}
              </Button>
            </>
          ) : (
            <Button type="button" variant="outline" size="sm" disabled={disabled || revoke.isPending} onClick={() => setConfirm(item.id)}>
              {t('nodes.revokeEnrollment')}
            </Button>
          )}
        </div>
      ))}
    </details>
  )
}
