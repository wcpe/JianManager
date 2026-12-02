import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { create } from 'zustand'
import { useAuthStore } from '@/stores/auth'
import { newUUID } from '@/lib/shared/uuid'
import { AlertTriangle, Loader2, ScanSearch, Send } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Panel } from '@jianmanager/ui/components/panel'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { cn } from '@jianmanager/ui'
import {
  getBusinessBatchError,
  type BusinessBatchExecuteRequest,
  type BusinessBatchExecuteResponse,
  type BusinessBatchPreviewRequest,
  type BusinessBatchPreviewResponse,
  type BusinessBatchTarget,
  type BusinessRiskAssessment,
} from '@/api/businessBatch'

/**
 * 业务批量命令面板（JBIS 两阶段：预览 → 执行）。
 * 受控视图：不发请求、不计算动作风险，只根据服务端预览展示影响面和确认要求。
 * 不硬编码业务域，也不解释插件载荷字段。
 */
export interface BusinessBatchPanelProps {
  /** 当前选中的实例 ID（批量目标的 instanceIds）。 */
  instanceIds: number[]
  /** 预览：提交目标及动作，由服务端返回风险与确认要求。 */
  onPreview: (input: BusinessBatchPreviewRequest) => Promise<BusinessBatchPreviewResponse>
  /** 执行：批量下发。 */
  onExecute: (input: BusinessBatchExecuteRequest & {
    /**
     * 进度回调（可选）。
     *
     * 大批量走流式时，外壳每收到一帧 `event: progress` 就调一次，
     * 视图据此显示实时进度而不是一直转圈。小批量走同步时外壳不调用它，
     * 视图退化为原有的「执行中」指示——两种来源共用同一份 UI。
     */
    onProgress?: (progress: { done: number; total: number }) => void
  }) => Promise<BusinessBatchExecuteResponse>
  /** 提示通道。 */
  notify: (kind: 'success' | 'warning' | 'error', message: string) => void
  /** 批量完成后清空选择。 */
  onClear?: () => void
}

/** 只为服务端返回的等级选颜色，不在客户端评估风险。 */
function riskTone(level: BusinessRiskAssessment['level']): string {
  if (level === 'critical') return 'text-destructive'
  if (level === 'medium' || level === 'high') return 'text-status-warning'
  return 'text-muted-foreground'
}

const REPREVIEW_CODES = new Set(['TOKEN_EXPIRED', 'TOKEN_MISMATCH', 'TARGET_CHANGED', 'CONFIRMATION_REQUIRED'])
// 只认服务端明确在下发前返回的拒绝；断流、网关错误等不能证明原请求未执行。
const BEFORE_DISPATCH_CODES = new Set([
  ...REPREVIEW_CODES, 'INVALID_REQUEST', 'TARGET_EMPTY', 'REASON_REQUIRED', 'UNAUTHORIZED',
  'FORBIDDEN', 'BUSINESS_ACTION_FORBIDDEN',
])
const RETRY_WINDOW_MS = 24 * 60 * 60 * 1000

interface PendingBatchExecution {
  request: BusinessBatchExecuteRequest & { payload: string }
  preview: BusinessBatchPreviewResponse
  targetKey: string
  inFlight: boolean
  // null 表示不能再安全重试原请求，只能先核验结果。
  retryBefore: number | null
}

// 批量请求可跨弹窗卸载等待回执。只存在当前页面内存；登出或换账号立即清除。
const emptyExecution = { pending: null, result: null, resultKey: null as string | null }
const useBatchExecution = create<{
  pending: PendingBatchExecution | null
  result: BusinessBatchExecuteResponse | null
  // resultKey 记录回执所属目标指纹;换目标后旧回执不再展示,避免张冠李戴。
  resultKey: string | null
}>(() => emptyExecution)

useAuthStore.subscribe((current, previous) => {
  if (current.isAuthenticated !== previous.isAuthenticated ||
    current.claimsUserId !== previous.claimsUserId || current.username !== previous.username) {
    useBatchExecution.setState(emptyExecution)
  }
})

