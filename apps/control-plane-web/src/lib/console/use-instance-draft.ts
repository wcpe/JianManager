import { createContext, useContext, useEffect } from 'react'
import { reportInstanceDraft } from './console-draft-registry'

export const InstanceDraftScope = createContext<number | null>(null)

/** 仅登记详情工作区内的编辑器。隐藏时 Activity 会清理 effect，草稿应随热缓存而保留。 */
export function useInstanceDraft(key: string, dirty: boolean) {
  const owner = useContext(InstanceDraftScope)
  useEffect(() => {
    if (owner !== null) reportInstanceDraft(owner, key, dirty)
  }, [owner, key, dirty])
}
