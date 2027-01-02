import { useMemo, useState, type ReactNode } from 'react'
import { useInstanceDraft } from '@/lib/console/use-instance-draft'
import { useTranslation } from 'react-i18next'
import { ChevronDown, FileCog, FileText, Folder, FolderOpen, Search } from 'lucide-react'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { ScrollableDialogBody, scrollableDialogContentClass } from '@jianmanager/ui/components/scrollable-dialog'
import { Skeleton } from '@jianmanager/ui/components/skeleton'
import DangerConfirm from '@/components/views/common/DangerConfirm'

/** 实例工作目录下已发现的配置文件。 */
export interface DiscoveredConfigFile {
  path: string
  supported: boolean
}

/** 编辑器和历史抽屉共享当前文件的未保存状态。 */
export interface ConfigEditorSlot {
  path: string
  dirty: boolean
  filePicker: ReactNode
  onClose: () => void
  onDirtyChange: (dirty: boolean) => void
}

/** 配置发现结果和应用层注入的文件编辑区。 */
export interface GenericConfigSegmentProps {
  files: DiscoveredConfigFile[]
  isLoading?: boolean
  isError?: boolean
  onRetry?: () => void
  truncated?: boolean
  openRequest?: { path: string }
  renderEditor: (args: ConfigEditorSlot) => ReactNode
}

const PAGE_SIZE = 40
const PRIMARY_FILE = 'server.properties'

/** 两组分别分页，服务端文件很多时也不把插件入口挤到最后一页。 */
interface FileListProps {
  files: DiscoveredConfigFile[]
  active?: string | null
  dirty: boolean
  onSelect: (path: string) => void
}

function FileGroup({ label, files, active, dirty, onSelect }: FileListProps & { label: string }) {
  const { t } = useTranslation()
  const [limit, setLimit] = useState(PAGE_SIZE)
  if (!files.length) return null
  const visible = files.slice(0, limit)
  // 外部入口可直接命中尚未展开的项；只补出该项，不渲染前面数千个文件。
  const selected = active && files.find((file) => file.path === active)
  if (selected && !visible.includes(selected)) visible.unshift(selected)
  return (
    <section className="min-w-0 pt-3">
      <h3 className="flex items-center gap-2 px-2 pb-1 text-xs font-medium text-muted-foreground">
        <span>{label}</span><span className="tabular-nums">{files.length}</span>
      </h3>
      <ul className="space-y-0.5">
        {visible.map(({ path, supported }) => {
          // 同名配置很多时优先展示插件名，次行保留插件目录内的完整相对路径。
          const plugin = /^plugins\/([^/]+)\/(.+)$/.exec(path)
          const name = plugin?.[1] ?? path.slice(path.lastIndexOf('/') + 1)
          const detail = plugin?.[2] ?? path.slice(0, path.lastIndexOf('/') + 1)
          const Icon = plugin ? Folder : supported ? FileCog : FileText
          return (
            <li key={path}>
              <Button
                type="button"
                variant="invisible"
                size="auto"
                title={path}
                aria-label={path}
                aria-pressed={active === path}
                onClick={() => onSelect(path)}
                className={cn(
                  'min-h-11 w-full justify-start gap-2 rounded-md px-2 py-1.5 text-left text-xs font-normal @2xl/config:min-h-9',
                  active === path ? 'bg-primary/10 font-medium text-primary' : 'text-foreground/80 hover:bg-muted hover:text-foreground',
                )}
              >
                <Icon aria-hidden className="size-3.5" />
                <span className="min-w-0 flex-1">
                  <span className="block truncate">{name}</span>
                  {detail && <span className="block truncate text-[11px] text-muted-foreground">{detail}</span>}
                </span>
                {dirty && active === path && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-status-warning" />}
              </Button>
            </li>
          )
        })}
      </ul>
      {visible.length < files.length && (
        <Button variant="ghost" size="sm" className="w-full text-xs text-primary" onClick={() => setLimit(limit + PAGE_SIZE)}>
          {t('config2.showMore', '显示更多')}<ChevronDown aria-hidden />
        </Button>
      )}
    </section>
  )
}

/** 过滤和分页只影响列表；即便没有匹配项，右侧编辑器也保持挂载。 */
function FileList({ files, ...props }: FileListProps) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const search = query.trim().toLowerCase()
  const { server, plugins } = useMemo(() => {
    const server: DiscoveredConfigFile[] = []
    const plugins: DiscoveredConfigFile[] = []
    for (const file of files) {
      if (search && !file.path.toLowerCase().includes(search)) continue
      if (file.path.startsWith('plugins/')) plugins.push(file)
      else if (file.path === PRIMARY_FILE) server.unshift(file)
      else server.push(file)
    }
    return { server, plugins }
  }, [files, search])
  const searchLabel = t('config2.searchFiles', '搜索配置文件')
  return (
    <>
      <div className="relative shrink-0 px-1 py-1">
        <Search aria-hidden className="pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <Input
          type="search"
          aria-label={searchLabel}
          placeholder={searchLabel}
          className="h-9 bg-background pl-7 text-sm @2xl/config:h-8 @2xl/config:text-xs"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
        />
      </div>
      <div key={search} className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-1 pb-1">
        <FileGroup {...props} label={t('config2.serverFiles', '服务端')} files={server} />
        <FileGroup {...props} label={t('config2.pluginFiles', '插件配置')} files={plugins} />
        {!server.length && !plugins.length && (
          <p className="py-8 text-center text-xs text-muted-foreground">{t('config2.noMatch', '没有匹配的文件')}</p>
        )}
      </div>
    </>
  )
}

