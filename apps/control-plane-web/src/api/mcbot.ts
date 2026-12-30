import { useMutation } from '@tanstack/react-query'
import api from '@/api/client'

interface McbotStatus {
  currentVersion: string
  latestVersion: string
  platform: string
  sha256: string
  updateAvailable: boolean
  updated: boolean
  busy: boolean
}

export interface McbotTarget {
  version: string
  sha256: string
}

/** 检查会访问外部发布源，保持手动触发，避免切换节点或窗口聚焦时反复请求。 */
export function useMcbotRuntime(id: number) {
  return useMutation({
    mutationKey: ['nodes', id, 'mcbot'],
    mutationFn: async (target: McbotTarget | null) => {
      const path = `/nodes/${id}/mcbot`
      const response = target
        ? await api.post<McbotStatus>(path, target, { timeout: 155_000 })
        : await api.get<McbotStatus>(path, { timeout: 35_000 })
      return response.data
    },
    retry: false,
  })
}
