import type { ReactNode } from 'react'

/**
 * 实例资源卡片视图：文件配置入口只保留一个资源管理器主视图。
 * 配置编辑由控制台独立 config 页签承载，不在资源卡片内重复挂载。
 */
export interface InstanceResourceCardProps {
  /** 已注入取数与能力的 instance-files 资源管理器。 */
  filesContent: ReactNode
}

/** 资源卡片呈现层：不取数、不提供额外导航，只负责稳定填充卡片空间。 */
export function InstanceResourceCard({ filesContent }: InstanceResourceCardProps) {
  return <div className="flex h-full min-h-0 flex-col">{filesContent}</div>
}
