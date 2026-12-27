import { useState } from 'react'
import { useConfigDiscover } from '@/api/configs'
import ConfigFileEditor from '@/components/config-explorer/ConfigFileEditor'
import ConfigVersionDrawer from '@/components/config-explorer/ConfigVersionDrawer'
import {
  GenericConfigSegment as GenericConfigSegmentView,
  type ConfigEditorSlot,
} from '@/components/views/console/GenericConfigSegment'

/** 实例页每次点击插件的配置入口都会发出一个新请求。 */
interface GenericConfigSegmentProps {
  instanceId: number
  openRequest?: { path: string }
}

/** 实例与路径共同隔离草稿、版本对比范围与回滚目标。 */
function WorkspaceEditor({ instanceId, path, dirty, ...props }: ConfigEditorSlot & { instanceId: number }) {
  const [versionsOpen, setVersionsOpen] = useState(false)
  return (
    <>
      <ConfigFileEditor
        {...props}
        workspace
        instanceId={instanceId}
        path={path}
        name={path.split('/').pop() ?? path}
        onAfterSave={() => { /* 保存请求会自动刷新配置缓存。 */ }}
        onOpenVersions={() => setVersionsOpen(true)}
      />
      {versionsOpen && (
        <ConfigVersionDrawer
          instanceId={instanceId}
          filePath={path}
          open={versionsOpen}
          onOpenChange={setVersionsOpen}
          rollbackBlocked={dirty}
          onRolledBack={() => setVersionsOpen(false)}
        />
      )}
    </>
  )
}

/** 复用配置发现、编辑和历史查询，不按外部指定的路径直接读取文件。 */
export default function GenericConfigSegment({ instanceId, openRequest }: GenericConfigSegmentProps) {
  const { data, isLoading, isError, refetch } = useConfigDiscover(instanceId)
  return (
    <GenericConfigSegmentView
      key={instanceId}
      openRequest={openRequest}
      files={data?.files ?? []}
      truncated={data?.truncated}
      isLoading={isLoading}
      isError={isError}
      onRetry={() => void refetch()}
      renderEditor={(props) => <WorkspaceEditor key={props.path} instanceId={instanceId} {...props} />}
    />
  )
}
