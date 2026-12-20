import { useQuery } from '@tanstack/react-query'
import api from './client'

export interface ObservedRegionRecord {
  worldName: string
  foliaRegionId: number
  regionSequence: number
  observed: boolean
  centerChunkX: number
  centerChunkZ: number
  playerCount: number
  entityCount: number
  chunkCount: number
  sampleCount: number
  tpsAvg: number | null
  tpsP95: number | null
  tpsP99: number | null
  msptAvg: number | null
  msptP95: number | null
  msptP99: number | null
  lastSeenMs: number
}

export interface ObservedRegionsResponse {
  observedRegionsAvailable: boolean
  observedRegionsFreshness: 'fresh' | 'stale' | 'unavailable' | 'not_folia' | string
  observedRegions: ObservedRegionRecord[]
  observedRegionsTruncated?: boolean
  collectedAt?: string
  reasonCode?: string
}

export function useObservedRegions(instanceId: number, enabled = true) {
  return useQuery({
    queryKey: ['observedRegions', instanceId],
    queryFn: async () => {
      const { data } = await api.get<ObservedRegionsResponse>(`/instances/${instanceId}/metrics/observed-regions`)
      return data
    },
    enabled: enabled && instanceId > 0,
    refetchInterval: enabled ? 10_000 : false,
    staleTime: 5_000,
  })
}
