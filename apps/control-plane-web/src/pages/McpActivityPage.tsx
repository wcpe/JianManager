// 视图已回迁应用侧（迁包已撤销）；本层只做平台管理员门禁、按窗口取数、刷新与跳转接线。
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Link, useSearchParams } from 'react-router'
import PrivateAccess from './PrivateAccess'
import { useAuthStore } from '@/stores/auth'
import { useMcpActivity, useMcpEndpoint } from '@/api/agentObservability'
import { copyToClipboard } from '@/lib/shared/clipboard'
import { Button } from '@jianmanager/ui/components/button'
import { McpActivityPageView, WINDOW_PRESETS } from '@/components/views/agent/McpActivityPageView'
import type { McpWindowPreset } from '@/components/views/agent/McpActivityPageView'

const ROLE_PLATFORM_ADMIN = 10

/** 
 * 窗口档位常量定义在包内（档位按钮的实际渲染处），此处原样再导出：
 * McpActivityPage.dom.test.tsx 用 `import { WINDOW_PRESETS } from './McpActivityPage'` 逐项枚举，
 * 校验「Go duration 形态 + 1h~168h 区间」这一后端可解析性契约（完整说明见包内常量的注释）。
 * 经本文件再导出，该守卫才继续盯住包内真正渲染的档位值，而不是一份副本。
 */
export { WINDOW_PRESETS }

/** 
 * MCP 活动运维页容器：平台管理员门禁、按窗口取数（端点无会话可观测，
 * 靠轮询兜底实时性）、手动刷新、端点复制提示与页头两个跳转入口都在这里决定，
 * 表格与三态展示交共享视图。保留同路径默认导出，路由表无需改动。
 */
export default function McpActivityPage() {
  const { t } = useTranslation()
  const role = useAuthStore((s) => s.role)
  const isAdmin = role === ROLE_PLATFORM_ADMIN
  const endpoint = useMcpEndpoint(isAdmin, useAuthStore(s => s.claimsUserId))
  const [params] = useSearchParams()
  const network = params.get('tab') === 'network'
  // 默认档位 24h（即 WINDOW_PRESETS 首档）：切档会改查询键并重新取数，属「取数时机」决策，故 state 归容器。
  const [windowValue, setWindowValue] = useState<McpWindowPreset>('24h')

  const { data, isLoading, isError, refetch, isFetching } = useMcpActivity(windowValue, {
    enabled: isAdmin && !network,
  })

  // 非管理员不渲染页面、也不发请求（enabled 已收敛，此处只是不再挂视图）。
  if (!isAdmin) {
    return <p className="text-sm text-muted-foreground">{t('mcpActivity.forbidden')}</p>
  }

  if (network) return <PrivateAccess />

  const onCopyUrl = async () => {
    const ok = await copyToClipboard(endpoint)
    if (ok) toast.success(t('mcpActivity.copied'))
    else toast.error(t('mcpActivity.copyFailed'))
  }

  return (
    <McpActivityPageView
      window={windowValue}
      onWindowChange={setWindowValue}
      items={data?.items ?? []}
      generatedAt={data?.generatedAt}
      isLoading={isLoading}
      isError={isError}
      isFetching={isFetching}
      onRefresh={() => void refetch()}
      endpoint={endpoint}
      onCopyEndpoint={() => void onCopyUrl()}
      headerLinks={
        <>
          <Button size="sm" asChild><Link to="?tab=network">{t('privateAccess.title')}</Link></Button>
          <Button variant="outline" size="sm" asChild>
            <Link to="/agent-call-logs">{t('mcpActivity.openLogs')}</Link>
          </Button>
          <Button variant="outline" size="sm" asChild>
            <Link to="/agent-tokens">{t('mcpActivity.revokeToken')}</Link>
          </Button>
        </>
      }
    />
  )
}
