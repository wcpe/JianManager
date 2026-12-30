import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Box, Ellipsis, Info, Layers, Package, Power, Puzzle, Search, SlidersHorizontal, Trash2, Upload, UploadCloud } from 'lucide-react'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@jianmanager/ui/components/tabs'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@jianmanager/ui/components/dropdown-menu'
import type { PluginInfo } from '@/lib/plugins/plugin-contracts'
import type { AssetInfo } from '@/lib/artifacts/asset-contracts'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import { Button } from '@jianmanager/ui/components/button'
import { Badge } from '@jianmanager/ui/components/badge'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { EmptyState } from '@jianmanager/ui/components/empty-state'
import { Panel } from '@jianmanager/ui/components/panel'
import { Progress } from '@jianmanager/ui/components/progress'
import { Skeleton } from '@jianmanager/ui/components/skeleton'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@jianmanager/ui/components/dialog'
import { Input } from '@jianmanager/ui/components/input'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { cn } from '@jianmanager/ui'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@jianmanager/ui/components/table'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@jianmanager/ui/components/select'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { formatFileSize } from '@/lib/shared/format-file-size'

const MANAGED_DIRS = ['plugins', 'mods', 'resourcepacks', 'datapacks'] as const

type ManagedDir = (typeof MANAGED_DIRS)[number]

const UPLOAD_ACCEPT: Record<ManagedDir, string> = {
  plugins: '.jar',
  mods: '.jar',
  resourcepacks: '.zip',
  datapacks: '.zip',
}

interface UploadCandidate {
  file: File
  dir: ManagedDir
}

interface UploadProgress {
  fileName: string
  loaded: number
  total: number
}

