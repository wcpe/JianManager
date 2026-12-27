import { useCallback } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import ResourceExplorer from '@/components/views/explorer/ResourceExplorer'
import { fetchFileList, readFileContent, readFileTail, writeFileContent, deleteFile, renameFile, uploadFile, downloadFile, downloadArchive, checkFileAccess, chmodFile, searchFiles, listFileTrash, restoreFileTrash, purgeFileTrash } from '@/api/files'
import { listArchiveEntries, readArchiveEntry, decompile } from '@/api/archive'
import { reportInstanceDraft } from '@/lib/console/console-draft-registry'
import { useThemeStore } from '@/stores/theme'
import VersionDrawer from './VersionDrawer'
import RecycleBinDrawer from '@/components/views/explorer/RecycleBinDrawer'

// 配置增强能力的类型在这里转出：它的消费方（ConfigExplorer）按原路径 import。
export type { ConfigCapabilities } from '@/components/views/explorer/ResourceExplorer'

/** 接线层对外暴露的 props：包内视图的 props 去掉全部注入项。 */
type ConnectedProps = Omit<
  Parameters<typeof ResourceExplorer>[0],
  | 'fileApi'
  | 'toast'
  | 'reportDraft'
  | 'invalidateVersions'
  | 'theme'
  | 'searchFiles'
  | 'listArchiveEntries'
  | 'readArchiveEntry'
  | 'decompile'
  | 'renderVersionDrawer'
  | 'renderTrashDrawer'
>

function ConnectedRecycleBinDrawer({ instanceId, open, onOpenChange }: { instanceId: number; open: boolean; onOpenChange: (open: boolean) => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const query = useQuery({
    queryKey: ['fileTrash', instanceId],
    queryFn: () => listFileTrash(instanceId),
    enabled: open,
  })
  const restore = useMutation({
    mutationFn: (id: number) => restoreFileTrash(instanceId, id),
    onSuccess: () => { void qc.invalidateQueries({ queryKey: ['fileTrash', instanceId] }); void qc.invalidateQueries({ queryKey: ['files', instanceId] }); toast.success(t('files.restored')) },
    onError: () => toast.error(t('files.restoreFailed')),
  })
  const purge = useMutation({
    mutationFn: (id: number) => purgeFileTrash(instanceId, id),
    onSuccess: () => { void qc.invalidateQueries({ queryKey: ['fileTrash', instanceId] }); toast.success(t('files.purged')) },
    onError: () => toast.error(t('files.purgeFailed')),
  })
  return <RecycleBinDrawer open={open} onOpenChange={onOpenChange} items={query.data} loading={query.isLoading} failed={!!query.error} onRestore={(id) => restore.mutateAsync(id).then(() => undefined)} onPurge={(id) => purge.mutateAsync(id).then(() => undefined)} pending={restore.isPending || purge.isPending} />
}

/**
 * 共享资源管理器接线层：文件操作、提示通道、草稿登记、版本缓存失效、
 * 主题与三个归档/搜索取数都在这里注入；版本抽屉经渲染函数交回，它内部自带取数。
 * 消费方（ConfigExplorer / ExplorerTabHost / InstanceFilesPage 等）零改动。
 */
export default function ResourceExplorerConnected(props: ConnectedProps) {
  const qc = useQueryClient()
  const resolvedTheme = useThemeStore((s) => s.resolvedTheme)

  const invalidateVersions = useCallback(
    (path: string) => {
      qc.invalidateQueries({ queryKey: ['fileVersions', props.instanceId, path] })
    },
    [qc, props.instanceId],
  )

  const renderVersionDrawer = useCallback(
    (args: {
      instanceId: number
      filePath: string | null
      open: boolean
      onOpenChange: (open: boolean) => void
      onRolledBack: () => void
    }) => <VersionDrawer {...args} />,
    [],
  )

  const renderTrashDrawer = useCallback(
    (args: { open: boolean; onOpenChange: (open: boolean) => void }) => (
      <ConnectedRecycleBinDrawer instanceId={props.instanceId} {...args} />
    ),
    [props.instanceId],
  )

  return (
    <ResourceExplorer
      {...props}
      fileApi={{
        fetchFileList,
        readFileContent,
        readFileTail,
        writeFileContent,
        deleteFile,
        renameFile,
        uploadFile,
        downloadFile,
        downloadArchive,
        checkFileAccess,
        chmodFile,
      }}
      toast={toast}
      reportDraft={reportInstanceDraft}
      invalidateVersions={invalidateVersions}
      theme={resolvedTheme === 'dark' ? 'dark' : 'light'}
      searchFiles={searchFiles}
      listArchiveEntries={listArchiveEntries}
      readArchiveEntry={readArchiveEntry}
      decompile={decompile}
      renderVersionDrawer={renderVersionDrawer}
      renderTrashDrawer={renderTrashDrawer}
      trashHref={`/instances/${props.instanceId}/files/trash`}
    />
  )
}
