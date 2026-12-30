import { useTranslation } from 'react-i18next'
import { cn } from '@jianmanager/ui'
import { Popover, PopoverContent, PopoverTrigger } from '@jianmanager/ui/components/popover'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { instanceLifecyclePresentation, type InstanceLifecycleAction, type LifecycleInstanceLike } from './instance-lifecycle-status'

/** 卡片和列表共用状态语义。触屏可点开完整原因，不改变虚拟行高。 */
export function InstanceLifecycleStatus({
  inst, provisioning = false, pendingAction, compact = false,
}: {
  inst: LifecycleInstanceLike
  provisioning?: boolean
  pendingAction?: InstanceLifecycleAction
  compact?: boolean
}) {
  const { t } = useTranslation()
  const presentation = instanceLifecyclePresentation(inst, { provisioning, pendingAction })
  const label = t(presentation.labelKey, { defaultValue: presentation.labelFallback })
  const detail = presentation.detailKey
    ? t(presentation.detailKey, { defaultValue: presentation.detail })
    : presentation.detail
  const fullText = detail ? `${label}：${detail}` : label
  const status = (
    <span
      className="block min-w-0"
      data-testid="instance-lifecycle-status"
      data-lifecycle-kind={presentation.kind}
      title={fullText}
      aria-label={fullText}
      aria-busy={presentation.transitioning}
    >
      <StatusBadge
        level={presentation.tone}
        label={label}
        pulse={presentation.transitioning}
        dot={!compact}
        className={compact ? 'block max-w-full truncate px-1 py-0 text-[11px] leading-5' : 'bg-transparent px-0 py-0'}
      />
      {detail && (
        <span
          className={cn(
            'mt-0.5 overflow-hidden text-[11px] leading-4',
            compact ? 'block truncate' : 'line-clamp-2',
            presentation.tone === 'danger' ? 'text-status-danger' : 'text-status-warning',
          )}
          style={compact ? undefined : { maxHeight: 32 }}
          data-testid="instance-lifecycle-detail"
        >
          {detail}
        </span>
      )}
    </span>
  )
  if (!detail) return status
  return (
    <Popover>
      <PopoverTrigger
        className="block w-full min-w-0 max-w-full cursor-pointer rounded text-left underline-offset-2 hover:underline focus-visible:ring-2 focus-visible:ring-ring"
        aria-label={fullText}
        onClick={event => event.stopPropagation()}
      >
        {status}
      </PopoverTrigger>
      <PopoverContent
        aria-label={label}
        collisionPadding={12}
        className="max-h-[var(--radix-popover-content-available-height)] w-[min(22rem,calc(100vw-2rem))] overflow-auto text-sm"
        onClick={event => event.stopPropagation()}
      >
        <strong className="font-semibold">{label}</strong>
        <p className="mt-1 select-text whitespace-pre-wrap leading-relaxed [overflow-wrap:anywhere]">{detail}</p>
      </PopoverContent>
    </Popover>
  )
}
