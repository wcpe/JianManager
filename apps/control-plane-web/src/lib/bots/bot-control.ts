import type { TFunction } from 'i18next'
import type { BotBatchResult, BotInfo } from './bot'

export const behaviors = ['idle', 'roam', 'follow', 'guard', 'patrol'] as const

export function managed(bot: Pick<BotInfo, 'loadBatchId' | 'stressSessionId' | 'kind'>) {
  return bot.loadBatchId != null || bot.stressSessionId != null || bot.kind === 'temporary'
}

export function acceptsTarget(name: string) {
  return name === 'follow' || name === 'guard' || name === 'patrol'
}

export function validTarget(behavior: string, value: string) {
  if (!acceptsTarget(behavior)) return true
  const target = value.trim()
  if (behavior === 'follow') return /^[A-Za-z0-9_]{1,16}$/.test(target)
  if (!target) return behavior === 'guard'
  if (target.length > 256 || (behavior === 'guard' && target.includes(';'))) return false
  return target.split(';').every(point => {
    const parts = point.split(',')
    return parts.length === 3 && parts.every((coord, axis) =>
      /^-?(?:\d+\.?\d*|\.\d+)$/.test(coord.trim()) && Math.abs(Number(coord)) <= (axis === 1 ? 2e7 : 3e7))
  })
}

export function normalizedTarget(behavior: string, value: string) {
  return acceptsTarget(behavior) ? value.trim().replace(/\s*([,;])\s*/g, '$1') : ''
}

export function batchReceipt(t: TFunction, result: BotBatchResult, expected?: number) {
  const ok = result.succeeded > 0 && !result.failed && !result.skipped
    && result.succeeded === result.requested && (expected == null || expected === result.succeeded)
  const failures = result.errors?.slice(0, 3).map(e =>
    '#' + e.botId + ' ' + (e.errorCode === 'BOT_FLEET_MANAGED' ? t('botControl.managed') : e.error))
  return {
    ok,
    message: [
      t('bots.batchDone', { succeeded: result.succeeded, failed: result.failed }),
      result.skipped ? t('botControl.skipped', { count: result.skipped }) : undefined,
      !ok && !result.failed && !result.skipped ? t('botControl.incomplete') : undefined,
      ...(failures ?? []),
    ].filter(Boolean).join(' · '),
  }
}

export function requestError(err: unknown, fallback: string): string {
  return (err as { response?: { data?: { message?: string } } })?.response?.data?.message || fallback
}