/** 插件/模组单服管理面板：列表 + 启用/禁用 + 上传 + 删除（二次确认）。 */
export interface PluginManagerProps {
  /** 当前实例 id */
  instanceId: number
  /** 制品列表（应用侧 `usePlugins`）。 */
  plugins?: PluginInfo[]
  /** 配置发现结果中的明确匹配，键为插件完整文件名，仅对插件目录有效。 */
  configPaths?: ReadonlyMap<string, string>
  /** 配置发现被后端截断时显示提示，且不提供不完整的配置跳转。 */
  configDiscoveryTruncated?: boolean
  /** 仅能切换到配置页的宿主提供此回调。 */
  onOpenConfig?: (path: string) => void
  /** 批量部署弹窗开合回调，供宿主门控目标实例查询。 */
  onBatchDeployOpenChange?: (open: boolean) => void
  isLoading?: boolean
  /** 读取失败原因（有值时展示失败态）。 */
  errorText?: string
  /** 上传中（按钮禁用 + 进度态）。 */
  isUploading?: boolean
  /** 上传一个文件（应用侧 `useUploadPlugin`）；进度经 onProgress 回传，结束时调 onSettled。 */
  onUpload?: (args: {
    file: File
    dir: string
    overwrite: boolean
    onProgress: (loaded: number, total: number) => void
    onSettled: (success?: boolean) => void
  }) => void
  /** 启用/禁用中。 */
  isToggling?: boolean
  onToggle?: (args: { name: string; dir: string }) => void
  /** 删除中。 */
  isDeleting?: boolean
  onDelete?: (args: { name: string; dir: string }) => void
  /** 制品库中的插件制品（应用侧 `useRuntimeAssetsOverview`）。 */
  assets?: AssetInfo[]
  isAssetsLoading?: boolean
  /** 目标实例候选（应用侧 `useInstanceSearch`）。 */
  instances?: InstanceInfo[]
  isInstancesLoading?: boolean
  /** 批量部署中。 */
  isDeploying?: boolean
  onBatchDeploy?: (args: {
    assetIds: number[]
    target: { ids: number[] }
    destination: 'plugins' | 'mods'
    overwrite: boolean
  }) => void
  /** 部署结果（成功后展示回执）。 */
  deployResult?: {
    total: number
    succeeded: number
    failed: number
    /** 被跳过的目标数（实例不可用等）。 */
    skipped?: number
    /** 本次请求的实例数 / 资产数（回执里写明，便于核对）。 */
    requestedInstances?: number
    requestedAssets?: number
    /** 逐实例结果。 */
    results?: Array<{ id: number | string; name: string; skipped?: boolean; reason?: string; error?: string }>
    /** 逐实例 × 逐插件结果。 */
    items?: Array<{ instanceId: number; assetId: number; ok: boolean; error?: string }>
  } | null
  /** 批量部署对话框的实例搜索词变化（应用侧据此外发查询）。 */
  onInstanceQueryChange?: (query: string) => void
  /** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
  onNotify?: (kind: 'success' | 'error' | 'info', message: string) => void
}

const DIR_ICONS = { plugins: Puzzle, mods: Box, resourcepacks: Package, datapacks: Layers }
const ICON_TONES = ['bg-status-success/10 text-status-success', 'bg-status-info/10 text-status-info', 'bg-primary/10 text-primary']

// 配色只取决于文件名，不随筛选或排序改变，也不承担启禁状态的含义。
function iconTone(name: string) {
  let sum = 0
  for (const char of name) sum += char.charCodeAt(0)
  return ICON_TONES[sum % ICON_TONES.length]
}

type FileAction = { kind: 'toggle' | 'delete'; plugin: PluginInfo }

/** 切换实例时销毁旧文件的待确认状态，避免把操作提交到新实例。 */
export function PluginManager(props: PluginManagerProps) {
  return <PluginPanel key={props.instanceId} {...props} />
}

function PluginPanel(props: PluginManagerProps) {
  const { t } = useTranslation()
  const { plugins = [], isLoading, errorText, onToggle, onDelete, isDeleting, isToggling } = props
  const [dir, setDir] = useState<ManagedDir>('plugins')
  const [query, setQuery] = useState('')
  const [status, setStatus] = useState('all')
  const [action, setAction] = useState<FileAction | null>(null)
  const [uploadOpen, setUploadOpen] = useState(false)
  const [batchOpen, setBatchOpen] = useState(false)
  const current = plugins.filter((item) => item.dir === dir)
  const enabled = current.filter((item) => item.enabled).length
  const dirName = dirLabel(t, dir)
  const search = query.trim().toLowerCase()
  const shown = current.filter((item) => {
    if (status !== 'all' && item.enabled !== (status === 'enabled')) return false
    return !search || [item.name, dir, dirName, pluginMetadata(item)].join(' ').toLowerCase().includes(search)
  })
  const totalSize = shown.reduce((sum, item) => sum + item.size, 0)
  const uploadLabel = t('plugins.uploadCategory', '上传{{dir}}', { dir: dirName })
  const title = t('plugins.managerTitle', '插件管理')
  const ready = !isLoading && !errorText
  const clearFilters = () => {
    setQuery('')
    setStatus('all')
  }
  const changeDir = (value: string) => {
    setDir(value as ManagedDir)
    clearFilters()
  }
  const target = action?.plugin
  const deleting = action?.kind === 'delete'
  const toggleLabel = target?.enabled ? t('plugins.disable') : t('plugins.enable')
  const confirm = () => {
    if (target) {
      const submit = deleting ? onDelete : onToggle
      submit?.({ name: target.name, dir: target.dir })
    }
    setAction(null)
  }
  const setBatchDialogOpen = (open: boolean) => {
    setBatchOpen(open)
    props.onBatchDeployOpenChange?.(open)
  }

  return (
    <Panel
      role="region"
      aria-label={title}
      className="@container w-full min-w-0 flex-none overflow-hidden"
      bodyClassName="flex min-w-0 flex-col p-0"
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-x-4 gap-y-1.5">
          {ready && (
            <span className="tabular-nums" aria-live="polite">
              {t('plugins.fileSummary', '{{count}} 个文件 · {{size}}', { count: shown.length, size: formatFileSize(totalSize) })}
            </span>
          )}
          <span className="flex items-center gap-1.5"><Info aria-hidden className="size-3.5 shrink-0" />{t('plugins.restartHint')}</span>
        </div>
      }
    >
      <header className="flex flex-wrap items-center justify-between gap-1.5 px-2 py-2 @lg:px-4 @lg:py-3">
        <div className="min-w-0">
          <h3 className="text-base font-semibold">{title}</h3>
          {ready && (
            <p className="text-xs tabular-nums text-muted-foreground">
              {t('plugins.summaryStatus', { enabled, disabled: current.length - enabled })}
            </p>
          )}
        </div>
        <div className="ml-auto flex flex-wrap items-center justify-end gap-1.5">
          <Button size="sm" variant="outline" className="h-10 text-xs @xl:h-9 @xl:text-sm" disabled={!props.onBatchDeploy} onClick={() => setBatchDialogOpen(true)}>
            <Layers aria-hidden className="hidden @xs:block" />{t('plugins.batchDeploy.action')}
          </Button>
          <Button size="sm" className="h-10 text-xs @xl:h-9 @xl:text-sm" aria-label={uploadLabel} disabled={!props.onUpload || props.isUploading} onClick={() => setUploadOpen(true)}>
            <Upload aria-hidden />
            <span className="@xl:hidden">{t('plugins.upload')}</span>
            <span className="hidden @xl:inline">{uploadLabel}</span>
          </Button>
        </div>
      </header>
      {props.configDiscoveryTruncated && (
        <p role="status" className="border-y border-status-warning/30 bg-status-warning/10 px-3 py-2 text-xs text-status-warning [overflow-wrap:anywhere]">
          {t('plugins.configDiscoveryTruncated', '配置发现结果已截断，仅显示部分配置文件')}
        </p>
      )}
      {isLoading ? (
        <div role="status" aria-label={t('plugins.loading')} data-testid="plugin-loading-skeleton" className="space-y-3 p-3 @lg:p-4">
          <div className="flex items-center gap-2">
            <Skeleton className="h-9 min-w-0 flex-1" />
            <Skeleton className="h-9 w-24" />
          </div>
          <div className="space-y-2">
            {Array.from({ length: 5 }, (_, index) => (
              <div key={index} className="flex items-center gap-2 rounded-lg border border-border/60 px-2 py-2">
                <Skeleton className="size-8 shrink-0 rounded-lg" />
                <Skeleton className="h-4 min-w-0 flex-1" />
                <Skeleton className="h-6 w-16" />
              </div>
            ))}
          </div>
        </div>
      ) : errorText ? (
        <p role="alert" className="p-4 text-sm text-destructive [overflow-wrap:anywhere]">{errorText}</p>
      ) : (
        <Tabs value={dir} onValueChange={changeDir} className="min-w-0 gap-2">
          <div className="px-2 @lg:px-4">
            <TabsList aria-label={t('plugins.dir')} className="grid h-auto w-full grid-cols-2 gap-1 @xs:flex @xs:justify-start @xl:w-fit">
              {MANAGED_DIRS.map((key) => (
                <TabsTrigger key={key} value={key} className="min-h-8 min-w-0 flex-auto gap-1 px-1 text-xs data-[state=active]:text-primary @sm:px-3 @xl:flex-none @xl:text-sm">
                  {dirLabel(t, key)}
                  <span className="rounded bg-foreground/5 px-1 text-xs tabular-nums">{plugins.filter((item) => item.dir === key).length}</span>
                </TabsTrigger>
              ))}
            </TabsList>
          </div>
          <div className="flex items-center gap-2 px-3 @lg:px-4">
            <div className="relative min-w-0 flex-1">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
              <Input type="search" value={query} onChange={(e) => setQuery(e.target.value)} className="h-9 pl-9 text-xs @xl:text-sm"
                aria-label={t('plugins.searchPlaceholder')} placeholder={t('plugins.searchPlaceholder')} />
            </div>
            <Select value={status} onValueChange={setStatus}>
              <SelectTrigger aria-label={t('plugins.statusFilter')} className="w-24 text-xs @xl:w-32 @xl:text-sm"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{t('plugins.filterAll')}</SelectItem>
                <SelectItem value="enabled">{t('plugins.filterEnabled')}</SelectItem>
                <SelectItem value="disabled">{t('plugins.filterDisabled')}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <TabsContent key={dir} value={dir} className="min-w-0 border-t">
            {shown.length ? (
              <PluginTable items={shown} dir={dir} onAction={setAction} manager={props} />
            ) : current.length ? (
              <EmptyState icon={<Search />} title={t('plugins.filterEmpty')} description={t('plugins.filterEmptyHint')}
                action={<Button size="sm" variant="outline" onClick={clearFilters}>{t('plugins.clearFilters')}</Button>} />
            ) : (
              <EmptyState icon={<Puzzle />} title={t('plugins.sectionEmpty')}
                action={props.onUpload && <Button size="sm" variant="outline" disabled={props.isUploading} onClick={() => setUploadOpen(true)}>{uploadLabel}</Button>} />
            )}
          </TabsContent>
        </Tabs>
      )}
      {action && (
        <DangerConfirm
          open
          title={deleting ? t('plugins.deleteTitle') : t('plugins.toggleTitle', '确认{{action}}文件？', { action: toggleLabel })}
          description={deleting
            ? t('plugins.deleteConfirm', { name: action.plugin.name })
            : t('plugins.toggleConfirm', '确定{{action}} {{name}}？通常需要重启实例后生效。', { name: action.plugin.name, action: toggleLabel })}
          confirmLabel={deleting ? t('plugins.delete') : toggleLabel}
          confirmText={deleting ? action.plugin.name : undefined}
          scope={deleting ? 'group' : undefined}
          pending={deleting ? isDeleting : isToggling}
          onConfirm={confirm}
          onCancel={() => setAction(null)}
        />
      )}
      {uploadOpen && (
        <PluginUploadDialog initialDir={dir} manager={props} onClose={() => setUploadOpen(false)} onUploaded={changeDir} />
      )}
      {batchOpen && (
        <PluginBatchDeployDialog
          defaultTargetId={props.instanceId}
          onOpenChange={setBatchDialogOpen}
          assets={props.assets}
          isAssetsLoading={props.isAssetsLoading}
          instances={props.instances}
          isInstancesLoading={props.isInstancesLoading}
          isDeploying={props.isDeploying}
          onBatchDeploy={props.onBatchDeploy}
          deployResult={props.deployResult}
          onInstanceQueryChange={props.onInstanceQueryChange}
        />
      )}
    </Panel>
  )
}

