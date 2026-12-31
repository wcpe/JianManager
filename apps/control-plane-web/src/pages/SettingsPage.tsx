// 视图已回迁应用侧（迁包已撤销）；本层只做平台配置取数/保存、客户端偏好（主题/语言）落盘与出站测试按钮接线。
import { Activity, lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router'
import { toast } from 'sonner'
import { useAuthStore } from '@/stores/auth'
import { usePermissionsStore } from '@/stores/permissions'
import { useThemeStore } from '@/stores/theme'
import { changeLanguage } from '@/i18n'
import { isPlatformAdmin } from '@/lib/shared/roles'
import { useSettings, useUpdateSettings } from '@/api/settings'
import { settingsTabs, type SettingsTab } from '@/lib/settings/settings-form'
import { ROUTE_CHUNKS } from '@/lib/shared/route-chunks'
import { OutboundTestButton } from '@/components/nodes/OutboundTestButton'
import { SettingsPageView } from '@/components/views/settings/SettingsPageView'
import { InstanceMetricSettingsPanel } from '@/components/views/instances/InstanceMetricSettingsPanel'
import {
  readInstanceMetricPreferences,
  writeInstanceMetricPreferences,
  type InstanceMetricPreferences,
} from '@/lib/instances/instance-metric-prefs'

const About = lazy(ROUTE_CHUNKS['/about'])
const AssistantSettings = lazy(ROUTE_CHUNKS['/settings/ai'])

/** 从 mutation 错误里取后端消息，缺省回落到兜底文案。 */
function errMessage(err: unknown, fallback: string): string {
  const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
  return msg || fallback
}

/** 
 * 系统设置页容器：平台配置取数、保存 mutation、客户端偏好（主题/语言）落盘
 * 与两处出站连通性测试入口的接线都在这里决定，分类导航、分类面板与未保存拦截交共享视图。
 *
 * 受控状态归容器：当前分类 `category`——它是「面板在看哪一组配置」的筛选语义。
 * 编辑草稿、待确认切换与草稿键清理留在视图内（它们不随应用运行时变化）。
 * 主题与语言的值/变更经 props 注入，视图不 import 任何 store，也不自行切语言。
 * 平台配置分类仅平台管理员可见，角色判定在应用侧完成后注入。
 * 保留同路径默认导出，路由表无需改动。
 */
export default function SettingsPage() {
  const { t, i18n } = useTranslation()
  const role = useAuthStore((s) => s.role)
  // 明暗偏好：只订阅本页要用的两个字段（主题色变化不牵动本页重渲染）。
  const claimsUserId = useAuthStore((s) => s.claimsUserId)
  const [metricPreferenceOverride, setMetricPreferenceOverride] = useState<{ userId: number | null; value: InstanceMetricPreferences } | null>(null)
  const metricPreferences = metricPreferenceOverride?.userId === claimsUserId
    ? metricPreferenceOverride.value
    : readInstanceMetricPreferences(claimsUserId)
  const updateMetricPreferences = (value: InstanceMetricPreferences) => {
    writeInstanceMetricPreferences(claimsUserId, value)
    setMetricPreferenceOverride({ userId: claimsUserId, value })
  }
  const theme = useThemeStore((s) => s.theme)
  const setTheme = useThemeStore((s) => s.setTheme)
  const motionLevel = useThemeStore((s) => s.motionLevel)
  const setMotionLevel = useThemeStore((s) => s.setMotionLevel)
  const admin = usePermissionsStore(s => s.loaded ? s.isPlatformAdmin : isPlatformAdmin(role))
  const { data, isLoading, isError, refetch } = useSettings(admin)
  const update = useUpdateSettings()

  const tabs = settingsTabs(admin)
  const [params, setParams] = useSearchParams()
  const requestedTab = params.get('tab')
  const category = tabs.find(tab => tab === requestedTab) ?? 'appearance'
  const [visitedAssistant, setVisitedAssistant] = useState(category === 'ai')

  // 路由宿主按 pathname 重建。只记录当前标签，许可详情返回时也能回到原面板。
  function selectTab(next: SettingsTab) {
    // 深链进入时权限可能晚于首屏到达，离开助手时也记住已挂载的草稿。
    if (category === 'ai' || next === 'ai') setVisitedAssistant(true)
    const updated = new URLSearchParams(params)
    if (next === 'appearance') updated.delete('tab')
    else updated.set('tab', next)
    setParams(updated, { replace: true, preventScrollReset: true })
  }

  const loading = <div role="status" className="p-4 text-sm text-muted-foreground">{t('common.loading')}</div>
  return (
    <SettingsPageView
      categories={tabs}
      category={category}
      onCategoryChange={selectTab}
      data={data}
      isLoading={isLoading}
      isError={isError}
      saving={update.isPending}
      onRetry={() => void refetch()}
      onSave={async (changed) => {
        try {
          await update.mutateAsync({ values: changed })
          toast.success(t('settings.saved', '已保存'))
          // 成功：视图据此清掉已落库的草稿键。
          return true
        } catch (err) {
          toast.error(errMessage(err, t('settings.saveFailed', '保存失败')))
          return false
        }
      }}
      theme={theme}
      onThemeChange={setTheme}
      motionLevel={motionLevel}
      onMotionLevelChange={setMotionLevel}
      language={i18n.language as 'zh' | 'en'}
      onLanguageChange={changeLanguage}
      instanceMetricsEntry={
        <InstanceMetricSettingsPanel
          value={metricPreferences}
          onChange={updateMetricPreferences}
          idPrefix="settings-instance-metric"
        />
      }
      renderOutboundTest={({ category: testCategory }) =>
        testCategory === 'network' ? (
          // 出站代理测试：目标可自定义。
          <OutboundTestButton
            defaultUrl="https://www.google.com"
            editable
            label={t('diagnostics.testProxy', '测试出站连通性')}
          />
        ) : (
          // JDK 下载源可达性测试：固定目标。
          <OutboundTestButton
            defaultUrl="https://api.foojay.io/disco/v3.0/distributions"
            label={t('diagnostics.testJdkSource', '测试 JDK 下载源')}
          />
        )
      }
      aboutPanel={
        <Suspense fallback={loading}>
          <About embedded />
        </Suspense>
      }
      assistantPanel={admin && (visitedAssistant || category === 'ai') && (
        // 首次选择后保留提示词等独立草稿，切走时暂停隐藏面板的订阅。
        <Activity mode={category === 'ai' ? 'visible' : 'hidden'}>
          <Suspense fallback={loading}>
            <AssistantSettings embedded />
          </Suspense>
        </Activity>
      )}
    />
  )
}
