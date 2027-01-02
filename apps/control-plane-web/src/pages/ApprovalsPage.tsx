// 审批中心：列表取数、状态筛选与决策动作接线都在本层决定，行渲染与详情展开交共享视图。
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router'
import { toast } from 'sonner'
import {
  useApprovals,
  useApproveApproval,
  useRejectApproval,
  useWithdrawApproval,
  approvalStatusLabel,
  type ApprovalTicketInfo,
} from '@/api/approvals'
import { Button } from '@jianmanager/ui/components/button'
import { PageHelp } from '@jianmanager/ui/components/layout'
import { DeliveryApproval } from '@/components/views/approvals/DeliveryApproval'
import { validScope } from '@/api/gitOpsJars'
import { ApprovalListView } from '@/components/views/approvals/ApprovalListView'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'

type ErrResp = { response?: { data?: { message?: string }; status?: number } }

/** 从 mutation 错误里取后端消息，缺省回落到兜底文案。 */
const errMsg = (e: unknown, fallback: string) => (e as ErrResp)?.response?.data?.message || fallback

/** 
 * 审批中心页容器。
 *
 * 决策采用**二次确认**而不是直接提交：批准会真实触发副作用（停实例、删文件…），
 * 一次误点就是生产事故。确认文案里带上 action，让人在点下去之前知道自己批的是什么。
 *
 * 列表不做乐观更新：批准后状态要经过 executing → succeeded/failed，
 * 先显示「已批准」再回退会让审批人误以为已生效。
 */
