import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import api from './client'

export type InboxView = 'summary' | 'todo' | 'active' | 'updates' | 'all' | 'unread' | 'archive' | 'pipelines'
export interface InboxEntry {
  key: string
  version: string
  kind: string
  label: string
  state: string
  priority: number
  targets?: number[]
  observedMax?: number
  runtimePlatform?: 'paper' | 'folia' | 'velocity'
  runtimePlugin?: string
  runtimeVersion?: string
  motdVerified?: boolean
  environment?: string
  count?: number
  started: string
  at: string
  expires?: string
  mine: boolean
  running: boolean
  progress?: number
  read: boolean
  archived: boolean
  href: string
  steps?: { label: string; state: string; at: string; href?: string; target?: number }[]
}
export interface InboxPreferences {
  muteTasks: boolean
  muteSuccess: boolean
  muteAlerts: boolean
  quietUntil: string | null
}
export interface InboxPage {
  signal?: string
  items?: InboxEntry[]
  active: number
  pending: number
  urgent: number
  incidents: number
  healthKnown: boolean
  preferences: InboxPreferences
  total: number
}

export function useInbox(view: InboxView, filters: Record<string, string | number> = {}, enabled = true) {
  const viewer = useAuthStore(s => s.claimsUserId)
  const ready = usePermissionsStore(s => s.loaded)
  return useQuery<InboxPage>({
    queryKey: ['inbox', viewer, view, filters],
    enabled: enabled && ready,
    retry: false,
    gcTime: 0,
    staleTime: 2000,
    refetchInterval: q => q.state.data?.active ? 3000 : view === 'summary' ? 20000 : 12000,
    refetchIntervalInBackground: false,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<InboxPage>('/inbox', { params: { ...filters, view }, signal })
      if (!Number.isSafeInteger(data?.pending) || !Number.isSafeInteger(data.active) || !data.preferences)
        throw new Error('INBOX_UNAVAILABLE')
      return data
    },
  })
}

type Mark = Pick<InboxEntry, 'key' | 'version' | 'archived'>

export function useInboxAction() {
  const client = useQueryClient()
  return useMutation({
    retry: false,
    mutationFn: async (input: InboxPreferences | Mark | Mark[]) =>
      api.post('/inbox/' + (Array.isArray(input) ? 'batch' : 'key' in input ? 'mark' : 'preferences'), input),
    onSettled: async () => {
      await Promise.all(['inbox', 'notificationFeed', 'notifications', 'alertEvents', 'alertUnread'].map(key => client.invalidateQueries({ queryKey: [key] })))
    },
  })
}
