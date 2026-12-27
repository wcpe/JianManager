import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { ArrowLeft, RotateCcw, Trash2 } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { ListSkeleton, PageShell } from '@jianmanager/ui/components/layout'
import { Panel } from '@jianmanager/ui/components/panel'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import type { FileTrashEntry } from '@/api/files'

export interface RecycleBinPageViewProps {
  instanceId: number
  instanceName: string
  items?: FileTrashEntry[]
  loading: boolean
  failed: boolean
  onRestore: (id: number) => Promise<void>
  onPurge: (id: number) => Promise<void>
  pending?: boolean
}

/** 独立回收站页面。回收站拥有自己的路径和目录语义，不再覆盖文件列表抽屉。 */
export default function RecycleBinPageView({
  instanceId,
  instanceName,
  items = [],
  loading,
  failed,
  onRestore,
  onPurge,
  pending = false,
}: RecycleBinPageViewProps) {
  const { t } = useTranslation()
  const [purgeTarget, setPurgeTarget] = useState<FileTrashEntry | null>(null)

  return (
    <PageShell variant="tool" className="min-h-0 p-[clamp(8px,1vw,16px)]">
      <header className="mb-3 flex shrink-0 items-center gap-2">
        <Button asChild size="sm" variant="ghost" className="h-8 gap-1 px-2">
          <Link to={`/instances/${instanceId}/files`}>
            <ArrowLeft className="size-3.5" />
            {t('files.backToFiles', '返回文件管理')}
          </Link>
        </Button>
        <div className="min-w-0">
          <h1 className="truncate text-base font-semibold">{t('files.recycleBin')}</h1>
          <p className="truncate text-xs text-muted-foreground">{instanceName} · {t('files.recycleBinHint')}</p>
        </div>
      </header>

      <Panel title={t('files.recycleBin')} bodyClassName="min-h-0 p-0">
        {loading ? (
          <div className="p-4"><ListSkeleton rows={6} /></div>
        ) : failed ? (
          <p role="alert" className="p-6 text-sm text-destructive">{t('files.recycleBinLoadFailed')}</p>
        ) : items.length === 0 ? (
          <EmptyState icon={<Trash2 />} title={t('files.recycleBinEmpty')} description={t('files.recycleBinHint')} />
        ) : (
          <ul className="divide-y">
            {items.map((item) => (
              <li key={item.id} className="flex min-w-0 flex-col gap-3 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
                <div className="min-w-0">
                  <p className="truncate text-sm font-medium">{item.name}</p>
                  <p className="truncate font-mono text-xs text-muted-foreground">{item.originalPath}</p>
                  <p className="text-xs text-muted-foreground">{new Date(item.deletedAt).toLocaleString()}</p>
                </div>
                <div className="flex shrink-0 gap-2">
                  <Button size="sm" variant="outline" disabled={pending} onClick={() => void onRestore(item.id)}>
                    <RotateCcw className="size-3.5" /> {t('files.restore')}
                  </Button>
                  <Button size="sm" variant="destructive" disabled={pending} onClick={() => setPurgeTarget(item)}>
                    <Trash2 className="size-3.5" /> {t('files.purge')}
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Panel>

      <DangerConfirm
        open={purgeTarget !== null}
        title={t('files.purge')}
        description={t('files.purgeConfirm', { name: purgeTarget?.name ?? '' })}
        confirmLabel={t('files.purge')}
        pending={pending}
        onConfirm={() => {
          const id = purgeTarget?.id
          setPurgeTarget(null)
          if (id != null) void onPurge(id)
        }}
        onCancel={() => setPurgeTarget(null)}
      />
    </PageShell>
  )
}
