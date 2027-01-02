// 视图已回迁应用侧（迁包已撤销）；本层只解析 returnTo、判定重定向并执行登录请求。
import { useState } from 'react'
import { Navigate, useLocation } from 'react-router'
import { useLogin } from '@/api/auth'
import { getSafeReturnTo } from '@/api/client'
import { useSetupStatus } from '@/api/setup'
import { useAuthStore } from '@/stores/auth'
import { LoginPageView } from '@/components/views/auth/LoginPageView'

/** 
 * 登录页容器：表单草稿与内联错误交共享视图，这里保留 returnTo 解析、
 * 「已登录 / 待初始化」重定向与登录 mutation（token 落地与成功跳转由 `useLogin` 挂）。
 * 保留同路径默认导出，路由表无需改动。
 */
export default function LoginPage() {
  const location = useLocation()
  const [returnTo] = useState(() => {
    const query = new URLSearchParams(location.search)
    return query.get('resume') === 'setup' ? '/setup' : getSafeReturnTo(query.get('returnTo'))
  })

  const { data: setupStatus, isLoading, errorUpdatedAt } = useSetupStatus()
  const isAuthenticated = useAuthStore((s) => s.isAuthenticated)
  const login = useLogin(returnTo)

  /**
   * 整屏「加载中...」只在**首次落定前**显示：一旦出过结果（拿到 setupStatus 或失败过），
   * 重取就不再切回加载态——否则 `LoginPageView` 会把已经渲染好的表单整棵卸掉。
   *
   * 为何必须这样：`isLoading` 是 `isPending && isFetching`，而重取时 fetchState 会把
   * 无数据的查询重新置回 `pending`。mock 模式下首批 `/setup/status` 抢在 MSW 接管前发出
   * 得到 502（落定为 error），随后 `invalidateQueries()` 触发的重取又令 `isLoading` 为真。
   * 若据此回跳加载态，表单卸载会连带清掉 `PasswordInput` 内部的显隐状态——「点开眼睛
   * 又变回 password」正是这样偶发的（E2E 登录密码框 eye 显隐切换用例踩中过）。
   */
  const initialLoading = isLoading && errorUpdatedAt === 0

  // 已登录用户不应停留在登录页，返回安全的原页面（BUG-006、DEF-FR157-1）。
  if (isAuthenticated) {
    return <Navigate to={returnTo} replace />
  }

  if (!initialLoading && setupStatus?.setupRequired) {
    return <Navigate to="/setup" replace />
  }

  return (
    <LoginPageView
      loading={initialLoading}
      submitting={login.isPending}
      onSubmit={async (values) => {
        await login.mutateAsync(values)
      }}
    />
  )
}
