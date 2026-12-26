/**
 * @file 侧栏自由模式个人布局 API（GET / PUT `/sidebar/free-layout`）。
 *
 * 布局是个人偏好：所有登录且可读实例的用户都可读取/保存，不依赖 `instance.write`。
 * 返回值统一经 `normalizeSidebarFreeLayout` 规范化，避免脏数据破坏前端操作。
 */
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import api from '@/api/client'
import {
  normalizeSidebarFreeLayout,
  type SidebarFreeLayout,
} from '@/lib/console/free-layout'

/** 自由布局查询键（与后端资源对应，单独成键便于 setQueryData/invalidate）。 */
export const SIDEBAR_FREE_LAYOUT_KEY = ['sidebarFreeLayout'] as const

/** 读取当前用户的侧栏自由布局（无记录时后端返回 root: []）。 */
export function useSidebarFreeLayout(enabled = true) {
  return useQuery({
    queryKey: SIDEBAR_FREE_LAYOUT_KEY,
    enabled,
    queryFn: async () => {
      const { data } = await api.get<SidebarFreeLayout>('/sidebar/free-layout')
      return normalizeSidebarFreeLayout(data)
    },
  })
}

/** 保存当前用户的侧栏自由布局（PUT 全量覆盖，返回保存后的布局）。 */
export function useSaveSidebarFreeLayout() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (layout: SidebarFreeLayout) => {
      const { data } = await api.put<SidebarFreeLayout>('/sidebar/free-layout', layout)
      return normalizeSidebarFreeLayout(data)
    },
    onSuccess: (saved) => {
      qc.setQueryData(SIDEBAR_FREE_LAYOUT_KEY, saved)
      void qc.invalidateQueries({ queryKey: SIDEBAR_FREE_LAYOUT_KEY })
    },
  })
}
