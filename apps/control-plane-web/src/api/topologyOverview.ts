import { useQuery } from '@tanstack/react-query'
import api from '@/api/client'

export interface Placement {
  cluster?: string
  region?: string
  zone?: string
  stableId?: string
  lobbyClusterId?: number
  groups?: string[]
  pools?: string[]
  state: string
}

export interface TopologyRow {
  serverId: string
  instanceRef?: string
  instanceId?: number
  kind: string
  role?: string
  status?: string
  desired?: Placement
  published?: Placement
  online: string
  observedZone?: string
  identity?: string
  registeredBy: string[]
  connectedTo: string[]
  issues: string[]
}

export interface TopologyOverview {
  namespace: string
  sourceCommit?: string
  publishedCommit?: string
  revision: number
  gitState: string
  beaconState: string
  runtimeState: string
  publicationState: string
  scoped: boolean
  rows: TopologyRow[]
  checkedAt: string
}

export function useTopologyNamespaces(enabled: boolean) {
  return useQuery({
    queryKey: ['topology', 'namespaces'],
    enabled,
    retry: false,
    queryFn: async ({ signal }) => (await api.get<{ namespaces: string[] }>('/gitops/topology/namespaces', { signal })).data.namespaces,
  })
}

export function useTopologyOverview(namespace: string) {
  return useQuery({
    queryKey: ['topology', 'overview', namespace],
    enabled: Boolean(namespace),
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const response = await api.get<TopologyOverview>('/gitops/topology/overview', {
        params: { namespace }, signal, timeout: 45000,
      })
      if (response.data.namespace !== namespace) throw new Error('TOPOLOGY_SCOPE_CHANGED')
      return response.data
    },
  })
}
