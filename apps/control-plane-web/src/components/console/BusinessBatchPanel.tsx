import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'
import { useMutation } from '@tanstack/react-query'

import {
  executeBusinessBatch,
  executeBusinessBatchStream,
  getBusinessBatchError,
  previewBusinessBatch,
  type BusinessBatchExecuteResponse,
  type BusinessBatchPreviewResponse,
} from '@/api/businessBatch'
import BusinessBatchPanel from '@/components/views/instances/BusinessBatchPanel'

/**
 * 业务批量命令的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层负责发请求与把错误翻成中文提示。
 * 不在此处做目标解析或风险评估——那是服务端的职责，前端重复一遍只会漂。
 *
 * ## 为什么小批量走同步、大批量走流式
 *
 * 同步模式在十几台上等全部完成是合理的；但目标一多（跨大区、上百台），
 * 用户会在几十秒里看不到任何反馈，无法分辨「在跑」和「卡住了」。
 * 阈值取 20 台：低于它同步更快（不用建流），高于它进度的价值大于连接开销。
 *
 * 两条路径返回同一个 `BusinessBatchExecuteResponse`，视图无需感知差异。
 */
const STREAM_THRESHOLD = 20

export default function BusinessBatchPanelContainer({
  instanceIds,
  notify,
  onClear,
}: {
  instanceIds: number[]
  notify: (kind: 'success' | 'warning' | 'error', message: string) => void
  onClear?: () => void
}) {
  const { t } = useTranslation()

  const previewMutation = useMutation({ mutationFn: previewBusinessBatch })
  // 执行不可在自动重连时补发；未收到回执时，用户须用面板冻结的原请求手动重试。
  const executeMutation = useMutation({ mutationFn: executeBusinessBatch, retry: false, networkMode: 'always' })

  const onPreview = useCallback(
    // 保留服务端错误码和提示，由受控视图按预览状态处理。
    (input: Parameters<typeof previewBusinessBatch>[0]): Promise<BusinessBatchPreviewResponse> =>
      previewMutation.mutateAsync(input),
    [previewMutation],
  )

  const onExecute = useCallback(
    async (
      input: Parameters<typeof executeBusinessBatch>[0] & {
        onProgress?: (p: { done: number; total: number }) => void
      },
    ): Promise<BusinessBatchExecuteResponse> => {
      try {
        // onProgress 是纯前端回调，绝不能进请求体——解构出来再发请求。
        const { onProgress, ...request } = input
        if (instanceIds.length <= STREAM_THRESHOLD) {
          return await executeMutation.mutateAsync(request)
        }
        // 大批量走流式：等 done 帧拿终态结果，与同步模式返回同一结构。
        let final: BusinessBatchExecuteResponse | undefined
        await executeBusinessBatchStream(request, {
          // 把进度帧转给视图：目标上百台时，同步模式会让界面几十秒毫无变化，
          // 用户分不清「在跑」和「卡死」。视图据此显示百分比与计数。
          onProgress: (p) => onProgress?.({ done: p.done, total: p.total }),
          onDone: (r) => {
            final = r
          },
        })
        if (!final) {
          throw new Error(t('businessBatch.streamEndedWithoutResult'))
        }
        return final
      } catch (e) {
        notify('error', getBusinessBatchError(e).message || t('businessBatch.executeFailed'))
        throw e
      }
    },
    [executeMutation, instanceIds.length, notify, t],
  )

  return (
    <BusinessBatchPanel
      instanceIds={instanceIds}
      onPreview={onPreview}
      onExecute={onExecute}
      notify={notify}
      onClear={onClear}
    />
  )
}
