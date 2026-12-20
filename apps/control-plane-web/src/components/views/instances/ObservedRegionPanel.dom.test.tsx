import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/render'
import { ObservedRegionPanel } from './ObservedRegionPanel'

const region = {
  worldName: 'world',
  foliaRegionId: 12,
  regionSequence: 4,
  observed: true,
  centerChunkX: 10,
  centerChunkZ: -4,
  playerCount: 1,
  entityCount: 23,
  chunkCount: 49,
  sampleCount: 120,
  tpsAvg: 19.8,
  tpsP95: 18.4,
  tpsP99: 17.9,
  msptAvg: 12.5,
  msptP95: 18,
  msptP99: 22,
  lastSeenMs: 1766188800000,
}

describe('ObservedRegionPanel', () => {
  it('展示真实区域聚合值，不渲染敏感原始载荷', () => {
    renderWithProviders(<ObservedRegionPanel data={{ observedRegionsAvailable: true, observedRegionsFreshness: 'fresh', observedRegions: [region] }} />)
    expect(screen.getByTestId('observed-region-panel')).toBeInTheDocument()
    expect(screen.getByTestId('observed-region-row')).toHaveTextContent('world')
    expect(screen.getByTestId('observed-region-row')).toHaveTextContent('19.8')
    expect(screen.queryByText(/UUID|token|password/i)).not.toBeInTheDocument()
  })

  it('非 Folia 完全不显示区域区块', () => {
    const { container } = renderWithProviders(<ObservedRegionPanel data={{ observedRegionsAvailable: false, observedRegionsFreshness: 'not_folia', observedRegions: [] }} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('探针不可用时显示明确降级原因', () => {
    renderWithProviders(<ObservedRegionPanel data={{ observedRegionsAvailable: false, observedRegionsFreshness: 'unavailable', reasonCode: 'PROBE_DISCONNECTED', observedRegions: [] }} />)
    expect(screen.getByTestId('observed-region-unavailable')).toHaveTextContent('PROBE_DISCONNECTED')
  })
})
