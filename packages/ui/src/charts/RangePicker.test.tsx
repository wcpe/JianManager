import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { RangePicker, ResolutionPicker } from './RangePicker'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

describe('RangePicker', () => {
  it('窄屏工具条允许横向滚动并提供时间范围/粒度语义', () => {
    render(
      <>
        <RangePicker value="24h" onChange={() => {}} />
        <ResolutionPicker value="5m" onChange={() => {}} />
      </>,
    )

    const range = screen.getByRole('tablist', { name: 'monitor.range' })
    const resolution = screen.getByRole('tablist', { name: 'monitor.resolution' })
    expect(range.className).toContain('overflow-x-auto')
    expect(resolution.className).toContain('overflow-x-auto')
    expect(within(range).getByRole('tab', { name: '24h' })).toHaveAttribute('aria-selected', 'true')
    expect(within(resolution).getByRole('tab', { name: 'monitor.res.5m' })).toHaveAttribute('aria-selected', 'true')
  })
})
