import type { ReactNode } from 'react'
import { AlertTriangle, Info, Loader2 } from 'lucide-react'
import { cn } from '@jianmanager/ui'

interface InstanceNoticeStripProps {
  title: ReactNode
  children: ReactNode
  tone?: 'warning' | 'danger' | 'info'
  role?: 'status' | 'alert' | 'note'
  testId?: string
}

/** 实例工作区的紧凑提示条，保留可访问角色并避免重复大横幅占用首屏。 */
export function InstanceNoticeStrip({ title, children, tone = 'info', role = 'status', testId }: InstanceNoticeStripProps) {
  const Icon = tone === 'danger' ? AlertTriangle : tone === 'warning' ? Loader2 : Info
  return (
    <div
      data-slot="instance-notice-strip"
      data-testid={testId}
      role={role}
      className={cn(
        'flex min-h-8 items-start gap-2 rounded-md border px-2.5 py-1.5 text-xs',
        tone === 'danger' && 'border-status-danger/40 bg-status-danger/10 text-status-danger',
        tone === 'warning' && 'border-status-warning/40 bg-status-warning/10 text-status-warning',
        tone === 'info' && 'border-border bg-muted/40 text-muted-foreground',
      )}
    >
      <Icon className={cn('mt-0.5 size-3.5 shrink-0', tone === 'warning' && 'animate-spin motion-reduce:animate-none')} aria-hidden />
      <div className="min-w-0">
        <p className="font-semibold">{title}</p>
        <div className="mt-0.5 whitespace-pre-wrap break-words">{children}</div>
      </div>
    </div>
  )
}