/** 服务端与插件配置工作区；外部跳转、文件选择和关闭共用同一套草稿守卫。 */
export function GenericConfigSegment({
  files, isLoading, isError, onRetry, truncated, openRequest, renderEditor,
}: GenericConfigSegmentProps) {
  const { t } = useTranslation()
  // 未初始化与主动关闭必须区分，否则关闭或列表刷新会再次自动打开首项。
  const [active, setActive] = useState<string | null>()
  const [dirty, setDirty] = useState(false)
  useInstanceDraft('structured-config', dirty)
  const [pending, setPending] = useState<string | null>()
  const [missing, setMissing] = useState<string>()
  const [pickerOpen, setPickerOpen] = useState(false)
  const [handledRequest, setHandledRequest] = useState<GenericConfigSegmentProps['openRequest']>()

  function select(path: string | null, discard = false) {
    setPickerOpen(false)
    setPending(undefined)
    // 确认框停留期间发现结果可能刷新；目标消失时不能连带丢弃当前草稿。
    if (path !== null && !files.some((file) => file.path === path)) {
      setMissing(path)
      if (active === undefined) setActive(null)
      return
    }
    setMissing(undefined)
    if (path === active) return
    if (dirty && !discard) {
      setPending(path)
      return
    }
    setDirty(false)
    setActive(path)
  }

  // 页签保活恢复时只处理新请求。取消也算已消费；相同路径的下一次点击则是新对象。
  if (!isLoading && !isError) {
    if (openRequest && openRequest !== handledRequest) {
      setHandledRequest(openRequest)
      select(openRequest.path)
    } else if (!openRequest && active === undefined && files.length) {
      const primary = files.find((file) => file.path === PRIMARY_FILE) ?? files.find((file) => !file.path.startsWith('plugins/'))
      setActive((primary ?? files[0])?.path ?? null)
    }
  }

  const chooseLabel = t('config2.chooseFile', '选择配置文件')
  const picker = (
    <Button
      type="button"
      variant={active ? 'ghost' : 'outline'}
      className="h-11 shrink-0 gap-1 px-2 @2xl/config:hidden"
      aria-label={active ? t('config2.switchFile', '切换配置文件') : chooseLabel}
      aria-haspopup="dialog"
      onClick={() => setPickerOpen(true)}
    >
      <FolderOpen aria-hidden className="size-4" />
      {active ? <ChevronDown aria-hidden className="size-3" /> : chooseLabel}
    </Button>
  )
  const list = <FileList files={files} active={active} dirty={dirty} onSelect={select} />
  return (
    <div data-testid="config-segment" className="@container/config flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-md border bg-card text-card-foreground shadow-xs">
      {isError && (
        <div role="alert" className="flex items-center justify-center gap-2 p-3 text-sm text-destructive">
          {t('config2.discoverFailed', '加载配置文件列表失败')}
          {onRetry && <Button variant="outline" size="sm" onClick={onRetry}>{t('common.retry')}</Button>}
        </div>
      )}
      {truncated && <p role="status" className="border-b px-3 py-2 text-xs text-status-warning">{t('config2.truncated', '仅显示部分配置文件')}</p>}
      {missing !== undefined && (
        <p role="alert" className="border-b px-3 py-2 text-xs text-status-warning [overflow-wrap:anywhere]">
          {t('config2.missingFile', '未发现指定的配置文件')} <span className="font-mono">{missing}</span>
        </p>
      )}
      {files.length || active ? (
        <div className="flex min-h-0 min-w-0 flex-1">
          <aside aria-label={t('config2.title')} className="hidden min-h-0 w-[clamp(11rem,24%,15.5rem)] shrink-0 flex-col border-r bg-muted/25 px-1 py-2 @2xl/config:flex">
            {list}
          </aside>
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
            {active ? renderEditor({ path: active, dirty, filePicker: picker, onClose: () => select(null), onDirtyChange: setDirty }) : (
              <div className="m-auto p-4 text-sm text-muted-foreground">
                {picker}
                <span className="hidden @2xl/config:inline">{t('config2.selectHint')}</span>
              </div>
            )}
          </div>
        </div>
      ) : !isError && (isLoading ? (
        <div
          role="status"
          aria-label={t('common.loading')}
          data-testid="config-loading-skeleton"
          className="flex min-h-0 min-w-0 flex-1"
        >
          <span className="sr-only">{t('common.loading')}</span>
          <div className="hidden w-[clamp(11rem,24%,15.5rem)] shrink-0 flex-col gap-2 border-r bg-muted/25 px-3 py-3 @2xl/config:flex">
            <Skeleton className="h-8 w-full" />
            {Array.from({ length: 6 }, (_, index) => <Skeleton key={index} className="h-9 w-full" />)}
          </div>
          <div className="flex min-w-0 flex-1 flex-col gap-3 p-4">
            <div className="flex items-center justify-between gap-3">
              <Skeleton className="h-8 w-40" />
              <Skeleton className="h-8 w-20" />
            </div>
            <Skeleton className="h-24 w-full" />
            <Skeleton className="h-40 w-full" />
          </div>
        </div>
      ) : (
        <p role="status" className="p-8 text-center text-sm text-muted-foreground">{t('config2.empty')}</p>
      ))}
      <Dialog open={pickerOpen} onOpenChange={setPickerOpen}>
        <DialogContent className={cn(scrollableDialogContentClass, 'sm:max-w-sm')} aria-describedby={undefined}>
          <DialogHeader><DialogTitle>{chooseLabel}</DialogTitle></DialogHeader>
          <ScrollableDialogBody className="flex flex-col">{list}</ScrollableDialogBody>
        </DialogContent>
      </Dialog>
      <DangerConfirm
        open={pending !== undefined}
        title={t('config2.unsavedTitle', '尚有未保存的修改')}
        description={`${active ?? ''} · ${t('config2.unsavedNote', '继续操作将丢失当前文件的未保存修改。')}`}
        confirmLabel={pending === null ? t('config2.discardClose', '放弃修改并关闭') : t('config2.discardSwitch', '放弃修改并切换')}
        onCancel={() => setPending(undefined)}
        onConfirm={() => { if (pending !== undefined) select(pending, true) }}
      />
    </div>
  )
}
