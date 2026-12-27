import { useMemo, useState } from 'react'
import { toast } from 'sonner'
import { useConfigDiscover } from '@/api/configs'
import { matchPluginConfigPaths } from '@/lib/plugins/plugin-config-paths'
import { PluginManager as PluginManagerImpl } from '@/components/views/plugins/PluginManager'
import type { PluginManagerProps as PluginManagerPropsFull } from '@/components/views/plugins/PluginManager'
import { usePlugins, useUploadPlugin, useDeletePlugin, useTogglePlugin, usePluginBatchDeploy } from '@/api/plugins'
import { useRuntimeAssetsOverview } from '@/api/runtimeAssets'
import { useInstanceSearch } from '@/api/instances'
import { useDebounced } from '@/lib/hooks/use-debounced'

/**
 * 对外 props（沿用原导出名）：接线层自己注入的字段从调用点口径里排除，
 * 调用点传入实例编号，以及可选的配置页跳转回调。
 */
export type PluginManagerProps = Omit<
  PluginManagerPropsFull,
  | 'plugins'
  | 'configPaths'
  | 'isLoading'
  | 'errorText'
  | 'isUploading'
  | 'onUpload'
  | 'isToggling'
  | 'onToggle'
  | 'isDeleting'
  | 'onDelete'
  | 'assets'
  | 'isAssetsLoading'
  | 'instances'
  | 'isInstancesLoading'
  | 'isDeploying'
  | 'onBatchDeploy'
  | 'deployResult'
  | 'onNotify'
>

/**
 * 插件/模组管理面板的应用接线层。
 *
 * 视图本体是受控视图（见 components/views）；本层注入：插件列表与加载/失败态、四种操作（上传含进度回传 /
 * 启停 / 删除 / 批量部署）、制品库与实例候选，以及把提示回执接回 toast。其余 props 原样透传。
 */
export default function PluginManager({ instanceId, onOpenConfig }: PluginManagerProps) {
  const pluginsQ = usePlugins(instanceId)
  // 与配置页共用同一实例的发现缓存；画布、无权限或只有模组时不触发递归查询。
  const discoverEnabled = !!onOpenConfig && pluginsQ.data?.some((plugin) => plugin.dir === 'plugins')
  const discover = useConfigDiscover(discoverEnabled ? instanceId : 0)
  const configPaths = useMemo(() => {
    if (!discoverEnabled || !pluginsQ.data || !discover.data || discover.isError || discover.data.truncated) return undefined
    return matchPluginConfigPaths(pluginsQ.data, discover.data.files ?? [])
  }, [discoverEnabled, pluginsQ.data, discover.data, discover.isError])
  const upload = useUploadPlugin(instanceId)
  const toggle = useTogglePlugin(instanceId)
  const remove = useDeletePlugin(instanceId)
  const assetsQ = useRuntimeAssetsOverview()
  const batchDeploy = usePluginBatchDeploy()
  // 批量部署对话框关闭时不查询实例；打开后对输入防抖，避免每个字符都打搜索接口。
  const [batchDialogOpen, setBatchDialogOpen] = useState(false)
  const [instanceQuery, setInstanceQuery] = useState('')
  const debouncedInstanceQuery = useDebounced(instanceQuery, 300).trim()
  const instancesQ = useInstanceSearch(
    { q: debouncedInstanceQuery || undefined, pageSize: 20, sort: 'name', order: 'asc' },
    batchDialogOpen,
  )

  return (
    <PluginManagerImpl
      instanceId={instanceId}
      plugins={pluginsQ.data}
      configPaths={configPaths}
      configDiscoveryTruncated={discover.data?.truncated === true}
      onOpenConfig={onOpenConfig}
      onBatchDeployOpenChange={setBatchDialogOpen}
      isLoading={pluginsQ.isLoading}
      errorText={
        pluginsQ.error
          ? (pluginsQ.error as Error & { response?: { data?: { message?: string } } }).response?.data?.message ||
            (pluginsQ.error as Error).message
          : undefined
      }
      isUploading={upload.isPending}
      onUpload={({ file, dir, overwrite, onProgress, onSettled }) =>
        upload.mutate({ file, dir, overwrite, onProgress }, { onSettled: (_, error) => onSettled(!error) })
      }
      isToggling={toggle.isPending}
      onToggle={({ name, dir }) => toggle.mutate({ name, dir })}
      isDeleting={remove.isPending}
      onDelete={({ name, dir }) => remove.mutate({ name, dir })}
      assets={assetsQ.data?.assets.find((g) => g.type === 'plugin')?.items ?? []}
      isAssetsLoading={assetsQ.isLoading}
      instances={instancesQ.data?.items ?? []}
      isInstancesLoading={instancesQ.isLoading}
      isDeploying={batchDeploy.isPending}
      onBatchDeploy={(args) => batchDeploy.mutate(args)}
      deployResult={batchDeploy.data ?? null}
      onInstanceQueryChange={setInstanceQuery}
      onNotify={(kind, message) =>
        kind === 'success' ? toast.success(message) : kind === 'error' ? toast.error(message) : toast(message)
      }
    />
  )
}
