import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useBridgeStatus, useSetBridgeSubscription } from '@/api/bridge'
import BridgeStatusPanel from '@/components/views/instances/BridgeStatusPanel'
import BridgeSubscriptionEditor from '@/components/views/instances/BridgeSubscriptionEditor'

/**
 * 桥线路页签的应用接线层。
 *
 * 视图本体是两个受控视图（见 components/views）：
 *   - 线路健康度面板：只渲染 CP↔Worker↔探针 这条线路的事实
 *   - 订阅编辑器：控制探针上报哪些事件
 *
 * 本层负责取数、提交与提示，视图保持「不取数」的约定。
 *
 * ## 为什么订阅编辑器的已生效值恒为空
 *
 * 后端没有「读取当前订阅」的端点（契约里只有 PUT）。既然读不到，
 * 就不该假装知道——编辑器以空值起步，变更对照只在用户编辑后才有意义。
 * 显示一个编造的「当前订阅」比不显示更糟：运维会据此判断过滤是否生效。
 */
export default function BridgeStatusSegment({
  instanceId,
  className,
}: {
  instanceId: number
  /** 追加到面板根节点的尺寸约束。 */
  className?: string
}) {
  const { t } = useTranslation()
  const statusQuery = useBridgeStatus(instanceId)
  const setSubscription = useSetBridgeSubscription(instanceId)

  /**
   * 本次会话内已成功提交的订阅。
   *
   * ## 为什么不从后端读
   *
   * 没有任何一方保存过订阅：CP 不存、Worker 不存、探针也只接受写入
   * （`SetBridgeSubscription` 是纯 PUT，没有对应的查询）。所以「当前订阅」在协议上
   * 就不是一个可读的事实，前端无从获取。
   *
   * ## 那这里存的是什么
   *
   * 存的是**本会话内我自己提交成功的那一份**，用途只有一个：让编辑器在提交后
   * 能正确显示「已生效值」，从而把「无变更」和「有变更」区分开、让撤销有意义。
   * 它**不代表**探针此刻的真实订阅——刷新页面就没了，别人改过也看不到。
   *
   * 界面必须如实说明这一点（见 `unknownNotice`），否则运维会把它当成权威状态。
   */
  const [sessionSubscription, setSessionSubscription] = useState<{
    topics: string[]
    domains: string[]
  } | null>(null)

  const handleSubmit = (input: { topics: string[]; domains: string[] }) => {
    setSubscription.mutate(input, {
      onSuccess: (res) => {
        if (res.applied) {
          // 编辑器把 topics/domains 作为两个独立维度做变更对照；后端回执会把 domain
          // 展开成 topic 通配符，直接写回会把空 topics 误判成永久未保存。这里记录用户
          // 实际提交的那一份；探针展开后的有效集合如需展示，应另设只读字段。
          setSessionSubscription({ topics: input.topics, domains: input.domains })
          toast.success(t('bridgeSubscription.applied'))
        } else {
          toast.warning(t('bridgeSubscription.notApplied'))
        }
      },
      onError: (err) => {
        // 后端在探针未连接时回 409 PROBE_UNAVAILABLE —— 那是环境状态而非服务端缺陷，
        // 提示要说清「为什么没成」，否则运维会去翻服务日志。
        const message = err instanceof Error ? err.message : t('bridgeSubscription.applyFailed')
        toast.error(message)
      },
    })
  }

  return (
    <div className={className}>
      <div className="space-y-2">
        <BridgeStatusPanel
          status={statusQuery.data}
          loading={statusQuery.isLoading}
          refreshing={statusQuery.isFetching}
          error={statusQuery.isError}
          onRefresh={() => void statusQuery.refetch()}
        />
        <details className="rounded-md border bg-card">
          <summary className="cursor-pointer rounded-md px-3 py-2.5 text-xs font-medium hover:bg-muted">
            {t('bridgeSubscription.title')}
            <span className="ml-2 text-muted-foreground">{t('instanceOps.editSubscription')}</span>
          </summary>
          <BridgeSubscriptionEditor
            appliedTopics={sessionSubscription?.topics ?? []}
            appliedDomains={sessionSubscription?.domains ?? []}
            // 会话内没提交过时，界面上「已生效值」是未知的，必须说明来源与局限。
            appliedUnknown={sessionSubscription === null}
            submitting={setSubscription.isPending}
            onSubmit={handleSubmit}
          />
        </details>
      </div>
    </div>
  )
}