export default function BusinessBatchPanel({
  instanceIds,
  onPreview,
  onExecute,
  notify,
  onClear,
}: BusinessBatchPanelProps) {
  const { t } = useTranslation()
  const [domain, setDomain] = useState('')
  const [action, setAction] = useState('')
  const [payload, setPayload] = useState('')
  const [reason, setReason] = useState('')
  const [assessment, setAssessment] = useState<{
    targetKey: string
    response: BusinessBatchPreviewResponse
  } | null>(null)
  const [previewing, setPreviewing] = useState(false)
  const { pending, result: storedResult, resultKey } = useBatchExecution()
  const executing = pending?.inFlight === true
  const mounted = useRef(false)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  /** 流式进度。null 表示尚未收到第一帧（或走的是同步模式）。 */
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null)
  const [error, setError] = useState('')

  const target = useMemo<BusinessBatchTarget>(
    () => ({ instanceIds, includeDescendants: false }),
    [instanceIds],
  )

  // 选择可能在预览请求期间变化；只显示并使用针对当前目标的预览。
  const targetKey = useMemo(() => [...instanceIds].sort((a, b) => a - b).join(','), [instanceIds])
  // 只展示针对当前目标选择的回执;切换选择后上一批结果不得出现在新面板。
  const result = resultKey === targetKey ? storedResult : null
  const preview = pending?.preview ?? (assessment?.targetKey === targetKey ? assessment.response : null)
  const missingToken = preview?.risk.requiresConfirmation && !preview.confirmToken

  const resetPreview = useCallback(() => {
    setAssessment(null)
    useBatchExecution.setState({ result: null })
    setError('')
  }, [])

  const handlePreview = useCallback(async () => {
    if (useBatchExecution.getState().pending) return
    const request = { target, domain: domain.trim(), action: action.trim() }
    if (!request.domain || !request.action) {
      setError(t('businessBatch.domainActionRequired'))
      return
    }
    setPreviewing(true)
    resetPreview()
    try {
      const response = await onPreview(request)
      setAssessment({ targetKey, response })
    } catch (e) {
      setError(getBusinessBatchError(e).message)
    } finally {
      setPreviewing(false)
    }
  }, [action, domain, onPreview, resetPreview, target, targetKey, t])

  const busy = previewing || executing
  const lockInputs = busy || pending !== null
  const canPreview = instanceIds.length > 0 && domain.trim() !== '' && action.trim() !== '' && !lockInputs
  const canRetry = !pending || (pending.targetKey === targetKey && pending.retryBefore !== null)
  const canExecute = !!preview && !missingToken && !busy && !result && canRetry

  const handleExecute = useCallback(async () => {
    if (!preview || !canExecute || useBatchExecution.getState().pending !== pending) return
    if (!pending && preview.risk.requiresReason && !reason.trim()) {
      setError(t('businessBatch.reasonRequired'))
      return
    }
    const now = Date.now()
    if (pending && pending.retryBefore !== null && now >= pending.retryBefore) {
      useBatchExecution.setState({ pending: { ...pending, retryBefore: null } })
      return
    }
    const idempotencyUntil = now + RETRY_WINDOW_MS
    const tokenUntil = preview.confirmToken ? Date.parse(preview.expiresAt ?? '') : idempotencyUntil
    const attempt: PendingBatchExecution = {
      ...(pending ?? {
        request: {
          domain: domain.trim(),
          action: action.trim(),
          payload,
          requestId: newUUID(),
          confirmToken: preview.confirmToken,
          reason: reason.trim() || undefined,
          target: { ...target, instanceIds: [...instanceIds] },
        },
        preview,
        targetKey,
        retryBefore: Number.isFinite(tokenUntil) ? Math.min(idempotencyUntil, tokenUntil) : null,
      }),
      inFlight: true,
    }

    // 先登记原请求再发出，避免弹窗卸载后丢失标识，或另一个挂载重复发送。
    useBatchExecution.setState({ pending: attempt })
    const ownsAttempt = () => useBatchExecution.getState().pending === attempt
    setError('')
    setProgress(null)
    let res: BusinessBatchExecuteResponse
    try {
      res = await onExecute({ ...attempt.request, onProgress: setProgress })
    } catch (e) {
      if (!ownsAttempt()) return
      const { code, message, status } = getBusinessBatchError(e)
      const rejected = code === 'CLIENT_INVALID_PAYLOAD' || (
        code !== undefined && status !== undefined && status >= 400 && status < 500 && BEFORE_DISPATCH_CODES.has(code)
      )
      if (pending || !rejected) {
        // 当前重试被拒也不能证明先前一次没有执行；原请求仍处于结果未知状态。
        const mustVerify = rejected || code === 'IDEMPOTENCY_KEY_REUSED' || Date.now() >= (attempt.retryBefore ?? 0)
        useBatchExecution.setState({
          pending: { ...attempt, inFlight: false, retryBefore: mustVerify ? null : attempt.retryBefore },
        })
        return
      }
      useBatchExecution.setState({ pending: null })
      const requiresPreview = code !== undefined && REPREVIEW_CODES.has(code)
      if (requiresPreview || code === 'BUSINESS_ACTION_FORBIDDEN' || code === 'TARGET_EMPTY') setAssessment(null)
      setError(requiresPreview ? t('businessBatch.previewAgain') : message)
      return
    } finally {
      setProgress(null)
    }

    if (!ownsAttempt()) return
    // 回执到达即释放原正文和票据；只保留面板展示的结果字段。
    const result = {
      ...res,
      results: res.results.map(({ instanceId, status, error, durationMs }) => ({ instanceId, status, error, durationMs })),
    }
    useBatchExecution.setState({ pending: null, result, resultKey: targetKey })
    if (res.succeeded === res.total) {
      notify('success', t('businessBatch.allSucceeded', { succeeded: res.succeeded, total: res.total }))
      if (mounted.current) onClear?.()
    } else {
      notify('warning', t('businessBatch.partialFailure', {
        succeeded: res.succeeded,
        failed: res.failed,
        offline: res.offline,
        timeout: res.timeout ?? 0,
        skipped: res.skipped ?? 0,
        total: res.total,
      }))
    }
  }, [action, canExecute, domain, instanceIds, notify, onClear, onExecute, payload, pending, preview, reason, t, target, targetKey])

  return (
    <Panel
      title={t('businessBatch.title')}
      actions={
        <span className="text-xs text-muted-foreground">
          {t('businessBatch.targetCount', { count: pending?.request.target.instanceIds?.length ?? instanceIds.length })}
        </span>
      }
    >
      <div className="flex flex-col gap-4">
        <p className="text-xs text-muted-foreground">{t('businessBatch.subtitle')}</p>
        {/* 信封三要素：domain / action / payload。平台只当字符串透传。 */}
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted-foreground">
              {t('businessBatch.domain')}
            </span>
            <Input
              value={pending?.request.domain ?? domain}
              placeholder="serverops"
              disabled={lockInputs}
              onChange={(e) => {
                setDomain(e.target.value)
                resetPreview()
              }}
            />
          </label>
          <label className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted-foreground">
              {t('businessBatch.action')}
            </span>
            <Input
              value={pending?.request.action ?? action}
              placeholder="broadcast"
              disabled={lockInputs}
              onChange={(e) => {
                setAction(e.target.value)
                resetPreview()
              }}
            />
          </label>
        </div>

        <label className="flex flex-col gap-1.5">
          <span className="text-xs font-medium text-muted-foreground">
            {t('businessBatch.payload')}
          </span>
          <Textarea
            className="min-h-20 font-mono text-xs"
            value={pending?.request.payload ?? payload}
            placeholder='{"message":"..."}'
            disabled={lockInputs}
            onChange={(e) => {
              setPayload(e.target.value)
              resetPreview()
            }}
          />
          <span className="text-xs text-muted-foreground">{t('businessBatch.payloadHint')}</span>
        </label>

        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" disabled={!canPreview} onClick={() => void handlePreview()}>
            {previewing ? <Loader2 className="animate-spin" /> : <ScanSearch />}
            {t('businessBatch.preview')}
          </Button>
          <Button disabled={!canExecute} onClick={() => void handleExecute()}>
            {executing ? <Loader2 className="animate-spin" /> : <Send />}
            {t(pending && !executing ? 'businessBatch.retrySameRequest' : 'businessBatch.execute')}
          </Button>
        </div>
        {pending && executing && (
          <p className="text-xs text-muted-foreground" role="status">
            {t('businessBatch.awaitingReceipt', { id: pending.request.requestId })}
          </p>
        )}
        {pending && !executing && (
          <p className="text-sm text-status-warning" role="alert">
            {t(canExecute ? 'businessBatch.unknownOutcome' : 'businessBatch.verifyOutcome', {
              id: pending.request.requestId,
            })}
          </p>
        )}

        {/* 流式进度：只有外壳走流式（目标较多）且已收到第一帧时才出现。
            同步模式下 progress 恒为 null，界面与改动前一致——不会出现一个永远 0% 的条。 */}
        {progress && progress.total > 0 && (
          <div className="space-y-1" role="status" aria-live="polite">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>
                {t('businessBatch.progressLabel', {
                  done: progress.done,
                  total: progress.total,
                })}
              </span>
              <span className="tabular-nums">
                {Math.min(100, Math.round((progress.done / progress.total) * 100))}%
              </span>
            </div>
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
              <div
                className="h-full rounded-full bg-primary transition-[width] duration-300"
                style={{
                  width: `${Math.min(100, Math.round((progress.done / progress.total) * 100))}%`,
                }}
              />
            </div>
            {/* 断开 ≠ 取消：这条语义必须写在进度旁边，否则用户会以为关掉面板就停了。 */}
            <p className="text-[11px] text-muted-foreground">{t('businessBatch.progressHint')}</p>
          </div>
        )}

        {error !== '' && (
          <p className="text-sm text-destructive" role="alert">
            {error}
          </p>
        )}

        {/* 风险与解析结果：执行前必须让人看清「到底会动多少台、有没有离线」。 */}
        {preview && (
          <div className="rounded-lg border border-border/60 p-3">
            <div className="flex flex-wrap items-center gap-3">
              <span className={cn('flex items-center gap-1.5 text-sm font-medium', riskTone(preview.risk.level))}>
                <AlertTriangle className="size-4" />
                {t(`businessBatch.risk.${preview.risk.level}`)}
              </span>
              <span className="text-sm text-muted-foreground">
                {t('businessBatch.resolved', {
                  count: preview.resolved.instanceCount,
                  online: preview.resolved.online,
                  offline: preview.resolved.offline,
                })}
              </span>
            </div>
            {preview.risk.reasons.length > 0 && (
              <ul className="mt-2 list-disc pl-5 text-xs text-muted-foreground">
                {preview.risk.reasons.map((r) => (
                  <li key={r}>{r}</li>
                ))}
              </ul>
            )}
            {preview.resolved.truncated && (
              <p className="mt-2 text-xs text-status-warning">{t('businessBatch.truncated')}</p>
            )}
            {preview.expiresAt && (
              <p className="mt-2 text-xs text-muted-foreground">
                {t('businessBatch.tokenExpires', { at: new Date(preview.expiresAt).toLocaleString() })}
              </p>
            )}
          </div>
        )}

        {/* reason 只在服务端要求时出现：低风险动作不该被逼着写原因。 */}
        {preview?.risk.requiresReason && (
          <label className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted-foreground">
              {t('businessBatch.reason')}
            </span>
            <Input
              value={pending?.request.reason ?? reason}
              placeholder={t('businessBatch.reasonPlaceholder')}
              disabled={lockInputs}
              onChange={(e) => setReason(e.target.value)}
            />
          </label>
        )}

        {/* 结果：部分失败不整体失败，逐实例成败都在这里表达。 */}
        {result && (
          <div className="rounded-lg border border-border/60 p-3">
            <p className="text-sm font-medium">
              {t('businessBatch.resultSummary', {
                succeeded: result.succeeded,
                failed: result.failed,
                offline: result.offline,
                timeout: result.timeout ?? 0,
                skipped: result.skipped ?? 0,
                total: result.total,
              })}
            </p>
            {result.results.length > 0 && (
              <ul className="mt-2 flex max-h-48 flex-col gap-1 overflow-auto">
                {result.results.map((r) => {
                  const bad = r.error !== undefined && r.error !== ''
                  return (
                    <li
                      key={r.instanceId}
                      className={cn(
                        'flex items-center justify-between gap-2 rounded px-2 py-1 text-xs',
                        bad ? 'bg-destructive/10 text-destructive' : 'bg-muted/40',
                      )}
                    >
                      <span className="font-mono">#{r.instanceId}</span>
                      <span className="truncate">{bad ? r.error : r.status}</span>
                      <span className="shrink-0 text-muted-foreground">{r.durationMs}ms</span>
                    </li>
                  )
                })}
              </ul>
            )}
          </div>
        )}
      </div>
    </Panel>
  )
}
