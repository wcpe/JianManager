import { Link, useParams, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ArrowLeft } from 'lucide-react'
import { skipToken, useQuery } from '@tanstack/react-query'
import { checkFileAccess } from '@/api/files'
import { useInstance } from '@/api/instances'
import ResourceExplorer from '@/components/explorer/ResourceExplorer'
import { Button } from '@jianmanager/ui/components/button'
import { PageShell } from '@jianmanager/ui/components/layout'
import { resolveInstanceFileDeepLink } from '@/lib/shared/paths'

/** 
 * 实例文件深链页：`/instances/:id/files?path=&file=&mode=`。
 * 独立于控制台页签，便于浏览器新标签并排；不并入控制台热缓存 key。
 */
export default function InstanceFilesPage() {
  const { id } = useParams<{ id: string }>()
  const [searchParams] = useSearchParams()
  const { t } = useTranslation()
  const instanceId = Number(id)
  const validId = Number.isFinite(instanceId) && instanceId > 0
  const file = searchParams.get('file')
  const link = resolveInstanceFileDeepLink(searchParams.get('path'), file)
  // 只有未标明类型的旧链接需要探测。资源管理器只在挂载时读取初始路径。
  const candidate = file?.trim() ? undefined : link.initialFile
  const access = useQuery({
    queryKey: ['instance-file-link', instanceId, candidate],
    queryFn: validId && candidate ? () => checkFileAccess(instanceId, candidate) : skipToken,
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
  })
  // mode=manage 预留给 Config；MVP 仅 files（spec）
  //
  // `isError` 必须消费：实例 404 / 已被删除时若只把标题回退成 `#id` 照常渲染整页，
  // 用户看到的是一个「看起来正常」的文件浏览器，点进去每一步都失败。
  const { data: instance, isError } = useInstance(validId ? instanceId : 0)

  if (!validId || isError) {
    return <p className="p-4 text-muted-foreground">{t('serverConsole.noInstance')}</p>
  }
  if (candidate && access.isPending) {
    return <p className="p-4 text-muted-foreground">{t('common.loading')}</p>
  }
  if (candidate && access.isError) {
    return (
      <div role="alert" className="flex items-center gap-2 p-4 text-sm">
        {t('files.loadFailed')}
        <Button size="sm" variant="outline" onClick={() => void access.refetch()}>{t('common.retry')}</Button>
      </div>
    )
  }
  const { initialDir, initialFile } = candidate && (!access.data?.exists || access.data.isDir)
    ? { initialDir: candidate, initialFile: undefined }
    : link

  return (
    // 阶段 6 页面迁移：外壳改用 PageShell 的 tool 变体（gap-0 p-0），再补回本页原有的 p-3
    // ——它是自带滚动的文件浏览器工具页，不需要 PageShell 默认的 px-[25px] py-[22px]。
    // data-testid 由 PageShell spread 透传。
    <PageShell variant="tool" className="p-[clamp(8px,1vw,16px)]" data-testid="instance-files-page">
      <header className="mb-2 flex shrink-0 items-center gap-2">
        <Button asChild size="sm" variant="ghost" className="h-8 gap-1 px-2">
          <Link to={`/instances/${instanceId}?tab=resource`}>
            <ArrowLeft className="size-3.5" />
            {t('files.backToConsole')}
          </Link>
        </Button>
        <h1 className="truncate text-sm font-semibold">
          {t('files.filesPageTitle', { name: instance?.name ?? `#${instanceId}` })}
        </h1>
      </header>
      <div className="min-h-0 flex-1">
        <ResourceExplorer
          key={JSON.stringify([instanceId, initialDir, initialFile])}
          instanceId={instanceId}
          initialDir={initialDir}
          initialFile={initialFile}
          draftKey="resource-deeplink"
        />
      </div>
    </PageShell>
  )
}
