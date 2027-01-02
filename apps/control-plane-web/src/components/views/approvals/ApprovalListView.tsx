import { useTranslation } from 'react-i18next'
import { DeliveryApproval } from './DeliveryApproval'
import { Badge } from '@jianmanager/ui/components/badge'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Skeleton } from '@jianmanager/ui/components/skeleton'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@jianmanager/ui/components/table'
import { approvalStatusLabel, approvalStatusVariant, type ApprovalTicketInfo } from '@/api/approvals'

/** 
 * 审批中心列表视图。
 *
 * 决策动作**只对 pending 渲染**：状态机里只有 pending 可被批准/驳回，
 * 给已完成的行留一个必然被后端拒绝的按钮，等于让审批人白点一次。
 *
 * 申请理由与冻结参数都是审批人判断的依据，所以列表里就给「理由」摘要，
 * 完整 payload 在详情抽屉展开 —— 不让审批人在看不到参数的情况下点批准。
 */

/** 目标展示：targetType/targetId 由服务端冻结写入，客户端不得伪造归属。 */
function targetLabel(t: ApprovalTicketInfo): string {
  if (!t.targetType && !t.targetId) return '—'
  return `${t.targetType}:${t.targetId}`
}

export interface ApprovalListViewProps {
  items: ApprovalTicketInfo[]
  loading?: boolean
  /** 选中行的详情内容；undefined 表示未展开。 */
  expandedId?: number | null
  onToggleExpand?: (id: number) => void
  onApprove: (t: ApprovalTicketInfo) => void
  onReject: (t: ApprovalTicketInfo) => void
  /** 无决策权限时隐藏按钮（后端仍有一道关，这里只是不显示会失败的入口）。 */
  canDecide?: boolean
  viewerId?: number | null
  /** 仅在本人申请列表传入，仍由服务端检查申请人和有效期。 */
  onWithdraw?: (t: ApprovalTicketInfo) => void
}

export function ApprovalListView({
  items,
  loading,
  expandedId,
  onToggleExpand,
  onApprove,
  onReject,
  canDecide = true,
  viewerId,
  onWithdraw,
}: ApprovalListViewProps) {
  const { t } = useTranslation()

  if (loading) {
    return (
      <div className="space-y-2" aria-busy="true">
        {Array.from({ length: 3 }).map((_, i) => (
          <Skeleton key={i} className="h-14 w-full" />
        ))}
      </div>
    )
  }

  if (items.length === 0) {
    return <EmptyState title={t('approvals.empty')} description={t('approvals.subtitle')} />
  }

  // 审批队列保留可横向滚动的宽表。本人申请按可用宽度排版，确保回执和撤回无需横滑即可看到。
  return (
    <div className={onWithdraw ? 'min-w-0 @container/own' : 'min-w-0'}>
      <Table className="@max-5xl/own:block">
        <TableHeader className="@max-5xl/own:sr-only">
          <TableRow>
          <TableHead>{t('approvals.action')}</TableHead>
          <TableHead>{t('approvals.target')}</TableHead>
          <TableHead>{t('approvals.applicant')}</TableHead>
          <TableHead>{t('approvals.reason')}</TableHead>
          <TableHead>{t('approvals.status')}</TableHead>
          <TableHead>{t('approvals.createdAt')}</TableHead>
          <TableHead className="text-right">{t('common.actions')}</TableHead>
        </TableRow>
      </TableHeader>
        <TableBody className="@max-5xl/own:block">
        {items.map((row) => {
          const expanded = expandedId === row.id
          return (
            <FragmentRow
              key={row.id}
              row={row}
              expanded={expanded}
              onToggleExpand={onToggleExpand}
              onApprove={onApprove}
              onReject={onReject}
              canDecide={canDecide && (onWithdraw
                ? row.action === 'gitops.delivery.apply' && row.canSelfReview === true && viewerId === row.applicantUserId
                : row.action !== 'gitops.delivery.apply' || (viewerId != null && (viewerId !== row.applicantUserId || row.canSelfReview === true)))}
              onWithdraw={onWithdraw}
              t={t}
            />
          )
        })}
        </TableBody>
      </Table>
    </div>
  )
}

