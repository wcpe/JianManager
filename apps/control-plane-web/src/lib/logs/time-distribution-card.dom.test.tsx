import { render, screen, within } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { describe, expect, it } from 'vitest'
import { TimeDistributionCard } from '@/components/logs/LogsInsightCards'
import en from '@/i18n/en.json'
import zh from '@/i18n/zh.json'
import { MAX_LOG_TIME_BUCKETS } from './log-time-buckets'

const from = '2026-11-11T12:00:00Z'
const labels = [from, '2026-11-11T12:01:00Z', '2026-11-11T12:02:00Z']

const translator = createInstance()
await translator.init({
  lng: 'en',
  fallbackLng: false,
  resources: { en: { translation: en }, zh: { translation: zh } },
})

function renderTimeCard(props: Parameters<typeof TimeDistributionCard>[0]) {
  render(<I18nextProvider i18n={translator}><TimeDistributionCard {...props} /></I18nextProvider>)
  return screen.getByTestId('logs-time-distribution')
}

describe('TimeDistributionCard', () => {
  it.each([
    { buckets: [], state: 'empty', message: 'No logs' },
    { buckets: [{ label: from, count: 0 }], state: 'empty', message: 'No logs' },
    { buckets: [{ label: from, count: 7 }], failed: true, state: 'failed', message: 'Time distribution failed; count unknown' },
    { buckets: [{ label: from, count: 7 }], invalid: true, state: 'unsupported', message: 'Time distribution unavailable: invalid or unsupported time buckets' },
    { buckets: [{ label: from, count: Number.NaN }], state: 'unsupported', message: 'Time distribution unavailable: invalid or unsupported time buckets' },
    { buckets: Array.from({ length: MAX_LOG_TIME_BUCKETS + 1 }, (_, index) => ({ label: String(index), count: 1 })), state: 'unsupported', message: 'Time distribution unavailable: invalid or unsupported time buckets' },
  ])('keeps a visible, fixed-height slot for $state', ({ state, message, ...props }) => {
    const slot = renderTimeCard(props)
    expect(within(screen.getByTestId('logs-time-card')).getByRole('status')).toBe(slot)
    expect(slot).toHaveAttribute('data-state', state)
    expect(slot).toHaveClass('h-8')
    expect(within(slot).getByText(message)).toBeVisible()
    expect(screen.queryByRole('img')).toBeNull()
    if (state !== 'empty') expect(slot).toHaveAttribute('data-time-detail', '')
  })

  it('renders unknown gaps differently from zero, including the detail attribute and hover title', () => {
    const slot = renderTimeCard({
      buckets: [{ label: from, count: 7 }, { label: labels[1], count: 0, missing: true }, { label: labels[2], count: 0 }],
      uncertain: true,
    })
    expect(slot).toHaveAttribute('data-state', 'unknown')
    expect(slot).toHaveClass('h-8')
    expect(slot).toHaveAttribute('data-time-detail', `${from}:7,${labels[1]}:?,${labels[2]}:0`)
    const gap = within(slot).getByTitle(`${labels[1]}: ? · Completeness unknown`)
    expect(gap).toHaveAttribute('data-missing', 'true')
    expect(gap).toHaveClass('border-dashed')
    expect(within(slot).getByTitle(`${labels[2]}: ≈0`)).not.toHaveAttribute('data-missing')
  })

  it('keeps a known nonzero time distribution in the same slot', () => {
    const slot = renderTimeCard({ buckets: [{ label: from, count: 7 }] })
    expect(slot).toHaveAttribute('data-state', 'ready')
    expect(slot).toHaveClass('h-8')
    expect(slot).toHaveAttribute('data-time-detail', `${from}:7`)
    expect(screen.getByRole('img')).toBe(slot)
  })

  it('provides a visible Chinese fallback for unsupported time buckets without a new translation resource', async () => {
    await translator.changeLanguage('zh')
    try {
      const slot = renderTimeCard({ buckets: [], invalid: true })
      expect(within(slot).getByText('时间分布不可用：时间桶无效或不受支持')).toBeVisible()
    } finally {
      await translator.changeLanguage('en')
    }
  })
})
