// 视图已回迁应用侧（迁包已撤销）；本层只做目录查询与五个写动作（含提示文案）的接线。
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useBootstrapServerProbe, useCacheServerProbeVersion, useServerProbeCatalog, useSetGlobalProbeVersion, useSyncServerProbeSource, useUploadServerProbeVersion } from '@/api/artifactVersions'
import type { ServerProbeBootstrapResult } from '@/api/artifactVersions'
import { ArtifactVersionsPageView } from '@/components/views/artifacts/ArtifactVersionsPageView'

/** 从 mutation 错误里取后端消息，缺省回落到兜底文案。 */
function errMessage(err: unknown, fallback: string): string {
  const msg = (err as { response?: { data?: { message?: string } } })?.response?.data?.message
  return msg || fallback
}

/** 
 * ServerProbe 制品版本库（线上来源本地上传）容器：目录查询与
 * 同步、上传、缓存、设全局默认四个 mutation（何时发请求、成功提示什么、失败如何取后端消息）
 * 全部留在此处；列表与上传表单交共享视图，它只上报用户动作并按返回值决定是否复位表单。
 * 保留同路径默认导出，路由表无需改动。
 */
export default function ArtifactVersionsPage() {
  const { t } = useTranslation()
  const { data: catalog, isLoading, isError } = useServerProbeCatalog()
  const sync = useSyncServerProbeSource()
  const upload = useUploadServerProbeVersion()
  const cache = useCacheServerProbeVersion()
  const setDefault = useSetGlobalProbeVersion()
  const bootstrap = useBootstrapServerProbe()
  // 最近一次准备结果：面板据此显示版本来源与「还缺公共基址/插件桥」的提示。
  const [bootstrapResult, setBootstrapResult] = useState<ServerProbeBootstrapResult | null>(null)

  return (
    <ArtifactVersionsPageView
      catalog={catalog}
      isLoading={isLoading}
      isError={isError}
      syncPending={sync.isPending}
      uploadPending={upload.isPending}
      cachePending={cache.isPending}
      defaultPending={setDefault.isPending}
      bootstrapPending={bootstrap.isPending}
      bootstrapResult={bootstrapResult}
      onBootstrap={() => {
        bootstrap.mutate(undefined, {
          onSuccess: (result) => {
            setBootstrapResult(result)
            toast.success(t('artifactVersions.bootstrapSucceeded', { version: result.version }))
          },
          onError: (error) => toast.error(errMessage(error, t('artifactVersions.actionFailed'))),
        })
      }}
      onSync={(sourceId) => {
        sync.mutate(sourceId, {
          onSuccess: (result) => toast.success(t('artifactVersions.synced', { count: result.created })),
          onError: (error) => toast.error(errMessage(error, t('artifactVersions.actionFailed'))),
        })
      }}
      onUpload={async ({ version, file }) => {
        try {
          await upload.mutateAsync({ version, file })
          toast.success(t('artifactVersions.uploadSucceeded'))
          return true
        } catch (error) {
          toast.error(errMessage(error, t('artifactVersions.actionFailed')))
          return false
        }
      }}
      onCache={(versionId) => {
        cache.mutate(versionId, {
          onSuccess: () => toast.success(t('artifactVersions.cacheSucceeded')),
          onError: (error) => toast.error(errMessage(error, t('artifactVersions.actionFailed'))),
        })
      }}
      onSetGlobalDefault={(versionId) => {
        setDefault.mutate(versionId, {
          onSuccess: () => toast.success(t('artifactVersions.defaultSaved')),
          onError: (error) => toast.error(errMessage(error, t('artifactVersions.actionFailed'))),
        })
      }}
    />
  )
}
