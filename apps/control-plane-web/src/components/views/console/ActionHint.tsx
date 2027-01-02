import type { ReactElement } from 'react'
import { Tooltip, TooltipContent, TooltipTrigger } from '@jianmanager/ui/components/tooltip'

export function ActionHint({ label, children }: { label: string; children: ReactElement }) {
  return <Tooltip delayDuration={200} disableHoverableContent>
    <TooltipTrigger asChild>{children}</TooltipTrigger>
    <TooltipContent side="bottom" sideOffset={8} className="max-w-64 text-xs">{label}</TooltipContent>
  </Tooltip>
}