function FragmentRow({
  row,
  expanded,
  onToggleExpand,
  onApprove,
  onReject,
  canDecide,
  onWithdraw,
  t,
}: {
  row: ApprovalTicketInfo
  expanded: boolean
  onToggleExpand?: (id: number) => void
  onApprove: (t: ApprovalTicketInfo) => void
  onReject: (t: ApprovalTicketInfo) => void
  canDecide: boolean
  onWithdraw?: (t: ApprovalTicketInfo) => void
  t: (k: string) => string
}) {
  const pending = row.status === 'pending'
  return (
    <>
      <TableRow className="@max-5xl/own:grid @max-5xl/own:grid-cols-[minmax(0,1fr)_auto] @max-5xl/own:py-2 @max-5xl/own:[&>td]:py-1">
        <TableCell className="font-medium @max-5xl/own:whitespace-normal @max-5xl/own:wrap-anywhere">
          {onToggleExpand ? (
            <button
              type="button"
              className="underline-offset-2 hover:underline"
              onClick={() => onToggleExpand(row.id)}
              aria-expanded={expanded}
            >
              {row.action}
            </button>
          ) : (
            row.action
          )}
          <div className="text-xs text-muted-foreground">{t('approvals.ticket')} #{row.id}</div>
        </TableCell>
        <TableCell className="text-muted-foreground @max-5xl/own:whitespace-normal @max-5xl/own:wrap-anywhere">{targetLabel(row)}</TableCell>
        <TableCell className="text-muted-foreground @max-5xl/own:text-right">
          {row.applicantKind === 'agent' ? t('approvals.applicantAgent') : t('approvals.applicantHuman')}
          {row.applicantUserId ? ` #${row.applicantUserId}` : ''}
        </TableCell>
        <TableCell className="max-w-[280px] truncate @max-5xl/own:col-span-full @max-5xl/own:max-w-full" title={row.reason}>
          {row.reason}
        </TableCell>
        <TableCell className="@max-5xl/own:col-span-full @max-5xl/own:row-start-2">
          <Badge variant={approvalStatusVariant(row.status)}>{approvalStatusLabel(t, row.status)}</Badge>
          {pending && <p className="mt-1 min-w-40 whitespace-normal text-xs">{t('approvals.submitted')}</p>}
        </TableCell>
        <TableCell className="whitespace-nowrap text-muted-foreground @max-5xl/own:col-span-full">
          {new Date(row.createdAt).toLocaleString()}
        </TableCell>
        <TableCell className="text-right @max-5xl/own:col-start-2 @max-5xl/own:row-start-1">
          {pending && (onWithdraw || canDecide) ? (
            <div className="flex flex-wrap justify-end gap-2">
              {canDecide && <Button size="sm" onClick={() => onApprove(row)}>{t('approvals.approve')}</Button>}
              {canDecide && !onWithdraw && <Button size="sm" variant="outline" onClick={() => onReject(row)}>{t('approvals.reject')}</Button>}
              {onWithdraw && <Button size="sm" variant="outline" onClick={() => onWithdraw(row)}>{t('approvals.withdraw')}</Button>}
            </div>
          ) : (
            <span className="text-sm text-muted-foreground">—</span>
          )}
        </TableCell>
      </TableRow>
      {expanded && (
        <TableRow className="@max-5xl/own:block">
          <TableCell colSpan={7} className="bg-muted/40 @max-5xl/own:block @max-5xl/own:whitespace-normal @max-5xl/own:wrap-anywhere">
            <ApprovalDetail row={row} />
          </TableCell>
        </TableRow>
      )}
    </>
  )
}

/** 
 * 后端把 evidence 存成 text 列，未填时序列化出的是字符串 `"null"` / `"{}"` 而不是 Go 的 nil。
 * 若只判真假值，`"null"` 是真值，界面就会凭空多出一块写着 `null` 的「申请时快照」——
 * 审批人会以为申请人留了快照却看不到内容。所以这里按**解析后的内容**判断有没有东西可看。
 */
function hasEvidence(evidence?: string): boolean {
  if (!evidence) return false
  const trimmed = evidence.trim()
  if (trimmed === '' || trimmed === 'null' || trimmed === '{}') return false
  try {
    const parsed = JSON.parse(trimmed) as unknown
    if (parsed === null) return false
    if (typeof parsed === 'object' && Object.keys(parsed as object).length === 0) return false
  } catch {
    // 不是 JSON（历史数据/异常写入）：有内容就照原样展示，不吞掉证据。
  }
  return true
}

/** 详情：冻结参数与申请时快照是审批人真正要看的东西。 */
function ApprovalDetail({ row }: { row: ApprovalTicketInfo }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-3 py-2 text-sm">
      <p className="break-all font-mono text-xs">ticketId {row.id} · requestId {row.uuid}</p>
      {row.applicantKind === 'agent' && (
        <div className="max-w-prose space-y-1 whitespace-normal">
          {row.status === 'pending' && <p>{t('approvals.mcpPending')}</p>}
          <p>{t('approvals.mcpQuery', { id: row.id })}</p>
          {row.status === 'pending' && <p>{t('approvals.mcpWithdraw', { id: row.id })}</p>}
        </div>
      )}
      <DeliveryApproval row={row} link />
      {row.action !== 'gitops.delivery.apply' && row.payloadFrozen && (
        <div>
          <div className="mb-1 font-medium">{t('approvals.payload')}</div>
          <pre className="max-h-48 overflow-auto rounded bg-background p-2 text-xs">{row.payloadFrozen}</pre>
        </div>
      )}
      {row.action !== 'gitops.delivery.apply' && hasEvidence(row.evidence) ? (
        <div>
          <div className="mb-1 font-medium">{t('approvals.evidence')}</div>
          <pre className="max-h-48 overflow-auto rounded bg-background p-2 text-xs">{row.evidence}</pre>
        </div>
      ) : null}
      <div className="grid grid-cols-2 gap-2 text-muted-foreground sm:grid-cols-4 @max-md/own:grid-cols-1">
        <div>
          {t('approvals.expiresAt')}: {new Date(row.expiresAt).toLocaleString()}
        </div>
        {row.decidedAt ? (
          <div>
            {t('approvals.decidedAt')}: {new Date(row.decidedAt).toLocaleString()}
          </div>
        ) : null}
        {row.decidedByUserId ? (
          <div>
            {t('approvals.decidedBy')}: #{row.decidedByUserId}
          </div>
        ) : null}
        {row.failureReason ? (
          <div className="text-destructive">
            {t('approvals.failureReason')}: {row.failureReason}
          </div>
        ) : null}
      </div>
    </div>
  )
}
