/** 
 * @file InstanceResourceSegmentView：文件配置页签内容壳（文件管理器）的受控视图，内容经插槽注入。
 * @input react
 * @output InstanceResourceSegmentView、InstanceResourceSegmentViewProps
 * @sync apps/control-plane-web/src/components/console/InstanceResourceSegment.tsx、
 *        apps/control-plane-web/src/components/console/InstanceConsolePage.tsx
 * @since（组件受控化迁包；原页签内分段关键配置/环境变量已迁入设置页签）
 */
import type { ReactNode } from 'react'
import { Card } from '@jianmanager/ui/components/card'

/** 
 * 受控边界：**不取数、不发请求、不弹 toast**。
 * - 文件配置页签只承载文件管理器；关键配置与环境变量已归入设置页签；
 * - 文件管理器本体是自取数的视图接线层，由容器经 `filesContent` 注入；
 * - 外壳布局留本视图：它是与数据无关的呈现细节。
 */
export interface InstanceResourceSegmentViewProps {
  /** 文件管理器内容（容器注入取数后的接线层）。 */
  filesContent: ReactNode
}

/** 文件配置页签：只渲染文件管理器，目录展开态与选中集由页签级保活维持。 */
export default function InstanceResourceSegmentView({ filesContent }: InstanceResourceSegmentViewProps) {
  return (
    <Card className="min-h-0 flex-1 overflow-hidden py-0">
      {filesContent}
    </Card>
  )
}
