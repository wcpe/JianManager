import { useTranslation } from 'react-i18next'
import { CircleCheck, TriangleAlert } from 'lucide-react'
import type { targetGate } from '@/lib/bot-load/target-gate'

export function TargetNotice({ gate }: { gate: ReturnType<typeof targetGate> }) {
  const { t } = useTranslation()
  const ok = gate === 'running'
  const Icon = ok ? CircleCheck : TriangleAlert
  return (
    <div data-testid="bot-target-status" role="status"
      className={`flex items-start gap-1.5 text-xs leading-5 ${ok ? 'text-status-success' : 'text-status-warning'}`}>
      <Icon className="mt-0.5 size-4 shrink-0" />
      {t(`opsDetail.target.${gate}`)}
    </div>
  )
}
