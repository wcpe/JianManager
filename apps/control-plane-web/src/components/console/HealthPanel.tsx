import { useInstance } from '@/api/instances'
import { useServerState } from '@/api/serverState'
import { HealthPanel as HealthPanelView } from '@/components/views/instances/HealthPanel'

/**
 * 端口 + 健康检查面板的应用接线层。
 *
 * 面板本体是受控视图（见 components/views，不取数）；本层取实例与探针连接态后注入。
 * 保留同名同路径的具名导出，使既有调用点无需改动。
 */
export function HealthPanel({ instanceId }: { instanceId: number }) {
  const { data: inst } = useInstance(instanceId)
  // 健康页的深度采集由 ServerStateSegment 统一控制刷新；端口状态只订阅同一缓存，不额外建立轮询。
  const { data: serverState } = useServerState(instanceId, true, false)

  return (
    <HealthPanelView
      status={inst?.status}
      serverPort={inst?.serverPort}
      queryPort={inst?.queryPort}
      probePort={inst?.probePort}
      serverState={serverState}
    />
  )
}