export default function ApprovalsPage() {
  const { t } = useTranslation()
  const permissionsLoaded = usePermissionsStore(s => s.loaded)
  const canDecide = usePermissionsStore((s) => s.hasPerm('approval.decide'))
  const canRead = usePermissionsStore((s) => s.hasPerm('approval.read')) || canDecide
  const [params, setParams] = useSearchParams()
  const filter = params.get('view')
  const status = !canRead || filter === 'mine' ? 'mine' : filter === 'all' ? 'all' : 'pending'
  const own = status === 'mine'
  const [withdrawTarget, setWithdrawTarget] = useState<ApprovalTicketInfo | null>(null)
  const [withdrawNotice, setWithdrawNotice] = useState('')
  const viewer = useAuthStore(s => s.claimsUserId)
  const rawId = params.get('ticket')
  const selected = rawId === null ? undefined : /^[1-9]\d{0,9}$/.test(rawId) ? Number(rawId) : 0
  const [expandedId, setExpandedId] = useState<number | null | undefined>()
  const [confirmTarget, setConfirmTarget] = useState<{ row: ApprovalTicketInfo; mode: 'approve' | 'reject' } | null>(
    null,
  )

  const listQ = useApprovals(status, 50, selected, permissionsLoaded)
  const approve = useApproveApproval()
  const reject = useRejectApproval()
  const withdraw = useWithdrawApproval()

  const selectFilter = (value: string) => {
    setParams(value === 'pending' ? {} : { view: value }, { replace: true })
    setExpandedId(undefined)
    setWithdrawNotice('')
  }

  const submitWithdrawal = async () => {
    if (!withdrawTarget) return
    try {
      const { ticket, withdrawn } = await withdraw.mutateAsync(withdrawTarget.id)
      setWithdrawNotice(t(withdrawn ? 'approvals.withdrawnNotice' : 'approvals.withdrawConflict', {
        id: ticket.id, status: approvalStatusLabel(t, ticket.status),
      }))
    } catch (e) {
      toast.error(errMsg(e, t('common.error')))
    } finally {
      setWithdrawTarget(null)
    }
  }

  const handleApprove = (row: ApprovalTicketInfo) => {
    setConfirmTarget({ row, mode: 'approve' })
  }
  const handleReject = (row: ApprovalTicketInfo) => {
    setConfirmTarget({ row, mode: 'reject' })
  }

  const invalidDelivery = confirmTarget?.mode === 'approve' && confirmTarget.row.action === 'gitops.delivery.apply' &&
    (!validScope(confirmTarget.row.delivery) || confirmTarget.row.targetType !== 'delivery_batch' ||
      !/^[1-9]\d{0,9}$/.test(confirmTarget.row.targetId))
  const submitDecision = async () => {
    if (!confirmTarget || invalidDelivery) return
    const { row, mode } = confirmTarget
    try {
      if (mode === 'approve') {
        await approve.mutateAsync(row.id)
        toast.success(t('approvals.approveSuccess'))
      } else {
        await reject.mutateAsync({ id: row.id })
        toast.success(t('approvals.rejectSuccess'))
      }
      setConfirmTarget(null)
    } catch (e) {
      // 失败关闭：后端拒绝（过期/已决策/漂移）时把真实原因透出，不让审批人猜。
      toast.error(errMsg(e, t('common.error')))
      setConfirmTarget(null)
    }
  }

  return (
    <div className="space-y-4 p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        {/* 审批页原先手写 h1 + 一行副标题。改为 PageHelp 点击浮层：
            审批的「冻结参数 / 漂移 / 幂等」三点必须讲清楚，否则审批人只能凭感觉点通过；
            但又不常读，占一整行副标题不值得。标题样式保持本页既有字号。 */}
        <div>
          <div className="flex items-center gap-1.5">
            <h1 className="text-lg font-semibold">{t('approvals.title')}</h1>
            <PageHelp
              testId="approvals-help"
              title={t('approvals.helpTitle')}
              intro={t('approvals.helpIntro')}
              sections={[
                { title: t('approvals.helpWhyTitle'), body: t('approvals.helpWhyBody') },
                { title: t('approvals.helpFreezeTitle'), body: t('approvals.helpFreezeBody') },
                { title: t('approvals.helpExpireTitle'), body: t('approvals.helpExpireBody') },
                { title: t('approvals.helpWithdrawTitle'), body: t('approvals.helpWithdrawBody') },
              ]}
            />
          </div>
        </div>
        <div className="flex flex-wrap gap-2">
          {canRead && (
            <>
              <Button size="sm" variant={status === 'pending' ? 'default' : 'outline'} onClick={() => selectFilter('pending')}>
                {t('approvals.pending')}
              </Button>
              <Button size="sm" variant={status === 'all' ? 'default' : 'outline'} onClick={() => selectFilter('all')}>
                {t('approvals.all')}
              </Button>
            </>
          )}
          <Button size="sm" variant={own ? 'default' : 'outline'} onClick={() => selectFilter('mine')}>
            {t('approvals.mine')}
          </Button>
          <Button size="sm" variant="outline" disabled={listQ.isFetching} onClick={() => void listQ.refetch()}>
            {t('common.refresh')}
          </Button>
        </div>
      </div>

      {own && <p className="text-sm text-muted-foreground">{t('approvals.mineHelp')}</p>}
      {own && withdrawNotice && <p role="status" className="text-sm">{withdrawNotice}</p>}
      {listQ.isError && <p role="alert">{t('approvals.loadFailed')}</p>}
      <ApprovalListView
        items={listQ.isError ? [] : listQ.data ?? []}
        viewerId={viewer}
        loading={listQ.isLoading}
        expandedId={expandedId === undefined ? selected : expandedId}
        onToggleExpand={(id) => setExpandedId((cur) => ((cur === undefined ? selected : cur) === id ? null : id))}
        onApprove={handleApprove}
        onReject={handleReject}
        canDecide={canDecide}
        onWithdraw={own ? setWithdrawTarget : undefined}
      />
      <DangerConfirm
        open={withdrawTarget !== null}
        title={t('approvals.withdrawConfirm')}
        description={t('approvals.withdrawBody', { id: withdrawTarget?.id, action: withdrawTarget?.action })}
        confirmLabel={t('approvals.withdraw')}
        onConfirm={() => void submitWithdrawal()}
        onCancel={() => setWithdrawTarget(null)}
        pending={withdraw.isPending}
      />

      {confirmTarget ? (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={
            confirmTarget.mode === 'approve'
              ? t('approvals.approveConfirmTitle')
              : t('approvals.rejectConfirmTitle')
          }
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
        >
          <div className="max-h-[calc(100dvh-2rem)] w-full max-w-md space-y-4 overflow-y-auto rounded-lg bg-background p-5 shadow-lg">
            <h2 className="text-base font-semibold">
              {confirmTarget.mode === 'approve'
                ? t('approvals.approveConfirmTitle')
                : t('approvals.rejectConfirmTitle')}
            </h2>
            <p className="text-sm text-muted-foreground">
              {confirmTarget.mode === 'approve'
                ? t('approvals.approveConfirmBody', { action: confirmTarget.row.action })
                : confirmTarget.row.action}
            </p>
            {confirmTarget.row.canSelfReview && confirmTarget.row.applicantUserId === viewer &&
              <p className="text-sm text-warning-ink">{t('approvals.selfReview')}</p>}
            <DeliveryApproval row={confirmTarget.row} />
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setConfirmTarget(null)}>
                {t('common.cancel')}
              </Button>
              <Button
                variant={confirmTarget.mode === 'approve' ? 'default' : 'destructive'}
                onClick={() => void submitDecision()}
                disabled={invalidDelivery || approve.isPending || reject.isPending}
              >
                {confirmTarget.mode === 'approve' ? t('approvals.approve') : t('approvals.reject')}
              </Button>
            </div>
          </div>
        </div>
      ) : null}
    </div>
  )
}
