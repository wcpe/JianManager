// 文件资源管理器接线层：配置编辑由独立 config 页签承载，本卡片只提供 instance-files 主视图。
import { useMemo } from 'react'
import { InstanceResourceCard as InstanceResourceCardView } from '@/components/views/console/InstanceResourceCard'
import UnifiedExplorerShell from '@/components/file-browser/UnifiedExplorerShell'
import { instanceFilesCapability } from '@/lib/file-browser/file-browser-capability'

/** 实例文件配置卡片：直接呈现 Windows 风格资源管理器，不再提供管理/文件/浏览分段导航。 */
export default function InstanceResourceCard({ instanceId }: { instanceId: number }) {
  const filesCap = useMemo(() => instanceFilesCapability(), [])

  return (
    <InstanceResourceCardView
      filesContent={<UnifiedExplorerShell capability={filesCap} instanceId={instanceId} />}
    />
  )
}
