import { useQuery } from '@tanstack/react-query'
import { dispatchBusiness, fetchBusinessManifest } from '@/api/business'
import { executeBusinessBatch, previewBusinessBatch } from '@/api/businessBatch'
import BusinessSegmentView from '@/components/views/instances/BusinessSegment'

/**
 * 业务掌控台的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层取能力清单、把 manifest 解析成「域 → 动作」并接下发动作。
 * 保留同路径的默认导出与同一套 props，调用点无需改动。
 */
export default function BusinessSegment({ instanceId }: { instanceId: number }) {
  const manifestQuery = useQuery({
    queryKey: ['business-manifest', instanceId],
    queryFn: () => fetchBusinessManifest(instanceId),
    enabled: !!instanceId,
  })

  const manifest = manifestQuery.data
  const domains = manifest?.available ? (manifest.output?.domains ?? {}) : {}

  return (
    <BusinessSegmentView
      manifestLoading={manifestQuery.isLoading}
      manifestRefreshing={manifestQuery.isFetching}
      available={!!manifest?.available}
      domains={domains}
      manifestError={manifest?.error}
      onRefreshManifest={() => void manifestQuery.refetch()}
      onPreviewWrite={async ({ domain, action }) => {
        const target = { instanceIds: [instanceId], includeDescendants: false }
        const preview = await previewBusinessBatch({ target, domain, action })
        // 票据与风险必须同源返回:操作者确认的是哪份评估,执行就用哪份票据。
        return { ...preview.risk, confirmToken: preview.confirmToken }
      }}
      onDispatch={async (payload) => {
        if (!payload.write) {
          return dispatchBusiness(instanceId, payload.domain, payload.action, payload.payload)
        }
        // 服务端已关闭单实例 destructive 直通：写动作统一走批量预览/确认通道。
        // 单实例只是目标集合大小为 1，风险等级与 reason/confirmToken 仍由服务端裁决。
        const target = { instanceIds: [instanceId], includeDescendants: false }
        // 操作者确认链已预览过:必须用同一份评估的票据执行,不得另取新评估绕过确认。
        // 仅当调用方没带票据(读动作直接下发以外的兼容路径)才现场预览。
        const preview = payload.confirmToken !== undefined
          ? { confirmToken: payload.confirmToken, risk: { requiresReason: payload.previewRequiresReason ?? false } }
          : await previewBusinessBatch({ target, domain: payload.domain, action: payload.action })
        // critical 级动作服务端强制要求 reason；在执行前拦截，避免操作者确认完才被服务端拒绝。
        if (preview.risk.requiresReason && !payload.reason) {
          throw new Error('该动作风险等级要求填写操作原因后再执行')
        }
        const res = await executeBusinessBatch({
          target,
          domain: payload.domain,
          action: payload.action,
          payload: payload.payload,
          requestId: payload.operationId,
          confirmToken: preview.confirmToken,
          reason: payload.reason,
        })
        const first = res.results[0]
        return {
          instanceId,
          domain: payload.domain,
          action: payload.action,
          available: first?.status === 'success',
          output: (first?.output ?? null) as never,
          error: first?.status === 'success' ? undefined : first?.error || '业务动作执行失败',
          // 超时是「结果未知」而非「失败」:命令可能已送达,调用方不得据此轮换幂等键。
          outcomeUnknown: first?.status === 'timeout',
        }
      }}
    />
  )
}
