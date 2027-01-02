import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from './client'
import { useAuthStore } from '@/stores/auth'
import { useSetupStatus } from './setup'
export interface ReadState { version:string; seen:boolean; previous:string }

export function useUpgrade() {
  const id=useAuthStore(s=>s.claimsUserId)
  const admin=useAuthStore(s=>s.role===10)
  const status=useSetupStatus()
  const guided=admin&&!!status.data?.guided&&!status.data.setupRequired
  const key=['upgrade-state',id]
  const cache=useQueryClient()
  const release=useQuery({queryKey:key, enabled:guided,retry:false,staleTime:20000,refetchInterval:90000,
    queryFn:async({signal})=>(await api.get<ReadState>('/setup/releases',{signal})).data})
  const read=useMutation({retry:false,mutationFn:async(version:string)=>
    (await api.post<ReadState>('/setup/releases',{version})).data,
    onSuccess:async v=>{await cache.cancelQueries({queryKey:key});cache.setQueryData(key,v)},
    onError:()=>void release.refetch()})
  return {id,guided,release,read}
}
