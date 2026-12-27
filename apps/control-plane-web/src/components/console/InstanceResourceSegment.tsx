// 外壳已回迁应用侧（迁包已撤销）；本层只把文件管理器接线层注入插槽。
import InstanceResourceSegmentView from '@/components/views/console/InstanceResourceSegmentView'

import WorkspaceCardBody from './WorkspaceCardBody'

interface InstanceResourceSegmentProps {
  instanceId: number
}

/** 
 * 文件配置页签接线层：只承载文件管理器。
 * 关键配置与环境变量已迁入设置页签，文件管理器本体自取数，故由本层注入而不是在视图内取。
 */
export default function InstanceResourceSegment({ instanceId }: InstanceResourceSegmentProps) {
  return (
    <InstanceResourceSegmentView
      filesContent={<WorkspaceCardBody instanceId={instanceId} type="resource" persistTerminal />}
    />
  )
}
