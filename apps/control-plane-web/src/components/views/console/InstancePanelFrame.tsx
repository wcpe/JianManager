import type { ReactNode } from 'react'
import { cn } from '@jianmanager/ui'
import { Card } from '@jianmanager/ui/components/card'

interface InstancePanelFrameProps {
  title: ReactNode
  children: ReactNode
  testId?: string
  className?: string
  actions?: ReactNode
}

/** 实例页统一的轻量面板壳：标题、动作和内容共享同一条密度规则。 */
export function InstancePanelFrame({ title, children, testId, className, actions }: InstancePanelFrameProps) {
  return (
    <Card
      data-slot="instance-panel-frame"
      data-testid={testId}
      className={cn('min-h-0 gap-0 overflow-hidden py-0', className)}
    >
      <div className="flex min-h-8 shrink-0 items-center justify-between gap-2 border-b px-3 py-1.5">
        <h2 className="min-w-0 truncate text-sm font-semibold tracking-tight">{title}</h2>
        {actions ? <div className="flex shrink-0 items-center gap-1">{actions}</div> : null}
      </div>
      <div className="min-h-0 flex-1">{children}</div>
    </Card>
  )
}
