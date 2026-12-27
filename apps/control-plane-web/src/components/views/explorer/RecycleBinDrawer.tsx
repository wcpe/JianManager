import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { RotateCcw, Trash2 } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@jianmanager/ui/components/sheet'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import type { FileTrashEntry } from '@/api/files'

export interface RecycleBinDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  items?: FileTrashEntry[]
  loading: boolean
  failed: boolean
  onRestore: (id: number) => void | Promise<void>
  onPurge: (id: number) => void | Promise<void>
  pending?: boolean
}

/** 兼容异步调用方，同时把已由调用方处理的失败 Promise 收口在事件边界。 */
function invokeRecycleBinAction(action: (id: number) => void | Promise<void>, id: number) {
  const result = action(id)
  if (result && typeof result.then === 'function') {
    void result.catch(() => undefined)
  }
}

export default function RecycleBinDrawer({
  open,
  onOpenChange,
  items = [],
  loading,
  failed,
  onRestore,
  onPurge,
  pending = false,
}: RecycleBinDrawerProps) {
  const { t } = useTranslation()
  const [purgeTarget, setPurgeTarget] = useState<FileTrashEntry | null>(null)
  return (
    <>
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>{t('files.recycleBin')}</SheetTitle>
            <SheetDescription>{t('files.recycleBinHint')}</SheetDescription>
          </SheetHeader>
          <div className="flex-1 overflow-auto p-3">
            {loading ? <p className="text-xs text-muted-foreground">{t('common.loading')}</p> : failed ? (
              <p className="text-xs text-destructive">{t('files.recycleBinLoadFailed')}</p>
            ) : items.length === 0 ? (
              <p className="text-xs text-muted-foreground">{t('files.recycleBinEmpty')}</p>
            ) : (
              <ul className="space-y-2">
                {items.map((item) => (
                  <li key={item.id} className="rounded-md border p-2 text-xs">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <p className="truncate font-medium">{item.name}</p>
                        <p className="truncate font-mono text-[10px] text-muted-foreground">{item.originalPath}</p>
                        <p className="text-[10px] text-muted-foreground">{new Date(item.deletedAt).toLocaleString()}</p>
                      </div>
                      <div className="flex shrink-0 gap-1">
                        <Button size="icon-sm" variant="ghost" title={t('files.restore')} aria-label={t('files.restore')} disabled={pending} onClick={() => invokeRecycleBinAction(onRestore, item.id)}>
                          <RotateCcw className="size-3.5" />
                        </Button>
                        <Button size="icon-sm" variant="ghost" title={t('files.purge')} aria-label={t('files.purge')} disabled={pending} onClick={() => setPurgeTarget(item)}>
                          <Trash2 className="size-3.5 text-destructive" />
                        </Button>
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </SheetContent>
      </Sheet>
      <DangerConfirm
        open={purgeTarget !== null}
        title={t('files.purge')}
        description={t('files.purgeConfirm', { name: purgeTarget?.name ?? '' })}
        confirmLabel={t('files.purge')}
        pending={pending}
        onConfirm={() => {
          const id = purgeTarget?.id
          setPurgeTarget(null)
          if (id != null) invokeRecycleBinAction(onPurge, id)
        }}
        onCancel={() => setPurgeTarget(null)}
      />
    </>
  )
}
