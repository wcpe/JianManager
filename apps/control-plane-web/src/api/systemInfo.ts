import { useQuery } from '@tanstack/react-query'
import api from '@/api/client'

/** GET /system/info 响应：服务器公开信息（无需认证，故不得含任何敏感事实）。 */
export interface SystemInfo {
  /** 面板版本（ldflags 注入，dev 构建为 dev）。 */
  version: string
  deployment?: 'development' | 'production'
  /** 开发模式总开关：true 时 MCP 审批豁免、探针只读门禁放开。 */
  devMode: boolean
}

/**
 * 服务器公开信息。/system/info 是公开端点且内容在启动期冻结，
 * 故缓存给足：staleTime  Infinity，一次拉取终身有效（刷新页面才重取）。
 */
export function useSystemInfo() {
  return useQuery({
    queryKey: ['system-info'],
    queryFn: async () => {
      const { data } = await api.get<SystemInfo>('/system/info')
      return data
    },
    staleTime: Infinity,
  })
}
