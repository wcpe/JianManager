import { useTranslation } from 'react-i18next'
import { CircleAlert, CircleQuestionMark, History, LoaderCircle, Power, PowerOff, TriangleAlert, Unplug } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import type { sidebarInstanceStatus } from '@/lib/console/sidebar-instance-status'

type Status = ReturnType<typeof sidebarInstanceStatus>

const colors = {
  success: 'bg-success-weak text-success-ink',
  danger: 'bg-danger-weak text-danger-ink',
  warning: 'bg-warning-weak text-warning-ink',
  neutral: 'bg-muted text-muted-foreground',
}

const icons = {
  running: Power,
  stopped: PowerOff,
  unknown: CircleQuestionMark,
  offline: Unplug,
  crashed: TriangleAlert,
  damaged: CircleAlert,
  unmanaged: CircleAlert,
  failed: CircleAlert,
  startFailed: CircleAlert,
  importFailed: CircleAlert,
  pending: CircleAlert,
  starting: LoaderCircle,
  stopping: LoaderCircle,
  importing: LoaderCircle,
  processing: LoaderCircle,
  provisioning: LoaderCircle,
  rebuilding: LoaderCircle,
}

/** 放在行按钮内部，不嵌套可交互控件。 */
export function SidebarInstanceStatus({ status }: { status: Status }) {
  const { t } = useTranslation()
  const Icon = status.historical ? History : icons[status.state]
  const label = t(status.labelKey)
  const busy = status.filter === 'transition' && !status.historical
  return (
    <span
      data-testid="sidebar-instance-status"
      data-state={status.state}
      aria-busy={busy}
      className={cn(
        'inline-flex shrink-0 items-center gap-1 rounded px-1 py-px text-[10px] leading-[14px] font-medium',
        colors[status.historical ? 'neutral' : status.tone],
      )}
    >
      <Icon aria-hidden="true" className={cn('size-2.5', busy && 'motion-safe:animate-spin')} />
      {label}
    </span>
  )
}
