import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback?: string) => fallback ?? key }) }))
import { MetricComparePanel } from './MetricComparePanel'

const raw = [
  { metricKey: 'node_cpu_pct', points: [{ ts: '2026-01-01T00:00:00Z', value: 42 }] },
  { metricKey: 'node_mem_used', points: [{ ts: '2026-01-01T00:00:00Z', value: 1024 * 1024 }] },
]

describe('MetricComparePanel', () => {
  it('混合量纲时显式提示并保留逐序列单位', () => {
    render(
      <MetricComparePanel
        kind="node"
        raw={raw}
        selected={['node_cpu_pct', 'node_mem_used']}
        onToggle={() => {}}
      />,
    )

    expect(screen.getByRole('note')).toHaveTextContent('混合量纲')
  })
})
