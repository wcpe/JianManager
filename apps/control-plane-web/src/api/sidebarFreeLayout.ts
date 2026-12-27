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
  type FreeLayoutEdit,
  type SidebarFreeLayout,
} from '@/lib/console/free-layout'

/** 自由布局查询键（与后端资源对应，单独成键便于 setQueryData/invalidate）。 */
export const SIDEBAR_FREE_LAYOUT_KEY = ['sidebarFreeLayout'] as const

// 损坏或不支持的响应不能被解释成可覆盖保存的空布局。
function readLayout(data: SidebarFreeLayout) {
  if (data?.version !== 1 || !Array.isArray(data.root)) throw new Error('无法识别个人布局')
  return normalizeSidebarFreeLayout(data)
}

/** 读取当前用户的侧栏自由布局（无记录时后端返回 root: []）。 */
export function useSidebarFreeLayout(enabled = true) {
  return useQuery({
    queryKey: SIDEBAR_FREE_LAYOUT_KEY,
    enabled,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<SidebarFreeLayout>('/sidebar/free-layout', { signal })
      return readLayout(data)
    },
  })
}

/** 保存当前用户的侧栏自由布局（PUT 全量覆盖，返回保存后的布局）。 */
export function useSaveSidebarFreeLayout() {
  const qc = useQueryClient()
  return useMutation({
    // 同一个查询客户端内串行提交，排队期间只保存操作，轮到它时才展开成完整布局。
    scope: { id: 'sidebar-free-layout' },
    mutationFn: async (edit: FreeLayoutEdit) => {
      const state = qc.getQueryState<SidebarFreeLayout>(SIDEBAR_FREE_LAYOUT_KEY)
      if (state?.status !== 'success' || !state.data) throw new Error('个人布局尚未加载')
      const layout = edit(state.data)
      if (JSON.stringify(layout) === JSON.stringify(state.data)) return state.data
      const { data } = await api.put<SidebarFreeLayout>('/sidebar/free-layout', layout)
      return readLayout(data)
    },
    onSuccess: async (saved) => {
      // 先取消滞后的后台读取，PUT 回执本身就是规范化后的完整布局。
      await qc.cancelQueries({ queryKey: SIDEBAR_FREE_LAYOUT_KEY })
      qc.setQueryData(SIDEBAR_FREE_LAYOUT_KEY, saved)
    },
    onError: async () => {
      // 网络中断时服务端可能已经写入，下一次编辑之前先核对。
      await qc.invalidateQueries({ queryKey: SIDEBAR_FREE_LAYOUT_KEY })
    },
  })
}
