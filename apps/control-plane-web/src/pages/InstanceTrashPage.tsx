import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { useInstance } from '@/api/instances'
import { listFileTrash, purgeFileTrash, restoreFileTrash } from '@/api/files'
import RecycleBinPageView from '@/components/views/explorer/RecycleBinPageView'

/** 实例文件回收站独立页面，路径为 `/instances/:id/files/trash`。 */
export default function InstanceTrashPage() {
  const { t } = useTranslation()
  const { id } = useParams<{ id: string }>()
  const instanceId = Number(id)
  const qc = useQueryClient()
  const instanceQuery = useInstance(Number.isFinite(instanceId) && instanceId > 0 ? instanceId : 0)
  const trashQuery = useQuery({
    queryKey: ['fileTrash', instanceId],
    queryFn: () => listFileTrash(instanceId),
    enabled: Number.isFinite(instanceId) && instanceId > 0,
  })
  const restore = useMutation({
    mutationFn: (trashId: number) => restoreFileTrash(instanceId, trashId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['fileTrash', instanceId] })
      void qc.invalidateQueries({ queryKey: ['files', instanceId] })
      toast.success(t('files.restored'))
    },
    onError: () => toast.error(t('files.restoreFailed')),
  })
  const purge = useMutation({
    mutationFn: (trashId: number) => purgeFileTrash(instanceId, trashId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['fileTrash', instanceId] })
      toast.success(t('files.purged'))
    },
    onError: () => toast.error(t('files.purgeFailed')),
  })

  if (!Number.isFinite(instanceId) || instanceId <= 0 || instanceQuery.isError) {
    return <p className="p-4 text-muted-foreground">{t('serverConsole.noInstance')}</p>
  }

  return (
    <RecycleBinPageView
      instanceId={instanceId}
      instanceName={instanceQuery.data?.name ?? `#${instanceId}`}
      items={trashQuery.data}
      loading={trashQuery.isLoading}
      failed={!!trashQuery.error}
      onRestore={(trashId) => restore.mutateAsync(trashId).then(() => undefined)}
      onPurge={(trashId) => purge.mutateAsync(trashId).then(() => undefined)}
      pending={restore.isPending || purge.isPending}
    />
  )
}
