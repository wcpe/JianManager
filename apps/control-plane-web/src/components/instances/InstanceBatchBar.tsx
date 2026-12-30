import { toast } from 'sonner'
import { useInstanceBatch } from '@/api/instances'
import type { BatchSelectedInstance } from '@/components/views/instances/InstanceBatchBar'
import InstanceBatchBarView from '@/components/views/instances/InstanceBatchBar'
import RollingBatchDialog from './RollingBatchDialog'
import BusinessBatchPanel from '@/components/console/BusinessBatchPanel'

// 原文件的导出名必须原样再导出，否则调用点（RollingBatchDialog 等）会断。
export type { BatchSelectedInstance } from '@/components/views/instances/InstanceBatchBar'

/**
 * 实例批量操作栏的应用接线层。
 *
 * 批量动作接到 `useInstanceBatch`，提示经 toast 展示，滚动编排对话框（尚未迁包）以插槽注入；
 * 视图本身不取数、不发请求、不弹 toast。保留同路径导出与同一套 props，调用点无需改动。
 */
export default function InstanceBatchBar({
  compact,
  selected,
  onClear,
  onRetainFailed,
  onInvert,
}: {
  compact?: boolean
  selected: BatchSelectedInstance[]
  onClear: () => void
  onRetainFailed: (ids: number[]) => void
  /** 反选当前可见集合。 */
  onInvert?: () => void
}) {
  const batch = useInstanceBatch()

  return (
    <InstanceBatchBarView
      compact={compact}
      selected={selected}
      onClear={onClear}
      onInvert={onInvert}
      onRetainFailed={onRetainFailed}
      onRun={(payload) => batch.mutateAsync(payload)}
      notify={(kind, message) => {
        if (kind === 'success') toast.success(message)
        else if (kind === 'warning') toast.warning(message)
        else toast.error(message)
      }}
      rollingDialog={(onClose) => <RollingBatchDialog selected={selected} onClose={onClose} />}
      businessBatchDialog={(onClose) => (
        <BusinessBatchPanel
          instanceIds={selected.map((i) => i.id)}
          notify={(kind, message) => {
            if (kind === 'success') toast.success(message)
            else if (kind === 'warning') toast.warning(message)
            else toast.error(message)
          }}
          onClear={() => {
            onClear()
            onClose()
          }}
        />
      )}
    />
  )
}
