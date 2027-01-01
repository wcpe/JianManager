import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import api from '@/api/client'
import { useTopology } from '@/api/topology'
import { usePermissionsStore } from '@/stores/permissions'

export interface BotRouteCheck {
  localNodeId?: number
  backendNodeId: number
  proxyId: number
  proxyName: string
  instanceId: number
  instanceName: string
  kind: string
  alias: string
  server: string
  port: number
  defaultAlias?: string
  ready: boolean
  warnings: string[]
  blockers: string[]
}

export function useBotRouteCheck(instanceId: number | null, proxyId: number | null, enabled = true) {
  return useQuery({
    queryKey: ['bot-route', instanceId, proxyId],
    enabled: !!instanceId && !!proxyId && enabled,
    retry: false,
    staleTime: 0,
    queryFn: async () => {
      const { data } = await api.get<BotRouteCheck>('/bots/route-check', { params: { instanceId, proxyId } })
      if (data.instanceId !== instanceId || data.proxyId !== proxyId) throw new Error('Route mismatch')
      return data
    },
  })
}

export function useBotEntry(instanceId: number | null, enabled = true) {
  const readable = usePermissionsStore(s => s.hasPerm('network.read') || s.hasPerm('network.manage'))
  const topology = useTopology({ enabled: readable && enabled && !!instanceId })
  const [choice, setChoice] = useState<{ instanceId: number | null; proxyId: number | null }>()
  const proxyId = choice?.instanceId === instanceId ? choice.proxyId : null
  const options = (readable ? topology.data?.proxies ?? [] : []).flatMap(proxy => {
    const reg = proxy.registrations?.find(r => r.backendId === instanceId)
    return reg ? [{ id: proxy.id, name: proxy.name, port: proxy.serverPort, alias: reg.alias, enabled: reg.enabled && !reg.restricted }] : []
  })
  const check = useBotRouteCheck(instanceId, proxyId, enabled)
  const route = proxyId && !check.isError && !check.isFetching ? check.data : undefined
  return {
    proxyId, route, options, check, loading: topology.isLoading, failed: topology.isError,
    select: (id: number | null) => setChoice({ instanceId, proxyId: id }),
    blocked: !!proxyId && (!route?.ready || !options.some(o => o.id === proxyId && o.enabled && o.alias === route.alias)),
  }
}
