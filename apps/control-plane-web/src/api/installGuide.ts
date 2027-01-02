import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAuthStore } from '@/stores/auth'
import api from './client'

export type AgentMode = 'off'|'summary'|'read'|'controlled'
export type GuideState = {
  platform?:'linux'|'windows'; managed?:boolean; directSource?:boolean; checkedAt?:number; lastBeat?:number; registeredAt?:number; lastAttempt?:number; lastSuccess?:number
  nodeIssue?:'starting'|'offline'|'maintenance'|'ingest'|'stale'; sourceIssue?:string
  lan: string; https: string; pending: string; mcp: AgentMode; agents?: string[]; accessRevision: number
  remoteAvailable: boolean
  pull: { busy:boolean; enabled:boolean; revision:number; commit?:string; lastOK?:string; error?:string }
  enrollment:number; expiry:number; worker: string; workerId: number; online: boolean; fresh: boolean; logging: boolean
  secure: boolean; trusted: boolean; role: string; networks: string[]
  repository: string; head: string; bound: boolean; ready: boolean; sourceState: string
  revision: number; commit: string; digest: string; accepted: boolean
}

export function nodeVerified(v: GuideState) {
  return !!v.workerId && v.online && v.fresh && v.logging && v.secure
}

export function sourceVerified(v: GuideState) {
  return !!v.revision && v.bound && v.ready && v.sourceState === 'ready'
    && /^[0-9a-f]{40}$/.test(v.commit) && (v.directSource === true || v.commit === v.head)
}

export function useInstallGuide() {
  const uid = useAuthStore(s => s.claimsUserId)
  const key = ['install-guide', uid]
  const cache = useQueryClient()
  const query = useQuery({
    queryKey: key, retry: false, refetchInterval: 5000, gcTime: 0,
    queryFn: async ({signal}) => (await api.get<GuideState>('/setup/guide', {signal})).data,
  })
  const confirm = useMutation({
    retry: false, gcTime: 0,
    mutationFn: async (digest: string) => {
      const v = (await api.post<GuideState>('/setup/confirm', {digest, confirm:true})).data
      if (!v.accepted || digest !== v.digest) throw Error()
      return v
    },
    onSuccess: async v => {
      await cache.cancelQueries({queryKey:key})
      cache.setQueryData(key, v)
    },
    onError: () => void query.refetch(),
  })
  return {query, confirm}
}

export function workerReason(v:GuideState){
  if(!v.workerId)return v.enrollment?'authorized':'unregistered'
  if(v.nodeIssue)return v.nodeIssue
  if(!v.online)return 'offline'
  if(!v.fresh)return 'stale'
  if(!v.logging)return 'ingest'
  return v.secure?'healthy':'insecure'
}
export function sourceReason(v:GuideState){
  if(!v.head)return 'mirrorMissing'
  if(!v.revision)return 'unbound'
  if(!v.bound)return 'wrongSource'
  if(v.sourceState==='pending'||v.sourceState==='syncing')return 'syncing'
  if(v.sourceIssue||v.sourceState==='error')return 'sourceFailed'
  return sourceVerified(v)?'matched':'different'
}