/** 同一套单元格按面板宽度重排，窄画布和手机都不需要左右拖动查找操作。 */
function PluginTable({ items, dir, onAction, manager }: {
  items: PluginInfo[]
  dir: ManagedDir
  onAction: (action: FileAction) => void
  manager: Pick<PluginManagerProps, 'configPaths' | 'onOpenConfig' | 'isToggling' | 'isDeleting' | 'onToggle' | 'onDelete'>
}) {
  const { t } = useTranslation()
  const { onOpenConfig, configPaths, isToggling, isDeleting, onToggle, onDelete } = manager
  const Icon = DIR_ICONS[dir]
  return (
    <Table stickyHeader aria-label={dirLabel(t, dir)} containerClassName="@2xl:max-h-[58dvh] @2xl:overflow-auto" className="block table-fixed @2xl:table">
      <TableHeader className="hidden @2xl:table-header-group">
        <TableRow>
          <TableHead className="pl-4">{t('plugins.name')}</TableHead>
          <TableHead className="w-[17%]">{t('plugins.version', '版本')}</TableHead>
          <TableHead className="w-24">{t('plugins.status')}</TableHead>
          <TableHead className="w-24" align="right">{t('plugins.size')}</TableHead>
          <TableHead className="w-36 pr-4" align="right">{t('plugins.actions')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody className="block @2xl:table-row-group @2xl:[&_tr:not(:last-child)>td]:border-b">
        {items.map((plugin) => {
          const { name, enabled, version, author, dependencies, size } = plugin
          const configPath = dir === 'plugins' ? configPaths?.get(name) : undefined
          const details = [author, ...(dependencies ?? [])].filter(Boolean).join(' · ')
          return (
            <TableRow key={name} className="grid grid-cols-[minmax(0,1fr)_4.5rem_5.5rem] items-center gap-x-1 px-1 py-2 @xs:px-2 @2xl:table-row @2xl:p-0">
              <TableCell className="row-span-2 min-w-0 px-1 py-0 whitespace-normal @2xl:py-2.5 @2xl:pl-4">
                <div className="flex min-w-0 items-center gap-1.5 @xs:gap-2 @2xl:gap-2.5">
                  <span className={cn('flex size-7 shrink-0 items-center justify-center rounded-lg @2xl:size-9', iconTone(name))}>
                    <Icon className="size-4 @2xl:size-5" aria-hidden />
                  </span>
                  <div className="min-w-0">
                    <div className="truncate font-semibold" title={name}>{name}</div>
                    <div className="truncate text-xs text-muted-foreground" title={pluginMetadata(plugin)}>
                      {version && <span className="@2xl:hidden">{version}</span>}
                      {version && details && <span className="@2xl:hidden"> · </span>}
                      {details && <span>{details}</span>}
                    </div>
                  </div>
                </div>
              </TableCell>
              <TableCell className="hidden truncate text-xs text-muted-foreground @2xl:table-cell" title={version}>
                {version || '—'}
              </TableCell>
              <TableCell className="col-start-2 row-start-1 p-0 text-center @2xl:px-2 @2xl:text-left">
                <Badge variant="secondary" className={cn('rounded-full', enabled && 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300')}>
                  {enabled ? t('plugins.statusEnabled') : t('plugins.statusDisabled')}
                </Badge>
              </TableCell>
              <TableCell className="col-start-2 row-start-2 p-0 text-center text-xs tabular-nums text-muted-foreground @2xl:px-2 @2xl:text-right">
                {formatFileSize(size)}
              </TableCell>
              <TableCell className="col-start-3 row-span-2 row-start-1 p-0 @2xl:pr-3">
                <div className="flex items-center justify-end">
                  {configPath && onOpenConfig && (
                    <Button size="sm" variant="ghost" className="size-11 px-0 text-primary @2xl:h-8 @2xl:w-auto @2xl:text-xs"
                      title={configPath} aria-label={t('plugins.openConfig', '配置 {{name}}', { name })} onClick={() => onOpenConfig(configPath)}>
                      <SlidersHorizontal aria-hidden /><span className="hidden @2xl:inline">{t('plugins.config', '配置')}</span>
                    </Button>
                  )}
                  <DropdownMenu modal={false}>
                    <DropdownMenuTrigger asChild>
                      <Button size="icon-sm" variant="ghost" className="size-11 @2xl:size-8" aria-label={t('plugins.moreActions', '{{name}} 更多操作', { name })}>
                        <Ellipsis aria-hidden className="size-5" />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="max-w-[min(18rem,calc(100vw-2rem))]">
                      <DropdownMenuLabel className="[overflow-wrap:anywhere]">
                        {dir}/{name}
                        <span className="block text-xs font-normal text-muted-foreground">{pluginMetadata(plugin)} · {formatFileSize(size)}</span>
                      </DropdownMenuLabel>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem disabled={!onToggle || isToggling || isDeleting} onSelect={() => onAction({ kind: 'toggle', plugin })}>
                        <Power className="size-4" aria-hidden />{enabled ? t('plugins.disable') : t('plugins.enable')}
                      </DropdownMenuItem>
                      <DropdownMenuItem variant="destructive" disabled={!onDelete || isToggling || isDeleting} onSelect={() => onAction({ kind: 'delete', plugin })}>
                        <Trash2 className="size-4" aria-hidden />{t('plugins.delete')}
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </TableCell>
            </TableRow>
          )
        })}
      </TableBody>
    </Table>
  )
}

function PluginUploadDialog({ initialDir, manager, onClose, onUploaded }: {
  initialDir: ManagedDir
  manager: Pick<PluginManagerProps, 'plugins' | 'isUploading' | 'onUpload' | 'onNotify'>
  onClose: () => void
  onUploaded: (dir: ManagedDir) => void
}) {
  const { t } = useTranslation()
  const { plugins, isUploading, onUpload, onNotify } = manager
  const input = useRef<HTMLInputElement>(null)
  const [dir, setDir] = useState(initialDir)
  const [dragActive, setDragActive] = useState(false)
  const [progress, setProgress] = useState<UploadProgress | null>(null)
  const [overwriteTarget, setOverwriteTarget] = useState<UploadCandidate | null>(null)
  const busy = Boolean(isUploading || progress)
  const progressText = progress && t('plugins.uploadProgress', { name: progress.fileName, percent: uploadPercent(progress) })

  const upload = ({ file, dir }: UploadCandidate, overwrite = false) => {
    if (!onUpload || busy) return
    if (!isAcceptedUpload(file, dir)) {
      onNotify?.('error', t('plugins.invalidUploadType', { extensions: UPLOAD_ACCEPT[dir] }))
      return
    }
    if (!overwrite && plugins?.some((item) => item.dir === dir && item.name === file.name)) {
      setOverwriteTarget({ file, dir })
      return
    }
    setProgress({ fileName: file.name, loaded: 0, total: file.size })
    onUpload({
      file, dir, overwrite,
      onProgress: (loaded, total) => setProgress({ fileName: file.name, loaded, total: total || file.size }),
      onSettled: (success) => {
        setProgress(null)
        // 只有请求明确成功才切换目录；失败保留投放区和目标，方便重试。
        if (success) {
          onUploaded(dir)
          onClose()
        }
      },
    })
  }

  return (
    <>
      <Dialog open onOpenChange={(open) => { if (!open && !busy && !overwriteTarget) onClose() }}>
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-md`} showCloseButton={!busy}>
          <DialogHeader>
            <DialogTitle>{t('plugins.uploadFile', '上传文件')}</DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="min-w-0 space-y-3">
            <Select value={dir} disabled={busy} onValueChange={(value) => setDir(value as ManagedDir)}>
              <SelectTrigger className="w-full" aria-label={t('plugins.dir')}><SelectValue /></SelectTrigger>
              <SelectContent>
                {MANAGED_DIRS.map((key) => (
                  <SelectItem key={key} value={key}>{dirLabel(t, key)} · {key}/</SelectItem>
                ))}
              </SelectContent>
            </Select>
            <div
              data-testid="plugin-dropzone"
              className={cn('flex flex-col items-center gap-3 rounded-lg border border-dashed px-3 py-6 text-center text-sm transition-colors',
                dragActive ? 'border-primary bg-primary/5 text-primary' : 'border-muted-foreground/40 bg-muted/20')}
              onDragOver={(event) => {
                event.preventDefault()
                event.dataTransfer.dropEffect = busy ? 'none' : 'copy'
                setDragActive(!busy)
              }}
              onDragLeave={() => setDragActive(false)}
              onDrop={(event) => {
                event.preventDefault()
                setDragActive(false)
                const file = event.dataTransfer.files?.[0]
                if (file) upload({ file, dir })
              }}
            >
              <UploadCloud className="size-6 text-primary" aria-hidden />
              {t('plugins.dropUploadHint', { dir: dirLabel(t, dir), extensions: UPLOAD_ACCEPT[dir] })}
              <Button variant="outline" disabled={busy} onClick={() => input.current?.click()}>{t('plugins.chooseFile', '选择文件')}</Button>
              <input ref={input} type="file" hidden accept={UPLOAD_ACCEPT[dir]} disabled={busy} onChange={(event) => {
                const file = event.target.files?.[0]
                event.target.value = ''
                if (file) upload({ file, dir })
              }} />
            </div>
            {progress && (
              <div className="space-y-1 text-xs [overflow-wrap:anywhere]">
                <span role="status">{progressText}</span>
                <Progress className="h-1.5" value={uploadPercent(progress)} aria-label={progressText ?? undefined} />
              </div>
            )}
            <p className="text-xs text-muted-foreground">{t('plugins.uploadOverwriteHint')}</p>
          </ScrollableDialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={onClose} disabled={busy}>{t('common.cancel')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {overwriteTarget && (
        <DangerConfirm
          open
          title={t('plugins.overwriteTitle')}
          description={t('plugins.overwriteConfirm', { name: `${overwriteTarget.dir}/${overwriteTarget.file.name}` })}
          confirmLabel={t('plugins.overwrite')}
          onConfirm={() => {
            setOverwriteTarget(null)
            upload(overwriteTarget, true)
          }}
          onCancel={() => setOverwriteTarget(null)}
        />
      )}
    </>
  )
}

function PluginBatchDeployDialog({
  defaultTargetId,
  onOpenChange,
  assets = [],
  isAssetsLoading = false,
  instances = [],
  isInstancesLoading = false,
  isDeploying = false,
  onBatchDeploy,
  deployResult = null,
  onInstanceQueryChange,
}: {
  defaultTargetId: number
  onOpenChange: (open: boolean) => void
  assets?: AssetInfo[]
  isAssetsLoading?: boolean
  instances?: InstanceInfo[]
  isInstancesLoading?: boolean
  isDeploying?: boolean
  onBatchDeploy?: (args: {
    assetIds: number[]
    target: { ids: number[] }
    destination: 'plugins' | 'mods'
    overwrite: boolean
  }) => void
  deployResult?: {
    total: number
    succeeded: number
    failed: number
    skipped?: number
    requestedInstances?: number
    requestedAssets?: number
    results?: Array<{ id: number | string; name: string; skipped?: boolean; reason?: string; error?: string }>
    items?: Array<{ instanceId: number; assetId: number; ok: boolean; error?: string }>
  } | null
  /** 实例搜索词变化通知（应用侧据此外发查询）。 */
  onInstanceQueryChange?: (query: string) => void
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [selectedAssets, setSelectedAssets] = useState<Set<number>>(new Set())
  const [selectedInstances, setSelectedInstances] = useState<Set<number>>(new Set([defaultTargetId]))
  const [destination, setDestination] = useState<'plugins' | 'mods'>('plugins')
  const [overwrite, setOverwrite] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const suppressParentCloseRef = useRef(false)

  // 资产与实例候选由 props 注入：本视图不触达 api。
  const pluginAssets = assets
  const result = deployResult
  const instanceNames = new Map(instances.map((instance) => [instance.id, instance.name]))
  const assetNames = new Map(pluginAssets.map((asset) => [asset.id, asset.filename || asset.name]))
  const canSubmit = selectedAssets.size > 0 && selectedInstances.size > 0 && !isDeploying

  const toggleAsset = (id: number) => {
    setSelectedAssets((current) => toggleSetValue(current, id))
  }
  const toggleInstance = (id: number) => {
    setSelectedInstances((current) => toggleSetValue(current, id))
  }

  const handleDialogOpenChange = (open: boolean) => {
    if (!open && (confirming || suppressParentCloseRef.current)) return
    onOpenChange(open)
  }
  const suppressParentClose = () => {
    suppressParentCloseRef.current = true
    setTimeout(() => {
      suppressParentCloseRef.current = false
    }, 200)
  }
  const submit = () => {
    if (!canSubmit) return
    suppressParentClose()
    setConfirming(true)
  }
  const cancelConfirm = () => {
    suppressParentClose()
    setConfirming(false)
  }
  const confirmDeploy = () => {
    if (!canSubmit) return
    suppressParentClose()
    setConfirming(false)
    onBatchDeploy?.({
      assetIds: [...selectedAssets],
      target: { ids: [...selectedInstances] },
      destination,
      overwrite,
    })
  }

  return (
    <>
      <Dialog open onOpenChange={handleDialogOpenChange}>
        <DialogContent className={`${scrollableDialogContentClass} sm:max-w-3xl`}>
          <DialogHeader>
            <DialogTitle>{t('plugins.batchDeployTitle')}</DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="space-y-4">
          <section className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">{t('plugins.batchAssets')}</h3>
              <Badge variant="outline">{selectedAssets.size}</Badge>
            </div>
            {isAssetsLoading ? (
              <p className="text-xs text-muted-foreground">{t('common.loading')}</p>
            ) : pluginAssets.length === 0 ? (
              <p className="rounded-md border border-dashed p-4 text-center text-xs text-muted-foreground">
                {t('plugins.batchNoAssets')}
              </p>
            ) : (
              <div className="grid gap-2 sm:grid-cols-2">
                {pluginAssets.map((asset) => (
                  <PluginBatchAssetOption
                    key={asset.id}
                    asset={asset}
                    checked={selectedAssets.has(asset.id)}
                    onCheckedChange={() => toggleAsset(asset.id)}
                  />
                ))}
              </div>
            )}
          </section>

          <section className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-sm font-semibold">{t('plugins.batchTargets')}</h3>
              <Badge variant="outline">{selectedInstances.size}</Badge>
              <Input
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value)
                  // 搜索词变化即通知外壳（查询在应用侧，视图只持有输入态）。
                  onInstanceQueryChange?.(e.target.value)
                }}
                placeholder={t('plugins.batchSearchTargets')}
                className="ml-auto h-8 w-56 text-xs"
              />
            </div>
            {isInstancesLoading ? (
              <p className="text-xs text-muted-foreground">{t('common.loading')}</p>
            ) : (
              <div className="grid max-h-56 gap-2 overflow-auto pr-1 sm:grid-cols-2">
                {instances.map((instance) => (
                  <PluginBatchInstanceOption
                    key={instance.id}
                    instance={instance}
                    checked={selectedInstances.has(instance.id)}
                    onCheckedChange={() => toggleInstance(instance.id)}
                  />
                ))}
              </div>
            )}
          </section>

          <section className="grid gap-3 sm:grid-cols-2">
            <label className="flex flex-col gap-1 text-xs">
              <span className="text-muted-foreground">{t('plugins.batchDestination')}</span>
              <Select value={destination} onValueChange={(v) => setDestination(v as 'plugins' | 'mods')}>
                <SelectTrigger size="sm">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="plugins">{t('plugins.dirPlugins')}</SelectItem>
                  <SelectItem value="mods">{t('plugins.dirMods')}</SelectItem>
                </SelectContent>
              </Select>
            </label>
            <label className="flex items-center gap-2 self-end rounded-md border p-2 text-xs">
              <Checkbox checked={overwrite} onCheckedChange={(v) => setOverwrite(v === true)} />
              <span>{t('plugins.batchOverwrite')}</span>
            </label>
          </section>

          {result && (
            <div className="rounded-md border bg-muted/30 p-3 text-xs" data-testid="plugin-batch-result">
              <div className="font-semibold">
                {t('plugins.batchResult', {
                  succeeded: result.succeeded,
                  failed: result.failed,
                  skipped: result.skipped,
                })}
              </div>
              <div className="mt-1 text-muted-foreground">
                {t('plugins.batchRequested', {
                  instances: result.requestedInstances,
                  assets: result.requestedAssets,
                })}
              </div>
              {((result.results?.length ?? 0) > 0 || (result.items?.length ?? 0) > 0) && (
                <ul className="mt-2 space-y-1 border-t pt-2 [overflow-wrap:anywhere]" aria-label={t('plugins.batchFailureDetails', '失败明细')}>
                  {result.results?.map((item) => (
                    <li key={`instance-${item.id}`}>
                      <span className="font-medium">{item.name}</span>
                      {item.skipped ? ` · ${item.reason || t('plugins.batchSkipped', '已跳过')}` : item.error ? ` · ${item.error}` : ` · ${t('plugins.batchDeploy.ok')}`}
                    </li>
                  ))}
                  {result.items?.filter((item) => !item.ok || item.error).map((item) => (
                    <li key={`item-${item.instanceId}-${item.assetId}`}>
                      <span className="font-medium">
                        {instanceNames.get(item.instanceId) || t('plugins.batchInstanceFallback', { defaultValue: '实例 #{{id}}', id: item.instanceId })}
                        {' / '}
                        {assetNames.get(item.assetId) || t('plugins.batchAssetFallback', { defaultValue: '插件制品 #{{id}}', id: item.assetId })}
                      </span>
                      {item.error ? ` · ${item.error}` : ` · ${t('plugins.batchDeployFailed')}`}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
          </ScrollableDialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              {t('common.cancel')}
            </Button>
            <Button disabled={!canSubmit} onClick={submit}>
              {isDeploying ? t('plugins.batchDeploying') : t('plugins.batchSubmit')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <DangerConfirm
        open={confirming}
        title={t('plugins.batchConfirmTitle')}
        description={t('plugins.batchConfirmDesc', {
          instances: selectedInstances.size,
          assets: selectedAssets.size,
        })}
        confirmLabel={t('plugins.batchConfirm')}
        onConfirm={confirmDeploy}
        onCancel={cancelConfirm}
      />
    </>
  )
}

function PluginBatchAssetOption({
  asset,
  checked,
  onCheckedChange,
}: {
  asset: AssetInfo
  checked: boolean
  onCheckedChange: () => void
}) {
  const { t } = useTranslation()
  return (
    <label className="flex cursor-pointer items-start gap-2 rounded-md border p-2 text-xs hover:bg-accent/40">
      <Checkbox
        checked={checked}
        onCheckedChange={onCheckedChange}
        aria-label={t('plugins.batchSelectAsset', { name: asset.filename })}
      />
      <span className="min-w-0">
        <span className="block truncate font-medium">{asset.filename}</span>
        <span className="block text-muted-foreground">
          {asset.version || '—'} · {formatFileSize(asset.size)}
        </span>
      </span>
    </label>
  )
}

function PluginBatchInstanceOption({
  instance,
  checked,
  onCheckedChange,
}: {
  instance: InstanceInfo
  checked: boolean
  onCheckedChange: () => void
}) {
  const { t } = useTranslation()
  return (
    <label className="flex cursor-pointer items-center gap-2 rounded-md border p-2 text-xs hover:bg-accent/40">
      <Checkbox
        checked={checked}
        onCheckedChange={onCheckedChange}
        aria-label={t('plugins.batchSelectInstance', { name: instance.name })}
      />
      <span className="min-w-0">
        <span className="block truncate font-medium">{instance.name}</span>
        <span className="block text-muted-foreground">
          {instance.status} · {instance.role}
        </span>
      </span>
    </label>
  )
}

function toggleSetValue(values: Set<number>, value: number): Set<number> {
  const next = new Set(values)
  if (next.has(value)) next.delete(value)
  else next.add(value)
  return next
}

function uploadPercent(progress: UploadProgress): number {
  if (progress.total <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((progress.loaded / progress.total) * 100)))
}

function isAcceptedUpload(file: File, dir: ManagedDir): boolean {
  return UPLOAD_ACCEPT[dir].split(',').some((ext) => file.name.toLowerCase().endsWith(ext.trim().toLowerCase()))
}

function dirLabel(t: ReturnType<typeof useTranslation>['t'], dir: ManagedDir | string): string {
  const key: Record<string, string> = {
    plugins: 'plugins.dirPlugins',
    mods: 'plugins.dirMods',
    resourcepacks: 'plugins.dirResourcepacks',
    datapacks: 'plugins.dirDatapacks',
  }
  return t(key[dir] || 'plugins.dirPlugins')
}

function pluginMetadata(p: PluginInfo): string {
  const parts = [p.version, p.author, ...(p.dependencies || [])].filter(Boolean)
  return parts.length > 0 ? parts.join(' · ') : '—'
}
