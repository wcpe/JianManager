/** 
 * 实例批量操作契约。
 *
 * 归包理由：受控视图要按结果计数与逐项错误渲染提示与失败明细，这套结构是双侧共用的，
 * 应用侧 API 层改从包 import，避免两处各写一份。
 */

import { instanceLifecycleControls, type LifecycleInstanceLike } from './instance-lifecycle-status'

/** 启动不能重复启动运行中的服务，重启不能顺带开服。批量和滚动按相同口径选择目标。 */
export function canRunBatchAction(instance: LifecycleInstanceLike, action: InstanceBatchAction): boolean {
  const controls = instanceLifecycleControls(instance)
  switch (action) {
    case 'start': return controls.start
    case 'stop': return controls.stop && !controls.pending
    case 'kill': return controls.kill
    case 'restart': return instance.status === 'RUNNING' && controls.restart
    case 'command': return instance.status === 'RUNNING' && !controls.pending
  }
}

/** 批量操作动作。 */
export type InstanceBatchAction = 'command' | 'start' | 'stop' | 'restart' | 'kill'

/** 批量操作结果计数与逐项错误。 */
export interface InstanceBatchResult {
  action: string
  requested: number
  succeeded: number
  failed: number
  skipped: number
  errors: { instanceId: number; error: string }[]
}
