import { useCallback, useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { checkFileAccess, readFileContent, writeFileContent } from '@/api/files'
import { InstanceConfigSurfacePanel as InstanceConfigSurfacePanelView } from '@/components/views/console/InstanceConfigSurfacePanel'
import { useConfigSurface, useUpdateConfigSurface } from '@/api/configSurface'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Button } from '@jianmanager/ui/components/button'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { Badge } from '@jianmanager/ui/components/badge'

/** 文件预览/编辑小窗：默认只读，明确点击编辑后才允许写入。 */
function ConfigFilePreviewDialog({
  instanceId,
  path,
  onClose,
}: {
  instanceId: number
  path: string | null
  onClose: () => void
}) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState('')

  const readQ = useQuery({
    queryKey: ['instance-file-preview', instanceId, path],
    queryFn: () => readFileContent(instanceId, path!),
    enabled: !!path,
  })
  const accessQ = useQuery({
    queryKey: ['instance-file-access', instanceId, path],
    queryFn: () => checkFileAccess(instanceId, path!),
    enabled: !!path,
  })
  const writeMut = useMutation({
    mutationFn: (content: string) => writeFileContent(instanceId, path!, content),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ['instance-file-preview', instanceId, path] })
      await qc.invalidateQueries({ queryKey: ['config-surface', instanceId] })
      setEditing(false)
    },
  })

  useEffect(() => {
    if (!path) return
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 文件切换时重置小窗状态
    setEditing(false)
    setDraft('')
  }, [path])

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 读取完成后同步文件草稿
    if (readQ.data !== undefined) setDraft(readQ.data)
  }, [readQ.data])

  const dirty = editing && readQ.data !== undefined && draft !== readQ.data
  const requestClose = () => {
    if (dirty && !window.confirm(t('configSurface.unsavedConfirm'))) return
    onClose()
  }

  return (
    <Dialog open={!!path} onOpenChange={(open) => { if (!open) requestClose() }}>
      <DialogContent className="flex max-h-[85vh] min-h-0 flex-col sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle className="truncate font-mono text-sm">{path || t('configSurface.filePreview')}</DialogTitle>
        </DialogHeader>
        <div className="flex min-h-0 flex-1 flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
            <Badge variant={accessQ.data?.readable ? 'secondary' : 'destructive'}>
              {accessQ.isLoading ? t('configSurface.accessChecking') : accessQ.data?.readable ? t('configSurface.accessReadable') : t('configSurface.accessUnavailable')}
            </Badge>
            {accessQ.data?.writable && <Badge variant="outline">{t('configSurface.accessWritable')}</Badge>}
            {readQ.isError && <span className="text-destructive">{t('configSurface.readFailed')}</span>}
          </div>
          <Textarea
            aria-label={t('configSurface.fileContent')}
            className="min-h-0 flex-1 resize-none font-mono text-xs"
            value={readQ.isLoading ? '' : draft}
            readOnly={!editing}
            placeholder={readQ.isLoading ? t('common.loading') : undefined}
            onChange={(event) => setDraft(event.target.value)}
          />
        </div>
        <DialogFooter className="gap-2 sm:justify-between">
          <div className="text-[11px] text-muted-foreground">
            {dirty ? t('configSurface.unsavedChanges') : editing ? t('configSurface.editing') : t('configSurface.readOnly')}
          </div>
          <div className="flex gap-2">
            <Button type="button" variant="outline" onClick={requestClose}>{t('common.close')}</Button>
            {editing ? (
              <Button
                type="button"
                disabled={!dirty || writeMut.isPending || !accessQ.data?.writable}
                onClick={() => writeMut.mutate(draft)}
              >
                {writeMut.isPending ? t('common.saving') : t('common.save')}
              </Button>
            ) : (
              <Button
                type="button"
                disabled={readQ.isLoading || !!readQ.isError || !accessQ.data?.writable}
                onClick={() => setEditing(true)}
              >
                {t('configSurface.editFile')}
              </Button>
            )}
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** 实例「关键配置」面板的应用接线层。 */
export default function InstanceConfigSurfacePanel({ instanceId }: { instanceId: number }) {
  const { data: items, isLoading } = useConfigSurface(instanceId)
  const update = useUpdateConfigSurface(instanceId)
  const [filePath, setFilePath] = useState<string | null>(null)
  const openFile = useCallback((path: string) => setFilePath(path), [])

  return (
    <>
      <InstanceConfigSurfacePanelView
        instanceId={instanceId}
        items={items}
        isLoading={isLoading}
        isSaving={update.isPending}
        onSave={(updates) => update.mutate(updates)}
        onOpenFile={openFile}
      />
      <ConfigFilePreviewDialog instanceId={instanceId} path={filePath} onClose={() => setFilePath(null)} />
    </>
  )
}
